#!/usr/bin/env sh
# Submits every product of a JSON Lines file (default: products.jsonl next to this script) as an
# asynchronous run and prints each listing when it is done. The SKU is the idempotency key, so
# running the script again returns the same runs. On 429 (the agent's queue is full) it waits for
# Retry-After and tries again. Needs kubectl, curl, jq, and permission to create tokens for the
# ServiceAccount pim in the namespace catalog.
set -eu
file="${1:-$(dirname "$0")/products.jsonl}"
kubectl -n catalog port-forward service/enricher 18081:80 >/dev/null &
forward=$!
trap 'kill $forward' EXIT
sleep 2
token=$(kubectl -n catalog create token pim --audience crewkube.com/catalog)
base=http://127.0.0.1:18081
headers=$(mktemp)

runs=""
while IFS= read -r product; do
  sku=$(echo "$product" | jq -r .sku)
  while :; do
    body=$(echo "$product" | curl -sS -D "$headers" "$base/v1/interfaces/enrich/v1" \
      -H "Authorization: Bearer $token" -H "Content-Type: application/json" \
      -H "Prefer: respond-async" -H "Idempotency-Key: $sku" -d @-)
    status=$(awk 'NR==1 {print $2}' "$headers")
    [ "$status" != 429 ] && break
    wait=$(awk -F': ' 'tolower($1)=="retry-after" {print $2+0}' "$headers")
    echo "$sku: queue full, retrying in ${wait:-5}s" >&2
    sleep "${wait:-5}"
  done
  id=$(echo "$body" | jq -r .runId)
  echo "$sku: run $id"
  runs="$runs $sku=$id"
done < "$file"

for entry in $runs; do
  sku=${entry%%=*} id=${entry#*=}
  while :; do
    run=$(curl -sS "$base/v1/runs/$id" -H "Authorization: Bearer $token")
    case $(echo "$run" | jq -r .status) in
      Succeeded) echo "$run" | jq -c --arg sku "$sku" '{sku: $sku} + .output'; break ;;
      Failed|Cancelled|Interrupted) echo "$run" | jq -c --arg sku "$sku" '{sku: $sku, error: .error}'; break ;;
    esac
    sleep 2
  done
done
rm -f "$headers"
