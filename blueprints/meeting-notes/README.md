# Meeting notes to action items

<!-- --8<-- [start:usecase] -->
**Use case.** Turn meeting notes or a transcript into a short summary, the decisions made, and action items, and file each action item in the team's task tracker, so nothing agreed gets lost.

**Shows.**

- An existing service as a tool: the task tracker's API, one HTTP operation with input and output schemas; the gate checks every answer
- A tool the model calls once per action item, bounded by `maxToolCalls: 20`
- Typed output with the task IDs, which the notes app links back into the notes
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/meeting-notes/namespace.yaml) | Namespace `meetings` |
| [`tasks-service.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/meeting-notes/tasks-service.yaml) | ConfigMap `tasks-service`, Deployment `tasks`, Service `tasks` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/meeting-notes/agent.yaml) | ServiceAccount `notes-app`, Agent `meeting-notes` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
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

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=meeting-notes
```

## Adapt it

- Point `createTask` at your tracker: change `serviceRef`, `path`, and the schemas, or put a small adapter Service in front of a tracker with another API. The service sees the agent's token (audience `crewkube.com/meetings/tasks`).
- Send long transcripts asynchronously (`Prefer: respond-async`) with the meeting ID as the idempotency key, so a resent transcript files no duplicate tasks.
- Clean up: `kubectl delete -k blueprints/meeting-notes`.
<!-- --8<-- [end:run] -->
