# Gate

!!! info "In v0.2"
    The gate checks caller tokens, allowed callers, and the user context, validates input and output, enforces guardrails, budgets across the call tree, and concurrency, mediates model and tool calls, stores asynchronous runs, serves discovery and OpenAPI, and writes metrics, traces, and an audit line. Sessions and memory follow with the versions named below.

Every agent Pod runs two containers: the [runner](runner.md) and the **CrewKube gate**, a sidecar that is the same for every runner. The gate is the agent's only way in and out. It serves the agent's external API and mediates every remote call the runner makes. It enforces identity, schemas, guardrails, budgets, and policies, holds all credentials, and keeps runs, sessions, and memory scoped to their owners.

<figure markdown="span" id="figure-7-1">
  ![The CrewKube gate: callers reach the agent only through the gate, which checks the call, records the run, and calls the runner on loopback; every call the runner makes to tools, peer agents, the model gateway, or memory goes back through the gate; the result passes the output checks on the way out](../assets/diagrams/gate-overview.svg)
  <figcaption>Figure 7.1 · The gate is the agent's only way in and out</figcaption>
</figure>

## Gate and runner

**The gate is the infrastructure runtime, the runner is the intelligence runtime, and the [runtime contract](runner.md#runtime-contract) is the boundary between them.** Security and correctness never depend on runner code: the gate's checks are the authoritative ones, whichever runner the agent uses.

<figure markdown="span" id="figure-7-2">
  ![Agent Pod: the gate is the infrastructure runtime, the runner the intelligence runtime](../assets/diagrams/agent-pod.svg)
  <figcaption>Figure 7.2 · Agent Pod: two runtimes, one contract</figcaption>
</figure>

| CrewKube gate | Runner |
|---|---|
| Serves the agent's Service; the runner listens on loopback only | Serves the runner protocol on loopback |
| Authenticates callers and checks `allowedCallers` and the user context | Runs the agent loop |
| Validates input and output against the interface schemas | Returns output in the schema it is given |
| Assigns run IDs, stores asynchronous runs, handles cancellation and idempotency keys | Stops when the connection closes |
| Loads, checks, and appends session history | Uses the history it is given, keeps none |
| Holds the agent's tokens for tools, peers, and the model gateway; validates tool arguments; forwards every call | Builds the prompt, chooses tools, interprets their results |
| Enforces deadlines and budgets; exports metrics, traces, and the audit log | Exports agent-loop traces |

A runner therefore has no database, session manager, credential store, authorization, or scheduler of its own. Asynchronous runs, sessions, events, budgets, and caller authorization come from the gate for every runner. **The runner decides which tool to call; the gate decides whether the call is permitted.**

## One call through the gate

<figure markdown="span" id="figure-7-3">
  ![One run: the gate creates the run, the runner reasons, every model and tool call is authorized by the gate, and the gate validates the output](../assets/diagrams/execution-lifecycle.svg)
  <figcaption>Figure 7.3 · One run: the runner decides, the gate permits</figcaption>
</figure>

**Coming in**, the gate:

1. verifies the caller's token and checks it against `allowedCallers` ([Security](security.md#controls));
2. accepts a user context only from callers that may assert one ([User context](security.md#user-context));
3. validates the input against the interface's schema and runs the input [guardrails](interfaces.md#guardrails);
4. applies limits and the remaining [budget](security.md#budgets-across-call-chains), and answers at once with `503` or `429` when the agent is busy;
5. creates the [run](interfaces.md#runs), deduplicates idempotency keys, and loads the [session](interfaces.md#sessions) if there is one;
6. calls the runner with the validated input, the run's execution token, and the remaining limits.

**Going out**, every call the runner makes passes the gate again. The runner sends the run's execution token with each call, so the gate knows which run it belongs to:

| Call | What the gate does |
|---|---|
| [Tool](tools.md#how-a-tool-call-works) | One route for every target type. The gate validates the arguments, checks that the tool is declared, and forwards the call over HTTP, MCP, or A2A with the agent's own token, the user context, and the trace. The runner needs no MCP client; for harnesses that take tools only from MCP servers, the gate offers the same route as an MCP server (v0.3). A tool that needs [approval](tools.md#approval) waits for an approver first. With [tool search](tools.md#many-tools), the gate also serves `tools_search` and `tools_call`. |
| Peer agent | Forwarded to the peer's interface with the call chain and a share of the remaining budget. |
| [Model](models.md) | The runner uses its provider SDK with the gate as base URL. The gate checks the allowed model, budget, and rate limits, counts tokens, and forwards the call to the model gateway, which adds the key. |
| [Memory and knowledge](memory.md) | Served by the gate as tools, scoped to the user or caller of the run. The model never names a user. |

<figure markdown="span" id="figure-7-4">
  ![Model calls go through the gate: the runner sends the execution token, the gate checks it and forwards the call to the model gateway with its own token](../assets/diagrams/model-invocation.svg)
  <figcaption>Figure 7.4 · Model calls go through the gate</figcaption>
</figure>

Tool calls take the same path; see [Figure 4.2](tools.md#figure-4-2).

**On the way back**, the gate validates the output against the schema, runs the output guardrails, checks a decision's confidence, appends a successful turn to the session, and writes the audit record. Along the way it records the run's [timeline](interfaces.md#timeline-and-run-events), which callers can follow as it grows.

## Ports

| Port | Who calls it | What it serves |
|---|---|---|
| `8080` | Callers, through the agent's Service on port 80 | Interfaces, runs, sessions, memory, and discovery; `/health/*` for the kubelet, the only routes without a caller token |
| `9090` | Prometheus, from the monitoring namespaces | Metrics at `/metrics` |
| `127.0.0.1:8082` | The runner only | Tools, models, telemetry, artifacts, and checkpoints, each with the execution token |
| `127.0.0.1:8081` | The gate only | The runner protocol; the runner's health checks are forwarded through the gate, because the kubelet cannot reach loopback |

The generated NetworkPolicy admits only the gate's ports: `8080` from the cluster, `9090` only from the monitoring namespaces. Credentials are mounted into the gate container only; the runner never sees a key.

## Configuration

The operator generates the gate's configuration from the Agent, so it is never written by hand. Agent changes roll out as a new [revision](agent.md#lifecycle). [Policy](policies.md#when-a-policy-changes) changes do not restart Pods: the gate reloads them from its own file, and every run records the policy digest that applied.

## Errors

The gate answers with [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details and stable codes:

| Code | Status | Meaning |
|---|---|---|
| `InvalidInput` | 400 | The input does not match the schema |
| `UserContextRequired` | 400 | The interface requires a user context |
| `Unauthenticated` | 401 | No valid caller token |
| `Forbidden` | 403 | The caller is not allowed |
| `NotFound` | 404 | Unknown interface, version, or run; `SessionNotFound` for sessions |
| `SessionBusy` | 409 | The session is already processing a turn |
| `SessionConflict` | 412 | The session changed since the caller read it |
| `PayloadTooLarge` | 413 | The input is too large |
| `BudgetExceeded` | 422 | A limit or the call chain's budget is used up |
| `CallCycle` | 422 | The agent is already in the call chain |
| `GuardrailViolation` | 422 | An input guardrail blocked the call |
| `RateLimited` | 429 | The agent's queue is full; retry after `Retry-After` |
| `Internal` | 500 | An unexpected error |
| `InvalidOutput` | 502 | The model's output failed the schema |
| `ToolFailed` | 502 | A tool call failed |
| `OutputBlocked` | 502 | An output guardrail blocked the result |
| `PolicyViolation` | 503 | A `Hard` policy rule suspended the agent; not retryable |
| `Overloaded` | 503 | The replica is at its concurrency limit; retry after `Retry-After` |
| `ModelUnavailable` | 503 | The model provider is rate-limiting or failing |
| `DeadlineExceeded` | 504 | The run ran out of time |

On shutdown the gate stops accepting calls and lets running calls finish within the grace period; asynchronous runs that do not finish in time end `Interrupted`.

## Telemetry

The gate exports metrics and traces for every run with OpenTelemetry, and forwards the runner's traces under the same trace. Prompts, payloads, and usernames stay out of default telemetry. Because telemetry is often sampled, the gate also writes one audit log line per run, without payloads, that is never sampled.
