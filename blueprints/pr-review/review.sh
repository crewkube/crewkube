#!/usr/bin/env sh
# Reviews the current branch against a base and exits 1 when the verdict is request-changes, so a CI
# step can fail the build. Run it in the repository's directory. Needs git and jq.
#
#   sh review.sh [base]          base defaults to origin/main
#
# From your machine it calls through kubectl crewkube (permission to create tokens for the
# ServiceAccount ci in the namespace pr-review). In the cluster, set CREWKUBE_TOKEN_FILE to a
# projected token of the ServiceAccount ci (audience crewkube.com/pr-review) to call over HTTP.
# PR_TITLE and PR_DESCRIPTION override the title (default: the last commit's subject) and description.
set -eu
base="${1:-origin/main}"
title="${PR_TITLE:-$(git log -1 --format=%s)}"
# The interface accepts at most 200000 characters of diff; a larger change is cut, and the review says so.
diff=$(git diff "$base"...HEAD | head -c 190000)
input=$(jq -n --arg t "$title" --arg d "${PR_DESCRIPTION:-}" --arg diff "$diff" \
  '{title: $t, description: $d, diff: $diff}')

if [ -n "${CREWKUBE_TOKEN_FILE:-}" ]; then
  answer=$(curl -sS --fail-with-body "${PR_REVIEW_URL:-http://pr-review.pr-review/v1/interfaces/review/v1}" \
    -H "Authorization: Bearer $(cat "$CREWKUBE_TOKEN_FILE")" -H "Content-Type: application/json" -d "$input")
else
  answer=$(printf '%s' "$input" | kubectl crewkube call pr-review review/v1 --caller ci -n pr-review -f -)
fi

printf '%s\n' "$answer" | jq -r '"Verdict: \(.verdict)\n\(.summary)\n" + ([.findings[] |
  "- [\(.severity)] \(.file)\(if .line then ":\(.line)" else "" end): \(.message)"] | join("\n"))'
[ "$(printf '%s' "$answer" | jq -r .verdict)" != request-changes ]
