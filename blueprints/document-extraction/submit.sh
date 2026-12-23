#!/usr/bin/env sh
# Submits every document of a folder (default: samples/ next to this script) as an asynchronous run
# and prints each result when it is done. The file name is the idempotency key, so running the
# script again returns the same runs instead of new ones. Needs kubectl, curl, jq, and permission
# to create tokens for the ServiceAccount batch in the namespace documents.
set -eu
dir="${1:-$(dirname "$0")/samples}"
kubectl -n documents port-forward service/extractor 18080:80 >/dev/null &
forward=$!
trap 'kill $forward' EXIT
sleep 2
token=$(kubectl -n documents create token batch --audience crewkube.com/documents)
base=http://127.0.0.1:18080

runs=""
for f in "$dir"/*.txt; do
  id=$(jq -Rs '{document: .}' < "$f" | curl -sS "$base/v1/interfaces/extract/v1" \
    -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
    -H "Prefer: respond-async" -H "Idempotency-Key: $(basename "$f")" -d @- | jq -r .runId)
  echo "$(basename "$f"): run $id"
  runs="$runs $id"
done

for id in $runs; do
  while :; do
    run=$(curl -sS "$base/v1/runs/$id" -H "Authorization: Bearer $token")
    case $(echo "$run" | jq -r .status) in
      Succeeded) echo "$run" | jq -c .output; break ;;
      Failed|Cancelled|Interrupted) echo "$run" | jq -c .error; break ;;
    esac
    sleep 2
  done
done
