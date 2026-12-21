#!/usr/bin/env sh
# Routes each ticket of a JSON Lines file (default: tickets.jsonl next to this script) and prints
# the team per ticket. Needs kubectl with the crewkube plugin, and permission to create tokens for
# the ServiceAccount helpdesk in the namespace helpdesk.
set -eu
file="${1:-$(dirname "$0")/tickets.jsonl}"
while IFS= read -r ticket; do
  [ -n "$ticket" ] || continue
  answer=$(printf '%s' "$ticket" | kubectl crewkube call ticket-triage route/v1 --caller helpdesk -n helpdesk -f -)
  printf '%s\n  -> %s\n' "$ticket" "$answer"
done < "$file"
