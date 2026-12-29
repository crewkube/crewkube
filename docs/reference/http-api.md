# HTTP API

Every agent's Service listens on port 80. Every route except `/health/*` and `/.well-known/oauth-protected-resource` needs `Authorization: Bearer <ServiceAccount token>` with the audience `crewkube.com/<namespace of the agent>`, or, for an [issuer caller](../concepts/security.md#callers-outside-the-cluster), a token of that issuer with the audience `crewkube.com/<namespace>/<agent>`.

| Route | Meaning |
|---|---|
| `POST /v1/interfaces/{name}/{version}` | Call an interface. The body is the input, the response body is the output; both are JSON and checked against the schemas. At most 1 MiB. |
| `GET /v1/interfaces` | The interfaces the caller may call. |
| `GET /v1/interfaces/{name}/{version}` | One interface with its input and output schema. |
| `GET /v1/openapi.json` | An OpenAPI 3.1 document of every interface version the caller may call. |
| `GET /v1/runs` | The caller's (and user's) asynchronous runs of the agent, newest first, among its 100 newest: `{"runs": [...]}` with ID, status, interface, version, and times, without input, output, or timeline. |
| `GET /v1/runs/{id}` | An asynchronous run: its status, and the output or error once it ended. |
| `GET /v1/runs/{id}/events` | The run's timeline as `text/event-stream`: one `timeline` event per entry (its `id` is the entry's position), then a `result` event with the status and output or error. `Last-Event-ID` continues after that entry. |
| `POST /v1/runs/{id}:cancel` | Cancels an asynchronous run. |
| `POST /v1/runs/{id}:approve`, `:reject` | Answers a tool call that waits for an [approval](../concepts/tools.md#approval); only an approver of its tool may, and may also read the run with `GET /v1/runs/{id}` while the call waits. Body (optional): `{"call": "<idempotency key>", "reason": "..."}`; without `call`, the run's only waiting call. `204`; `409 ApprovalNotPending` when no such call waits for this approver. |
| `GET /v1/runs/{id}/artifacts/{name}` | An [artifact](#artifacts) the run wrote, for the caller (and user) of the run, also of a synchronous call; anyone else gets `404`. With `presignedURLs` on the store, a `307` redirect to a presigned URL valid for 15 minutes. |
| `POST /v1/runs/{id}:resume` | Resumes an `Interrupted` run from its runner's last checkpoint: `202` and the run is queued again. Only with a PostgreSQL run store and a runner that declares `checkpoints`; otherwise `409 ResumeUnsupported`. |
| `GET /v1/sessions/{id}` | A [session](#sessions) of the caller (and user): its turns, turn count, and state. |
| `DELETE /v1/sessions/{id}` | Deletes a session of the caller (and user). |
| `GET /v1/memory/{name}` | The caller's (or user's) records of an [AgentMemory](agentmemory.md) the agent uses: `{"records": [...]}` with text, kind, times, and provenance, newest first, at most 1,000. See [Memory](#memory). |
| `DELETE /v1/memory/{name}` | Deletes all of them: `{"deleted": <count>}`. |
| `GET /v1/knowledge/{name}` | For an editor of an [AgentKnowledge](agentknowledge.md) the agent uses: `{"records": [...]}` with key, text, source, editor, times, and digests, newest first, at most 1,000. See [Knowledge](#knowledge). |
| `PUT /v1/knowledge/{name}/records/{key}` | Writes one record, `{"text", "source"?}`: `201` for a new key, `200` for a replaced one, `{"key", "digest", "previous"}`. |
| `DELETE /v1/knowledge/{name}/records/{key}` | Deletes one record: `{"deleted": <key>}`, or `404`. |
| `POST /v1/knowledge/{name}/records` | Imports JSON Lines, one `{"key", "text", "source"?, "tags"?}` per line, at most 32 MiB: `{"created", "updated"}`. A malformed line is `400` and writes nothing; a refused record stops the import with its error. |
| `POST /a2a` | The [A2A adapter](#a2a): A2A 1.0 over JSON-RPC. |
| `GET /.well-known/agent-card.json` | The A2A agent card, with one skill per interface version the caller may call. |
| `POST /mcp` | The [MCP adapter](#mcp): the interfaces as MCP tools. |
| `GET /.well-known/oauth-protected-resource` | OAuth protected resource metadata (RFC 9728) for [callers outside the cluster](../concepts/security.md#callers-outside-the-cluster), when an interface admits an issuer's callers: `resource` is the audience their token needs, `authorization_servers` the issuers. Else `404`. |
| `GET /health/live`, `GET /health/ready` | Probes. |

## Headers

| Header | Direction | Meaning |
|---|---|---|
| `Crewkube-Run-Id` | response | The run ID, which the audit line and traces record. |
| `Prefer: respond-async` | request | Runs the call asynchronously; see below. |
| `Idempotency-Key` | request | With `Prefer: respond-async`: the same caller, interface, and key return the existing run instead of a new one. |
| `Ce-Specversion`, `Ce-Id`, `Ce-Source`, `Ce-Type` | request | A [CloudEvent](https://cloudevents.io/) in binary mode: the body (its data) is the input, and the call is asynchronous without `Prefer`. Without `Idempotency-Key`, the (`source`, `id`) pair is the key, so a redelivered event returns its run. |
| `Crewkube-User`, `Crewkube-User-Issuer` | request | The end user the call acts for, percent-encoded. Accepted only from callers with `assertsUser`, passed unchanged to every tool call, never to the model. |
| `Crewkube-User-Token` | request | The end user's OIDC token. The gate verifies it against the chart's `userIssuers` and takes the user from it (no `assertsUser` needed); `Crewkube-User` and `-Issuer`, if sent, must match it. Passed on only to peer agents. An invalid token is `401 Unauthenticated`. |
| `Crewkube-Budget` | request | The remaining budget of the caller's call tree, such as `duration=40s, depth=2, toolCalls=10, modelCalls=5, tokens=20000, agentInvocations=3, cost=0.25` (cost a decimal amount). It lowers the agent's limits for this call. Gates send it on peer calls. |
| `Crewkube-Budget-Used` | response | What the call used, in the same form; the calling gate refunds the rest of the share it reserved. |
| `Crewkube-Call-Chain` | request | The agents the call passed through, comma-separated. A chain that already holds this agent is refused with `CallCycle`. |
| `Crewkube-Session-Id` | request, response | The [session](#sessions) of a turn. Leave it out to start one; the response names it. |
| `If-Match` | request | On a session turn: the turn count the caller expects, such as `"4"`. Another count is refused with `SessionConflict`. |
| `ETag` | response | On a session turn: the session's turn count after it, such as `"5"`. |

## Asynchronous runs

With `Prefer: respond-async`, the gate checks the call (token, caller, input schema, input guardrails), stores it as an [AgentRun](agentrun.md) (or, when a PostgreSQL [StateStore](statestore.md) serves `runs`, as a row in the namespace's schema), and answers `202 Accepted` with `{"runId", "status"}`, `Location: /v1/runs/{id}`, and `Crewkube-Run-Id`. Any replica of the agent runs it when a concurrency slot is free. Only the caller (and user) that started a run can read or cancel it; for anyone else it is `404 NotFound`. A run ends `Succeeded`, `Failed`, `Cancelled`, or `Interrupted`. An interrupted run is not resumed by itself; its caller can resume it with `POST /v1/runs/{id}:resume` when the namespace keeps runs in PostgreSQL and the agent's runner saved a checkpoint ([runtime contract](custom-runners.md)). It goes on from that checkpoint, keeps its timeline, and numbers its tool calls after the recorded ones, so their `Idempotency-Key`s do not repeat.

## Streaming

With `Accept: text/event-stream`, a synchronous call answers `200` with `text/event-stream`: `delta` events `{"text"}` for display, then one `output` event with the validated output, or one `error` event with a problem ([Streaming](../concepts/interfaces.md#streaming)). A failure before the first event is a plain problem response. The `Crewkube-Run-Id` and `Crewkube-Session-Id` headers come with the stream; `Crewkube-Budget-Used` and `ETag` do not: the `output` event's `id` is the session's turn count. `Prefer: respond-async` with a stream is refused with `InvalidInput`.

## Sessions

An interface with a `session` keeps a conversation ([Sessions](../concepts/interfaces.md#sessions)). Every successful turn returns `Crewkube-Session-Id` and `ETag`; the next turn sends the ID, and `If-Match` with the ETag for safe retries. A session belongs to the user in the user context, or to the caller with `owner: caller` or without a user; for anyone else, and for another interface or version, it is `404 SessionNotFound`. Session turns are synchronous: `Prefer: respond-async` is refused with `InvalidInput`.

## Memory

`/v1/memory/{name}` is scoped exactly like the memory's tools: a `user` memory answers the records of the user in the user context (`Crewkube-User` from a caller with `assertsUser`, or a verified `Crewkube-User-Token`), a `caller` memory those of the caller, for requests without a user. The caller must be allowed on one of the agent's interfaces. The other partition kind is `403 MemoryAccessDenied`.

## Knowledge

`/v1/knowledge/{name}` answers only the knowledge's `editors`, any other caller `403 Forbidden`; being allowed on an interface is neither needed nor enough. A write runs the knowledge's guardrails (`422 GuardrailViolation`), and a text over 8 KiB or an invalid key is `400 InvalidInput`. In a vector knowledge, the gate embeds the text before it stores it; a failing embedding model is `502 ModelUnavailable`.

## Artifacts

Files too large for JSON travel by reference ([StateStore](statestore.md#artifacts) `type: s3`). An interface schema marks a field with `"format": "crewkube-artifact"`; its value is a reference:

```json
{"uri": "s3://agents/support/summarizer/0b9e…/report.pdf", "mediaType": "application/pdf",
 "size": 48213, "digest": "sha256:9f2c…"}
```

The runner writes the file through its gate, which answers the reference; the run puts it in its output. The gate refuses an output whose references the run neither wrote nor got (`502 InvalidOutput`). The caller downloads the file from `GET /v1/runs/{id}/artifacts/{name}` (the run ID is in `Crewkube-Run-Id` and in the URI). It may pass the reference on unchanged, in the input of another call of an agent of the namespace; the gate checks that the file exists, matches the reference, and belongs to the same caller (and user), else `400 InvalidInput`. Artifacts are kept 7 days, like runs. Every download is in the audit log.

## A2A

From v0.5, every agent also speaks [A2A](https://a2a-protocol.org) 1.0 over JSON-RPC at `/a2a`, on the same port, token, caller checks, schemas, guardrails, budgets, and audit as the HTTP routes: each method is answered by the route it maps to.

| A2A | CrewKube |
|---|---|
| Agent card (`GET /.well-known/agent-card.json`) | Served to authenticated callers only. Skill ID = `<interface>/<version>` for each interface version the caller may call. |
| `SendMessage` | A call. The input is the message's first data part, else its text as `{"prompt": "<text>"}`. The metadata key `crewkube.com/interface` names the interface as `<name>/<version>`; a caller that may call just one interface may leave it out. The answer is a task: `completed` with the output as one data part, or `failed` with the problem's code and detail when the run started and failed. A call refused before it ran (input, caller, user context) is an A2A error instead. |
| `returnImmediately: true` | An [asynchronous run](#asynchronous-runs): a `submitted` task whose ID is the run ID. |
| Task ID | The run ID. `GetTask` reads the run (`submitted`, `working`, `completed`, `failed`, `canceled`); `CancelTask` cancels it. Only the caller (and user) that started it can read or cancel it. |
| Context ID | The [session](#sessions) ID, for an interface with a `session`: a message without one starts a session, a message with it continues it (synchronous only). Without a session, the context ID is the run ID. |

Not offered: streaming (`SendStreamingMessage`, `SubscribeToTask`), push notifications, `ListTasks` (use `GET /v1/runs`), the extended agent card, and messages to an existing task (a task is one call). User context and call chain go in the same headers as over HTTP. When an interface admits an issuer's callers, the card declares the issuer as an OpenID Connect security scheme.

## MCP

From v0.5, every agent is also an MCP server at `/mcp` (Streamable HTTP, MCP 2026-07-28 and 2025-11-25, stateless), on the same token, caller checks, schemas, guardrails, budgets, and audit as the HTTP routes:

- `tools/list` offers one tool `<name>_<version>` per interface version the caller may call, with its description and input schema, and its output schema when that is an object. Interfaces with a [session](#sessions), or whose input is not a JSON object, are not offered: MCP is stateless here, and its tools take objects.
- `tools/call` is the synchronous HTTP call. The output comes as JSON text and, when it is an object, as `structuredContent`; any refusal or failure (`InvalidInput`, `GuardrailViolation`, a failed run) is a result with `isError: true` carrying the problem, so a model can act on it.
- Asynchronous runs and sessions go over HTTP or [A2A](#a2a). Without a valid token the answer is `401`, with `WWW-Authenticate: Bearer resource_metadata="…/.well-known/oauth-protected-resource"` when an interface admits an issuer's callers.
- Limit: the metadata's `resource` is the token audience `crewkube.com/<namespace>/<agent>`, not the URL the client connects to. MCP clients that check it against that URL before signing the user in (as the MCP authorization spec asks) stop there. Get the token from the issuer yourself and configure the client to send it as `Authorization: Bearer <token>`.

## Errors

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details (`application/problem+json`) with a `code`:

| Status | `code` | Meaning |
|---|---|---|
| 400 | `InvalidInput` | The input does not match the interface's schema, or a header is invalid. |
| 400 | `UserContextRequired` | The interface requires `Crewkube-User`, or with `requireVerifiedUser` a verified `Crewkube-User-Token`. |
| 401 | `Unauthenticated` | No token, or a token that is invalid, expired, or for another audience; also an invalid `Crewkube-User-Token`. |
| 403 | `Forbidden` | The caller is not allowed on this interface, or sent a user context without `assertsUser`. |
| 403 | `MemoryAccessDenied` | On `/v1/memory`: a `user` memory without a user context, or a `caller` memory with one. |
| 409 | `KnowledgeFull` | On `/v1/knowledge`: a new key in a knowledge that holds its `maxRecords`. |
| 404 | `NotFound` | Unknown interface, version, or run. |
| 404 | `SessionNotFound` | Unknown or expired session, or one of another owner or interface version. |
| 409 | `SessionBusy` | Another turn of the session is running. |
| 409 | `ApprovalNotPending` | No call of the run waits for this approver, or several do and `call` names none of them. |
| 409 | `ResumeUnsupported` | The run is not `Interrupted`, the namespace's run store keeps no checkpoints, the agent's runner does not declare `checkpoints`, or it saved none. |
| 405 | `SyncNotSupported` | The agent runs in `Job` mode: send the call with `Prefer: respond-async`. |
| 412 | `SessionConflict` | `If-Match` names another turn count, or the session changed during the turn; the turn was not added. |
| 413 | `PayloadTooLarge` | The body is larger than 1 MiB, or larger than 256 KiB for an asynchronous run. |
| 422 | `BudgetExceeded` | The call reached a budget limit, here or in a peer agent below it. |
| 422 | `CallCycle` | A tool call would come back to an agent already in the call chain. |
| 422 | `GuardrailViolation` | An input guardrail blocked the call. |
| 429 | `RateLimited` | The agent's queue of asynchronous runs is full; retry after `Retry-After`. |
| 502 | `InvalidOutput` | The model's output does not match the schema, also after one repair. |
| 502 | `OutputBlocked` | An output guardrail blocked the answer. |
| 502 | `ToolFailed` | A tool failed in a way the runner could not recover from. |
| 502 | `ServerToolNotAllowed` | The agent's model request carried a tool the provider runs itself (web search, code execution, an MCP connector) that the Agent does not list in `model.serverTools`. |
| 503 | `PolicyViolation` | The agent is suspended: a policy change made it violate a `Hard` [AgentPolicy](agentpolicy.md) rule. Not retryable until the agent or the policy is fixed. |
| 503 | `Overloaded` | The replica is at its concurrency limit; retry after `Retry-After`. |
| 503 | `ModelUnavailable` | The model provider did not answer or refused, or the gate's circuit breaker is open after three failures in a row (`Retry-After`). |
| 503 | `ArtifactsUnavailable` | An input names an artifact, and no artifact store serves the namespace, or it did not answer. |
| 503 | `SessionStoreUnavailable` | The session store did not answer; the turn was not added. |
| 504 | `DeadlineExceeded` | The call reached `maxDuration`. |
| 500 | `Internal` | An unexpected error in the agent. |
