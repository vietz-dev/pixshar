#!/usr/bin/env bash
set -euo pipefail
: "${GITHUB_REPOSITORY:?}" "${GITHUB_SHA:?}" "${FLY_API_TOKEN:?}" "${FLY_APP_NAME:?}" "${GH_TOKEN:?}" "${IMAGE_DIR:?}" "${RECORD_DIR:?}"
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ && "$FLY_APP_NAME" =~ ^[a-z0-9][a-z0-9-]*$ ]]
mkdir -p "$RECORD_DIR"
(cd "$IMAGE_DIR" && sha256sum -c image.tar.sha256)
[[ "$(cat "$IMAGE_DIR/commit.txt")" == "$GITHUB_SHA" ]]
docker load -i "$IMAGE_DIR/image.tar"
[[ "$(docker image inspect pixshar-ci --format '{{.Id}}')" == "$(cat "$IMAGE_DIR/image-id.txt")" ]]

artifacts=$(gh api --paginate --slurp "repos/$GITHUB_REPOSITORY/actions/artifacts?per_page=100")
jq -e 'type == "array" and all(.[]; .artifacts | type == "array")' <<<"$artifacts" >/dev/null
previous=""
while IFS=$'\t' read -r run name; do
  [[ "$run" =~ ^[0-9]+$ && "$name" =~ ^fly-deploy-record-${run}-([0-9]+)$ ]] || continue
  attempt=${BASH_REMATCH[1]}
  info=$(gh api "repos/$GITHUB_REPOSITORY/actions/runs/$run/attempts/$attempt")
  if ! jq -e '.event == "push" and .head_branch == "main" and .status == "completed" and .conclusion == "success" and .path == ".github/workflows/ci.yml"' <<<"$info" >/dev/null; then
    continue
  fi
  dir=$(mktemp -d)
  gh run download "$run" --name "$name" --dir "$dir"
  previous=$(cat "$dir/image.txt")
  rm -rf "$dir"
  break
done < <(jq -r '[.[] | .artifacts[] | select((.name | startswith("fly-deploy-record-")) and (.expired | not))] | sort_by(.created_at) | reverse | .[] | [.workflow_run.id, .name] | @tsv' <<<"$artifacts")
previous=${previous:-${FLY_BASELINE_DIGEST:-}}
expected_prefix="registry.fly.io/$FLY_APP_NAME@sha256:"
[[ "$previous" == "$expected_prefix"* && "${previous#"$expected_prefix"}" =~ ^[0-9a-f]{64}$ ]] || {
  echo 'A verified previous image digest is required before deployment.' >&2
  exit 1
}
check_machines() {
  jq -e --arg digest "$1" '
    def group: (.config.metadata.fly_process_group // "") as $group
      | if $group != "" then $group else (.config.metadata.process_group // "") end;
    [.[] | select(group == "web" or group == "worker")]
    | (map(group) | unique | sort) == ["web", "worker"]
      and all(.[]; .state == "started" and .image_ref.digest == $digest)
  ' <<<"$2" >/dev/null
}
previous_digest=${previous#*@}
machines=$(flyctl machine list --app "$FLY_APP_NAME" --json)
check_machines "$previous_digest" "$machines" || {
  echo 'Current web and worker machines do not all match the known-good digest; follow the recovery runbook.' >&2
  exit 1
}
printf '%s\n' "$previous" > "$RECORD_DIR/previous-image.txt"
printf '%s\n' "$GITHUB_SHA" > "$RECORD_DIR/commit.txt"

printf '%s' "$FLY_API_TOKEN" | docker login registry.fly.io --username x --password-stdin >/dev/null
tag="registry.fly.io/$FLY_APP_NAME:commit-$GITHUB_SHA"
docker tag pixshar-ci "$tag"
docker push "$tag" | tee "$RECORD_DIR/push.log"
digest=$(grep -Eo 'digest: sha256:[0-9a-f]{64}' "$RECORD_DIR/push.log" | tail -1 | cut -d' ' -f2)
[[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]
image="registry.fly.io/$FLY_APP_NAME@$digest"
printf '%s\n' "$image" > "$RECORD_DIR/image.txt"
{
  echo "Verified commit: \`$GITHUB_SHA\`"
  echo "Candidate image: \`$image\`"
  echo "Previous known-good image: \`$previous\`"
} >> "${GITHUB_STEP_SUMMARY:?}"
flyctl deploy --app "$FLY_APP_NAME" --config fly.toml --image "$image" --strategy rolling --deploy-retries 0
machines=$(flyctl machine list --app "$FLY_APP_NAME" --json)
check_machines "$digest" "$machines" || {
  echo 'The rollout did not leave all web and worker machines on the candidate digest.' >&2
  exit 1
}
