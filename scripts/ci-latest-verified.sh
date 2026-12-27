#!/usr/bin/env bash
set -euo pipefail
: "${GITHUB_REPOSITORY:?}" "${GITHUB_SHA:?}" "${CURRENT_RUN:?}" "${GITHUB_OUTPUT:?}"
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ && "$CURRENT_RUN" =~ ^[0-9]+$ ]]
main=$(gh api "repos/$GITHUB_REPOSITORY/commits/main" --jq .sha)
[[ "$main" =~ ^[0-9a-f]{40}$ ]]
if [[ "$main" == "$GITHUB_SHA" ]]; then
  echo 'current=true' >> "$GITHUB_OUTPUT"
  exit 0
fi
if git cat-file -e "$main^{commit}" 2>/dev/null; then
  git merge-base --is-ancestor "$GITHUB_SHA" "$main" || {
    echo 'Current main no longer descends from this verified commit.' >&2
    exit 1
  }
  newer=$(git rev-list "$GITHUB_SHA..$main")
else
  comparison=$(gh api "repos/$GITHUB_REPOSITORY/compare/$GITHUB_SHA...$main")
  jq -e '.status == "ahead" and .total_commits <= 250 and (.commits | length) == .total_commits' <<<"$comparison" >/dev/null || {
    echo 'Cannot determine all newer main commits.' >&2
    exit 1
  }
  newer=$(jq -r '.commits[].sha' <<<"$comparison")
fi
while IFS= read -r sha; do
  [[ "$sha" =~ ^[0-9a-f]{40}$ ]] || continue
  runs=$(gh api --paginate --slurp "repos/$GITHUB_REPOSITORY/actions/workflows/ci.yml/runs?branch=main&head_sha=$sha&per_page=100")
  jq -e 'type == "array" and all(.[]; .workflow_runs | type == "array")' <<<"$runs" >/dev/null
  while IFS=$'\t' read -r run status conclusion; do
    [[ "$run" =~ ^[0-9]+$ && "$run" != "$CURRENT_RUN" ]] || continue
    jobs=$(gh api --paginate --slurp "repos/$GITHUB_REPOSITORY/actions/runs/$run/jobs?filter=all&per_page=100")
    jq -e 'type == "array" and all(.[]; .jobs | type == "array")' <<<"$jobs" >/dev/null
    if ! jq -e 'any(.[] .jobs[]; .name | startswith("Verify / "))' <<<"$jobs" >/dev/null; then
      if [[ "$status" != completed || "$conclusion" == failure || "$conclusion" == cancelled || "$conclusion" == skipped ]]; then
        continue
      fi
      echo 'Cannot determine whether a completed newer main run verified.' >&2
      exit 1
    fi
    if jq -e 'any(.[] .jobs[]; (.name | startswith("Verify / ")) and .conclusion == "success")' <<<"$jobs" >/dev/null; then
      echo 'A newer main commit has passed verification; skip this deployment.'
      echo 'current=false' >> "$GITHUB_OUTPUT"
      exit 0
    fi
  done < <(jq -r --arg repository "$GITHUB_REPOSITORY" '.[] | .workflow_runs[] | select(.event == "push" and .head_repository.full_name == $repository) | [.id, .status, (.conclusion // "")] | @tsv' <<<"$runs")
done <<<"$newer"
echo 'current=true' >> "$GITHUB_OUTPUT"
