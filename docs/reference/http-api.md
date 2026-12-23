# HTTP API

Every agent's Service listens on port 80. Every route except `/health/*` needs `Authorization: Bearer <ServiceAccount token>` with the audience `crewkube.com/<namespace of the agent>`.

| Route | Meaning |
|---|---|
| `POST /v1/interfaces/{name}/{version}` | Call an interface. The body is the input, the response body is the output; both are JSON and checked against the schemas. At most 1 MiB. |
| `GET /v1/interfaces` | The interfaces the caller may call. |
| `GET /v1/interfaces/{name}/{version}` | One interface with its input and output schema. |
| `GET /v1/openapi.json` | An OpenAPI 3.1 document of every interface version the caller may call. |
| `GET /v1/runs/{id}` | An asynchronous run: its status, and the output or error once it ended. |
| `POST /v1/runs/{id}:cancel` | Cancels an asynchronous run. |
| `GET /health/live`, `GET /health/ready` | Probes. |

## Headers

| Header | Direction | Meaning |
|---|---|---|
| `Crewkube-Run-Id` | response | The run ID, which the audit line and traces record. |
| `Prefer: respond-async` | request | Runs the call asynchronously; see below. |
| `Idempotency-Key` | request | With `Prefer: respond-async`: the same caller, interface, and key return the existing run instead of a new one. |
| `Crewkube-User`, `Crewkube-User-Issuer` | request | The end user the call acts for, percent-encoded. Accepted only from callers with `assertsUser`, passed unchanged to every tool call, never to the model. |
| `Crewkube-Budget` | request | The remaining budget of the caller's call tree, such as `duration=40s, depth=2, toolCalls=10, modelCalls=5, tokens=20000, agentInvocations=3`. It lowers the agent's limits for this call. Gates send it on peer calls. |
| `Crewkube-Budget-Used` | response | What the call used, in the same form; the calling gate refunds the rest of the share it reserved. |
| `Crewkube-Call-Chain` | request | The agents the call passed through, comma-separated. A chain that already holds this agent is refused with `CallCycle`. |

## Asynchronous runs

With `Prefer: respond-async`, the gate checks the call (token, caller, input schema, input guardrails), stores it as an [AgentRun](agentrun.md), and answers `202 Accepted` with `{"runId", "status"}`, `Location: /v1/runs/{id}`, and `Crewkube-Run-Id`. Any replica of the agent runs it when a concurrency slot is free. Only the caller (and user) that started a run can read or cancel it; for anyone else it is `404 NotFound`. A run ends `Succeeded`, `Failed`, `Cancelled`, or `Interrupted`; an interrupted run is not resumed.

## Errors

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details (`application/problem+json`) with a `code`:

| Status | `code` | Meaning |
|---|---|---|
| 400 | `InvalidInput` | The input does not match the interface's schema, or a header is invalid. |
| 400 | `UserContextRequired` | The interface requires `Crewkube-User`. |
| 401 | `Unauthenticated` | No token, or a token that is invalid, expired, or for another audience. |
| 403 | `Forbidden` | The caller is not allowed on this interface, or sent a user context without `assertsUser`. |
| 404 | `NotFound` | Unknown interface, version, or run. |
| 413 | `PayloadTooLarge` | The body is larger than 1 MiB, or larger than 256 KiB for an asynchronous run. |
| 422 | `BudgetExceeded` | The call reached a budget limit, here or in a peer agent below it. |
| 422 | `CallCycle` | A tool call would come back to an agent already in the call chain. |
| 422 | `GuardrailViolation` | An input guardrail blocked the call. |
| 429 | `RateLimited` | The agent's queue of asynchronous runs is full; retry after `Retry-After`. |
| 502 | `InvalidOutput` | The model's output does not match the schema, also after one repair. |
| 502 | `OutputBlocked` | An output guardrail blocked the answer. |
| 502 | `ToolFailed` | A tool failed in a way the runner could not recover from. |
| 503 | `Overloaded` | The replica is at its concurrency limit; retry after `Retry-After`. |
| 503 | `ModelUnavailable` | The model provider did not answer or refused, or the gate's circuit breaker is open after three failures in a row (`Retry-After`). |
| 504 | `DeadlineExceeded` | The call reached `maxDuration`. |
| 500 | `Internal` | An unexpected error in the agent. |
