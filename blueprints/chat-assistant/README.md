# Chat assistant

<!-- --8<-- [start:usecase] -->
**Use case.** An IT help chat for employees: "My VPN drops every few minutes", then follow-up questions in the same conversation, answered as they are written.

**Shows.**

- A session interface: the gate keeps each conversation in Redis and sends the earlier turns with every new one; the runner stays stateless
- Sessions owned by the signed-in user: the chat page's backend passes `Crewkube-User`, and nobody else can continue or read that conversation
- Streaming: text deltas for the page, then the validated answer
- Guardrails: a pasted password or key is refused before it reaches the model or the session store; card numbers and IBANs in answers are flagged in the metrics
- A `StateStore` that the operator checks: its Redis user may reach only the namespace's keys
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
- Redis for the sessions: `session-store.yaml` in the folder runs one.
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/chat-assistant/namespace.yaml) | Namespace `it` |
| [`session-store.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/chat-assistant/session-store.yaml) | Secret `redis-sessions`, Deployment `redis`, Service `redis`, StateStore `sessions` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/chat-assistant/agent.yaml) | ServiceAccount `web-chat`, Agent `it-helper` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/chat-assistant
kubectl apply -n it -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n it wait agent/it-helper --for=condition=Ready --timeout=2m
```

The Agent is ready once the StateStore answers; until then it reports `SessionStoreUnavailable`.

Start a conversation as the chat page's backend would, from a Pod, with the employee in `Crewkube-User`. The response headers name the session and its turn count:

```sh
TOKEN=$(kubectl -n it create token web-chat --audience crewkube.com/it)
kubectl -n it run turn1 --rm -i --restart=Never --image=curlimages/curl:8.11.1 -- \
  -sS -D - http://it-helper.it/v1/interfaces/chat/v1 \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H "Crewkube-User: jane@example.com" \
  -d '{"message":"My VPN drops every few minutes."}'
```

```text
HTTP/1.1 200 OK
Crewkube-Session-Id: 3f9c0e1d7a6b4c2e8f1a0b9c8d7e6f5a
Etag: "1"

{"text":"Does it drop on the office Wi-Fi as well, or only at home?"}
```

Continue it with the session ID, and `If-Match` with the turn count you saw, so a retried request is never added twice. This turn streams: `delta` events while the model writes, then one `output` event with the validated answer, whose `id` is the new turn count:

```sh
kubectl -n it run turn2 --rm -i --restart=Never --image=curlimages/curl:8.11.1 -- \
  -sSN http://it-helper.it/v1/interfaces/chat/v1 \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H "Crewkube-User: jane@example.com" -H "Accept: text/event-stream" \
  -H "Crewkube-Session-Id: 3f9c0e1d7a6b4c2e8f1a0b9c8d7e6f5a" -H 'If-Match: "1"' \
  -d '{"message":"Only at home."}'
```

```text
event: delta
data: {"text":"Then your home router"}

event: output
id: 2
data: {"text":"Then your home router is the likely cause. Restart it, and if the VPN still drops, open a ticket in the IT portal."}
```

The same session ID with another user, or without `Crewkube-User`, is `404 SessionNotFound`. `GET /v1/sessions/{id}` shows the conversation to its owner, and `DELETE` removes it; it expires 8 hours after its last turn.

## Connect your chat page

A chat page needs a small backend, because the browser must not hold the ServiceAccount token. The backend:

1. signs the employee in with your identity provider;
2. calls `chat/v1` as `web-chat` with `Crewkube-User` (or with the employee's OIDC token in `Crewkube-User-Token`, once your issuer is in the chart's `userIssuers`);
3. keeps the session ID per browser tab and sends it, with `If-Match`, on the next turn;
4. passes the `delta` events through to the page and replaces them with the `output` event's text.

`SessionBusy` (409) means a turn of this conversation is still running: disable the send button until the answer has arrived.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=chat-assistant
```

## Adapt it

- **Your own Redis.** Point the StateStore at it with a user restricted to `~crewkube:it:*`, and delete the Redis Deployment. The operator refuses a user that can reach other keys (`StoreNotIsolated`).
- **Longer conversations.** Raise `maxHistoryTokens` for models with a larger context; the oldest turns are left out first. `maxTurns` bounds what is stored.
- **Several assistants.** Every Agent in the namespace with a session interface uses the same StateStore; sessions never cross agents or interface versions.
- **Redact answers.** With `action: redact` (or `block`) on the output guardrail, the stream carries only the checked answer, no deltas: the page shows the answer at once when it is complete.
- **Group chats.** With `session.owner: caller`, a session belongs to the backend, not to one user, so several people can share a conversation the backend controls.
<!-- --8<-- [end:run] -->
