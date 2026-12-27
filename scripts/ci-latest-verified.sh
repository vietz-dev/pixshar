#!/usr/bin/env bash
set -euo pipefail
: "${GITHUB_REPOSITORY:?}" "${GITHUB_SHA:?}" "${CURRENT_RUN:?}" "${GITHUB_OUTPUT:?}"
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ && "$CURRENT_RUN" =~ ^[0-9]+$ ]]
runs=$(gh api --paginate --slurp "repos/$GITHUB_REPOSITORY/actions/workflows/ci.yml/runs?branch=main&per_page=100")
jq -e 'type == "array" and all(.[]; .workflow_runs | type == "array")' <<<"$runs" >/dev/null
while IFS=$'\t' read -r run sha; do
  [[ "$run" =~ ^[0-9]+$ && "$sha" =~ ^[0-9a-f]{40}$ ]]
  [[ "$run" == "$CURRENT_RUN" || "$sha" == "$GITHUB_SHA" ]] && continue
  relation=$(gh api "repos/$GITHUB_REPOSITORY/compare/$GITHUB_SHA...$sha" --jq .status)
  [[ "$relation" == ahead ]] || continue
  jobs=$(gh api --paginate --slurp "repos/$GITHUB_REPOSITORY/actions/runs/$run/jobs?per_page=100")
  jq -e 'type == "array" and all(.[]; .jobs | type == "array")' <<<"$jobs" >/dev/null
  if ! jq -e 'any(.[] .jobs[]; .name | startswith("Verify / "))' <<<"$jobs" >/dev/null; then
    state=$(jq -r --argjson id "$run" '.[] | .workflow_runs[] | select(.id == $id) | [.status, .conclusion] | @tsv' <<<"$runs")
    if [[ "$state" == $'completed\tfailure' || "$state" == $'completed\tcancelled' || "$state" == $'completed\tskipped' ]]; then
      continue
    fi
    echo 'Cannot determine whether a newer main run has verified.' >&2
    exit 1
  fi
  if jq -e 'any(.[] .jobs[]; (.name | startswith("Verify / ")) and .conclusion == "success")' <<<"$jobs" >/dev/null; then
    echo "A newer main commit has passed verification; skip this deployment."
    echo 'current=false' >> "$GITHUB_OUTPUT"
    exit 0
  fi
done < <(jq -r --arg repository "$GITHUB_REPOSITORY" '.[] | .workflow_runs[] | select(.event == "push" and .head_repository.full_name == $repository) | [.id, .head_sha] | @tsv' <<<"$runs")
echo 'current=true' >> "$GITHUB_OUTPUT"
