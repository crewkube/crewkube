# Meeting notes to action items

**Use case.** Turn meeting notes or a transcript into a short summary, the decisions made, and action items, and file each action item in the team's task tracker, so nothing agreed gets lost.

**Shows.**

- An existing service as a tool: the task tracker's API, one HTTP operation with input and output schemas; the gate checks every answer
- A tool the model calls once per action item, bounded by `maxToolCalls: 20`
- Typed output with the task IDs, which the notes app links back into the notes

**Needs.** CrewKube v0.2 and the `kubectl crewkube` plugin.

## Run it

```sh
kubectl apply -k blueprints/meeting-notes
kubectl apply -n meetings -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n meetings wait agent/meeting-notes --for=condition=Ready --timeout=2m

jq -Rs '{title: "Weekly product sync", notes: .}' blueprints/meeting-notes/notes.txt \
  | kubectl crewkube call meeting-notes summarize/v1 --caller notes-app -n meetings -f -
```

```json
{"summary":"Release 4.2 moves to January 12 because of the payment provider's API change.","decisions":["Ship 4.2 on January 12","Drop the dark-mode survey"],"actionItems":[{"owner":"Tom","task":"Update the payment integration","due":"2026-01-05","taskId":"T-1766400000"},{"owner":"Aiko","task":"Write the customer announcement","taskId":"T-1766400001"}]}
```

## Adapt it

- Point `createTask` at your tracker: change `serviceRef`, `path`, and the schemas, or put a small adapter Service in front of a tracker with another API. The service sees the agent's token (audience `crewkube.com/meetings/tasks`).
- Send long transcripts asynchronously (`Prefer: respond-async`) with the meeting ID as the idempotency key, so a resent transcript files no duplicate tasks.
- Clean up: `kubectl delete -k blueprints/meeting-notes`.
