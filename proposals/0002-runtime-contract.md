# 0002: Runtime contract

| | |
|---|---|
| **Status** | Accepted: contract 1.0, implemented in v0.6 and frozen with `crewkube.com/v1beta1`; a change is a new contract version (§6) |
| **Contract version** | 1.0 (v1beta1: everything of 0.5, frozen with the API; the gate runs `1.x` runners only, since a new major version has no previous minor, §6); 0.5 (v0.5: artifacts, §4.5; model requests with provider-run tools refused, §4.2); 0.4 for v0.4 ( checkpoints and resume, §3.6; tool calls waiting for an approval, §4.3; runs in their own Job, §1); 0.3 for v0.3 (history and state, §3.1; streaming, §3.5; user context for local tools, §3.1; the tool route over MCP, §4.4; model settings, §2; one minor version of compatibility, §6); 0.2 for v0.2 (the tool route, §4.3; `tokenProbabilities`, §6); 0.1 for v0.1 |
| **Created** | 2026-12-15, from the step 1 spike ([results](implementation-v0.1.md#spike-results-step-1-2026-12-15)) |
| **Depends on** | [0001](0001-architecture.md) §4 (gate and runner), §5 (model providers), §14.1 (demo decisions) |

The runtime contract is everything a runner and the CrewKube gate agree on inside an agent Pod: the runner protocol the gate calls, the internal endpoints the runner calls, the execution token that ties them to a run, health, capabilities, configuration, errors, and shutdown. Nano is its reference implementation; any runner that passes the contract tests (§11) can replace it.

**Scope.** This version specifies what v0.1 to v0.5 need, normatively. Parts that later releases add have their routes and names reserved in §10 so nothing collides with them, but are not specified yet. "Must", "should", and "may" are used as in RFC 2119.

## 1. Pod layout

| Container | Listens on | Reachable from |
|---|---|---|
| `crewkube-gate` | `:8080` interfaces, runs, discovery, `/health/*`; `:9090` `/metrics`; `127.0.0.1:8082` internal endpoints | `8080` through the agent's Service (port 80); `9090` from monitoring namespaces only; `8082` only inside the Pod |
| runner | `127.0.0.1:8081` runner protocol | only inside the Pod |

- The runner **must** bind to loopback only. Anything it serves on another address is a contract violation.
- Only the gate container holds credentials: its ServiceAccount token (a projected volume; the Pod sets `automountServiceAccountToken: false`), the gate configuration (callers, model gateway address), and later any tool credentials. The runner gets none.
- In `Job` mode (from `0.4`, 0001 §9) the Pod runs one async run and ends: the runner is a sidecar container (an init container with `restartPolicy: Always`), started before the gate and sent `SIGTERM` once the gate has finished the run and exited. The runner needs nothing new for it; §8 applies.
- The runner's root filesystem is read-only. From `0.5` it gets one writable directory, `/workspace`: an `emptyDir` of at most 1 GiB that lives as long as the Pod (a `Job` mode run starts with an empty one), for files an execution works on, such as a coding agent's checkout.
- The runner **must** send every remote call through the gate's internal endpoints (§4). The NetworkPolicy blocks everything else (0001 §7.1); a conforming runner does not depend on that.

## 2. Configuration

The operator mounts the agent's effective configuration read-only into both containers. The runner reads `/etc/crewkube/agent/config.json` at startup and **must not** start serving `/health/ready` with `200` until it has validated it. A change rolls out as a new Pod (the ConfigMap's name carries its digest), so a runner never reloads it.

```json
{
  "contract": "0.3",
  "gateURL": "http://127.0.0.1:8082",
  "agent": {"namespace": "shop", "name": "support"},
  "instructions": "You answer customer questions about orders.",
  "model": {
    "provider": "local",
    "protocol": "openai-chat",
    "name": "qwen3:0.6b",
    "baseURL": "http://127.0.0.1:8082/internal/models/local",
    "settings": {"temperature": 0.2, "maxOutputTokens": 2048}
  },
  "interfaces": [
    {
      "name": "ask",
      "version": "v1",
      "instructions": "",
      "inputSchema": {"type": "object", "properties": {"prompt": {"type": "string"}}, "required": ["prompt"], "additionalProperties": false},
      "outputSchema": {"type": "object", "properties": {"text": {"type": "string"}}, "required": ["text"], "additionalProperties": false}
    }
  ],
  "skills": [
    {
      "name": "incident-triage",
      "description": "Triage an incident. Use when an alert or incident is given.",
      "path": "/etc/crewkube/skills/incident-triage",
      "files": ["SKILL.md", "severity-scale.md"],
      "digest": "3f9c1a2b7d4e"
    }
  ]
}
```

- `gateURL` is the base URL of the gate's internal endpoints (§4), from contract `0.2`; the runner builds the tool route (§4.3) from it.
- `model.protocol` names the API the runner speaks to the gate (§5); `model.baseURL` is what the runner passes to its provider SDK as the base URL. `model.type` is the ModelProvider's type, for telemetry (`gen_ai.provider.name`, §9) only.
- `model.settings` (from `0.3`) holds the ModelProvider's settings for this model name (0001 §5, `models[]`): `temperature` and `maxOutputTokens`, each optional. The runner **must** send them with every model request: `temperature` as the protocol's `temperature`, `maxOutputTokens` as `max_tokens` (both protocols). When `limits.tokens` is set, the runner caps the output tokens it asks for at what that limit leaves. Without `maxOutputTokens`, a runner speaking `anthropic-messages`, which requires `max_tokens`, picks its own cap (nano: 4096). Without `settings`, the provider's defaults apply.
- Unknown fields **must** be ignored, so the operator can add fields within a contract minor version.
- `contract` is the version the configuration follows. A runner **must** accept a configuration of its own major version and its own or the next minor version, because a gate accepts runners one minor version older (§6); everything the newer minor version adds is optional for it.
- An interface may carry `description` (for discovery; runners may ignore it).
- A **decision interface** (0001 §3) also carries `decision`: `options` (a list of `{name, description}`, sorted by name), `reason` (boolean), and `examples` (a list of `{input, decision}`). Its `outputSchema` is generated by the operator: `decision` (an enum of the option names), `reason` (a string, required when `reason` is true), `confidence` (a number from 0 to 1), and `unsure` (a boolean), with `decision` and `unsure` required. A runner that has no token probabilities omits `confidence` and sets `unsure` to `false`. A runner with the `tokenProbabilities` capability (§6) sets `confidence` to the joint probability of the tokens that spell the chosen option (0001 §3) when the model returned them, and `unsure` to `false`; the gate applies `minConfidence` and `whenUnsure` itself, so runners need no threshold logic. Nano asks the model only for `decision` (and `reason`), with the options, their descriptions, and the examples in the system prompt.
- An interface with a session (0001 §6.8) carries `session` (from `0.3`): `{"stateSchema": {...}}` when the interface declares session state, otherwise `{}`. Its executions get `history`, and with `stateSchema` also `state` (§3.1).
- `skills` lists the skills the agent may load: `name`, `description`, `path` (`/etc/crewkube/skills/<name>`), `files` (paths relative to `path`, `SKILL.md` first), and `digest`. The operator mounts them read-only into the runner container only; `SKILL.md` holds the frontmatter (`name`, `description`) and the instructions. Script files are absent when the Agent sets `ignoreScripts`. A runner **must not** report ready if a listed file is missing. Nano reads them at startup, names each skill and its description in the system prompt, and offers a `load_skill` tool (argument `name`) that returns `SKILL.md` and the files; the tool is offered only while a skill is unloaded, and each skill loads once per execution.
- The gate's own configuration (allowed callers, audience, upstream addresses) is a separate file mounted only into the gate and is not part of this contract.

## 3. Runner protocol (gate → runner)

Plain HTTP/1.1 and JSON on `127.0.0.1:8081`. Four routes are mandatory:

| Route | Answer |
|---|---|
| `GET /health/live` | `200` while the process can serve requests. Must not depend on the model or the gate. |
| `GET /health/ready` | `200` once the configuration is loaded and valid and the runner accepts executions; `503` otherwise, and from the start of shutdown (§8). |
| `GET /v1/capabilities` | The capability descriptor (§6). |
| `POST /v1/execute` | Runs one execution synchronously and answers with its result. |

Health routes **must** answer within one second and need no body.

### 3.1 Execute request

```http
POST /v1/execute HTTP/1.1
Content-Type: application/json
traceparent: 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01
```

```json
{
  "runId": "7d1f0c9e2b4a4e0f9a8c6b5d4e3f2a1b",
  "executionToken": "q3J…",
  "interface": {"name": "ask", "version": "v1"},
  "input": {"prompt": "Where is order 4711?"},
  "deadline": "2026-12-15T14:03:07.120Z",
  "limits": {"modelCalls": 10, "toolCalls": 20, "tokens": 50000}
}
```

| Field | Meaning |
|---|---|
| `runId` | The run this execution belongs to. The runner puts it in its logs and spans; it means nothing else to it. |
| `executionToken` | The run's token for every outbound call (§4.1). Opaque; the runner must not parse, store beyond the execution, or log it. |
| `interface` | Which configured interface is called. Its schemas and instructions come from the configuration. |
| `input` | The caller's input, already validated by the gate against the interface's `inputSchema`. |
| `deadline` | RFC 3339 time, by which the result must be returned. Gate and runner share the node's clock. |
| `limits` | Remaining budget for this execution. Every field is optional; an absent field means no limit from the gate. The runner stops cleanly when one is reached and answers `BudgetExceeded`. The gate enforces the same limits independently. |

From `0.3`, three optional fields, each sent only when it applies:

| Field | Sent when | Meaning |
|---|---|---|
| `history` | The interface has a `session` and the runner declares `history` (§6) | The session's earlier turns, oldest first, as `[{"input": {...}, "output": {...}}]`: each turn's validated input and output, never tool calls or tool results. The gate has already truncated it to the session's `maxTurns` and `maxHistoryTokens`. The runner gives the model these turns before the new input, in its own message format. An empty list is the session's first turn. |
| `state` | The interface's `session` has a `stateSchema` | The session's current state, an object valid against `stateSchema`; absent on the first turn. The runner gives it to the model and returns the new state (§3.2). |
| `userContext` | The call carries a user context and the runner declares `nativeTools` | `{"username": "...", "issuer": "..."}` (issuer optional), for the runner's own local tools, which act for that user. The runner **must not** put it into a prompt, a log line, or a span. Tools through the gate never need it: the gate passes the user on itself. |

The gate sends `traceparent` (W3C Trace Context); the runner continues the trace. Later contract versions add fields (§10); runners ignore fields they do not know.

### 3.2 Execute response

Success is `200` with:

```json
{"output": {"text": "Order 4711 left the warehouse yesterday."}, "skillsLoaded": ["order-tracking"]}
```

`skillsLoaded` is optional: the names of the skills the runner loaded in this execution. The gate writes the names of the agent's own skills among them into its audit line and ignores the rest.

`state` is required, and only allowed, when the interface's `session` has a `stateSchema`: the new session state, an object. The gate validates it against `stateSchema` like the output; a missing or invalid state fails the turn with `InvalidOutput` and leaves the session unchanged. Nano asks the model for one JSON object `{"output": ..., "state": ...}` built from both schemas, repairs it once, and returns the two parts separately.

The gate validates `output` against the interface's `outputSchema` and answers `InvalidOutput` (`502`) if it fails. The runner should produce valid output itself: nano sends the schema to the model as structured output and repairs once (0001 §14.1 decision 6).

A failure is an RFC 9457 problem (`application/problem+json`) with the stable code in `code`. A runner may return only these codes; the gate passes them on to the caller with their status, and turns anything else into `Internal` (`500`):

| Code | Status | When the runner returns it |
|---|---|---|
| `InvalidOutput` | 502 | The model did not produce schema-valid output after the runner's repair attempts. |
| `ModelUnavailable` | 503 | The model call failed or was rate-limited (the gate passes on `Retry-After` if the runner sets it). |
| `BudgetExceeded` | 422 | A limit from `limits` was reached before a result. |
| `CallCycle` | 422 | The tool route answered `CallCycle` (§4.3). |
| `ToolFailed` | 502 | The tool route failed in a way the model cannot act on (§4.3), or a tool call failed and the runner could not continue without it. |
| `DeadlineExceeded` | 504 | The runner stopped at the deadline. |
| `ServerToolNotAllowed` | 502 | From `0.5`: the gate refused a model request for a provider-run tool (§4.2). |

A runner that cannot parse the request answers `400` with any code; that is a gate bug and reaches the caller as `Internal`.

### 3.3 Cancellation

The gate cancels an execution by closing the connection: when the caller disconnects, at the deadline, or when the Pod shuts down. The runner **must** then stop: cancel its in-flight outbound calls within one second and make no new ones. No answer is expected.

### 3.4 Concurrency and isolation

The gate sends at most `maxConcurrency` (§6) executions at once. Executions are independent (0001 §4.2, Isolation): no conversation, files, caches with user data, or execution tokens survive an execution or are visible to a concurrent one. Configuration, compiled schemas, and connection pools may be shared.

### 3.5 Streaming

A runner that declares `streaming` (§6) also serves `POST /v1/execute/stream`. The gate uses it for a caller that asks for a stream (`Accept: text/event-stream`, 0001 §6.8); it never sends it to a runner without the capability, and then sends the result as one final event itself.

The request is the execute request (§3.1). The answer is `200` with `Content-Type: text/event-stream` and these events, in this order:

| Event | Data | |
|---|---|---|
| `delta` | `{"text": "..."}` | Zero or more: text as the model writes it, for display only. The concatenated deltas need not equal the output. |
| `result` | The execute response (§3.2) | Exactly one, last, on success. The gate validates it as for `/v1/execute`; only this event counts. |
| `error` | A problem (§3.2), with the same codes | Exactly one, last, on failure. |

A failure before the first event may also be answered as a plain problem with its status. Cancellation is the same as for `/v1/execute` (§3.3): the gate closes the connection. A stream that ends without `result` or `error` is a failed execution (`Internal`).

### 3.6 Checkpoints and resume

A runner that declares `checkpoints` (§6, from `0.4`) may save its progress during an execution, so an execution that dies (the Pod ends, the runner crashes) can go on from its last checkpoint instead of from the start (0001 §6.1).

**Saving.** `PUT /internal/checkpoints/{runId}` with the execution's token and any JSON value of at most 1 MiB, the runner's own format. The gate stores it with the run and answers `204`; a newer checkpoint replaces the older one. The gate answers `409 CheckpointsUnavailable` when the run cannot keep checkpoints (a synchronous run, or a namespace whose run store is not PostgreSQL); the runner then goes on without them. A failed save never fails the execution.

**Resuming.** A caller asks for it with `POST /v1/runs/{id}:resume` on an `Interrupted` run that has a checkpoint. The gate claims the run again and calls `POST /v1/executions/resume` with the execute request (§3.1: the original input, a new `runId`-bound execution token, a new `deadline`, the remaining `limits`) and `checkpoint`, the last stored value. The answer is the execute response (§3.2) or a problem, as for `/v1/execute`. Tool calls already recorded in the run's timeline keep their idempotency keys (`<runId>-<n>`); the gate numbers the resumed execution's tool calls after them, so a target that honours `Idempotency-Key` does not repeat a call. Without the capability or a checkpoint, the gate answers the caller `409 ResumeUnsupported`.

## 4. Internal endpoints (runner → gate)

On `127.0.0.1:8082`. Every request carries the run's execution token.

### 4.1 Execution token

- 256 random bits, opaque, issued by the gate per run, held only in the gate's memory, valid only while its run is active (decision 4). A request with a missing, unknown, or expired token gets `401 Unauthenticated`.
- The runner sends it where the provider's SDK sends its API key, so an unmodified SDK works: `Authorization: Bearer <token>` for `openai-chat`, `x-api-key: <token>` for `anthropic-messages`. The gate accepts either header on every internal route and removes both, and `api-key`, before forwarding.
- It attributes a call to its run (budget, call chain, trace, audit). It is not a boundary against a malicious runner, which holds the tokens of all its runs; the boundaries against the runner are credentials and the network (0001 §4.2).

### 4.2 Model passthrough

`/internal/models/{provider}/{path}`, where `{provider}` is the name of the `ModelProvider` the Agent uses. The gate checks the token, checks the path against the protocol's allowed routes, enforces the allowed model and the run's limits, reads token usage from the answer, and forwards the request otherwise unchanged:

- to the namespace's model gateway, which adds the provider's key (0001 §5), or
- directly to an in-cluster provider without a key (the demo's case, decision 11).

Streaming answers (`text/event-stream`) are passed on as they arrive. There is no translation between protocols: the runner speaks the protocol of its provider type.

**Responses API** (from `0.5`). A provider of protocol `openai-chat` also takes `POST /responses` (OpenAI's Responses API) from a runner that declares the protocol `openai-responses`, such as a coding agent that speaks nothing else (0001 §14.6 V9). The gate reads token usage from the `response` of the answer (or of its `response.completed` event) and forwards the request unchanged; a provider without a Responses API answers with its own error, which the runner reports as `ModelUnavailable`. For a `namespace` tool (tools grouped by the runner, such as an MCP server's) each tool inside counts on its own; `custom` and `local_shell` tools run in the runner and count as function tools.

**Provider-run tools** (from `0.5`). A model request may carry only plain function tools. The gate refuses a request that carries a tool the provider runs itself (web search, web fetch, code execution, an MCP connector in the request, and any tool type it does not know) unless the Agent lists it in `model.serverTools` (0001 §14.6 V4), with `400 ServerToolNotAllowed` (`application/problem+json`). Such tools reach the internet for the agent, past the egress boundary and the gate's tool checks. The runner ends the execution with that code.

### 4.3 Tools

Every non-local tool goes through two routes, whatever its target (peer agent, service, or `ToolProvider`; 0001 §3). A runner calls them with the execution's token, like model calls (§4.1).

**Definitions.** `GET /internal/tools` answers

```json
{"tools": [{"name": "lookupOrder", "description": "Look up an order by its ID.",
            "inputSchema": {"type": "object", "properties": {"orderId": {"type": "string"}}, "required": ["orderId"]}}]}
```

with the tools the model may see in this execution, in a stable order; an Agent without tools gets an empty list. The runner reads them once per execution, with that execution's token, and offers exactly these to the model; it must not offer others through the gate. The list can differ between executions, because the gate discovers the schemas of ToolProvider tools at runtime. The descriptions are the Agent's, never a tool server's.

**Calls.** `POST /internal/tools/{name}/invoke` with `{"arguments": {...}}`, the arguments the model wrote. The gate validates them against the tool's input schema, checks the budget, forwards the call within the run's deadline, and answers `200` with one of:

| Body | Meaning | The runner |
|---|---|---|
| `{"result": <any JSON>}` | The tool answered. | Gives the result to the model. |
| `{"error": {"code": "…", "detail": "…"}}` | The call failed in a way the model can act on: `InvalidInput` (the arguments do not match the schema), `Forbidden` (the destination refused), `ToolFailed` (the target failed, timed out, or is unreachable). Later versions add codes (approval rejected, a blocked tool result); runners treat unknown codes the same way. | Gives the code and detail to the model as the tool result, so it can correct the arguments, try another tool, or give up. |

Anything else is a problem (`application/problem+json`) that ends the execution: `401 Unauthenticated` (no live token), `404 NotFound` (a tool not in the list), `422 BudgetExceeded` (`limits.toolCalls` or the run's budget is used up), `422 CallCycle` (the tool's target is an agent already in the call chain), `504 DeadlineExceeded`. The runner answers the execution with the problem's code for those three, and with `ToolFailed` for the others. The gate fails a call whose tool call met a cycle with `CallCycle` whatever the runner answers.

**Waiting for an approval** (from `0.4`). A call to a tool with `approval` (0001 §3) stays open while the gate waits for an approver, up to the run's deadline. The runner **must not** end a tool call by a timeout of its own before the execution's `deadline`; an MCP client sets its request timeout to the remaining deadline (§4.4). A rejection or a timed-out approval answers `200` with `{"error": {"code": "ApprovalRejected", "detail": "…"}}` (the detail names who rejected it and why, or that nobody answered in time), which the runner gives to the model like any tool error.

A model call that names a tool not in the list is answered by the runner itself, without calling the gate, with a tool result saying the tool does not exist. Closing the connection cancels a tool call, like a model call (§3.3). The runner counts tool calls against `limits.toolCalls` and stops cleanly when it is reached; the gate enforces the same limit.

### 4.4 Tool route over MCP

From `0.3` the gate also serves the tool route as an MCP server at `/internal/mcp`, for harnesses that take tools only from MCP servers (0001 §4.2, Tool route over MCP). It is the same route in another form: the same tools, checks, budget, and timeline as §4.3; a runner may use either form, or both.

- **Transport.** Streamable HTTP, protocol version `2026-07-28` with fallback to `2025-11-25`; only `POST` with JSON answers (`GET` answers `405`); no `Mcp-Session-Id`, so every request stands alone.
- **Token.** Every request carries the execution's token as `Authorization: Bearer <token>` (§4.1), set once in the harness's MCP client configuration for the execution's connection; without a live token the gate answers `401`.
- **Methods.** `initialize` (capabilities: `tools` only), `notifications/initialized` (answered `202`), `ping`, `tools/list` (exactly the tools of `GET /internal/tools` with the same descriptions and schemas, in one page; the order may differ), and `tools/call`. Anything else is the JSON-RPC error `-32601`.
- **Results.** A tool result is `{"content": [{"type": "text", "text": "<the result as JSON>"}], "structuredContent": <the result, when it is an object>}`. An error the model can act on (§4.3) is a result with `"isError": true` and the text `<code>: <detail>`. A problem that ends the execution is a JSON-RPC error `-32000` whose `data` is the problem; the runner ends the execution with its code as in §4.3.

### 4.5 Artifacts

From `0.5`, large inputs and outputs travel as artifact references instead of inline JSON (0001 §6.5, §14.4 P1–P3). A schema field annotated `"format": "crewkube-artifact"` holds a reference:

```json
{"uri": "s3://artifacts/shop/support/0b9e…/report.pdf", "mediaType": "application/pdf",
 "size": 48213, "digest": "sha256:9f2c…"}
```

**Writing.** `PUT /internal/artifacts/{name}` with the execution's token, the content as the body, and its `Content-Type`. `{name}` is 1 to 128 characters of `[a-z0-9._-]`, unique within the run. The gate streams the content to the namespace's artifact store under `<namespace>/<agent>/<runId>/<name>` and answers `201` with the reference, which the runner places in its output. Problems: `409 ArtifactsUnavailable` (no artifact store serves the namespace; `503` when it fails), `409 ArtifactExists` (the name was already written in this run), `413 PayloadTooLarge` (over `limits.maxArtifactBytes`).

**Reading.** `GET /internal/artifacts?uri=<uri>` with the execution's token answers the content with its media type, for a reference that appears in the execution's input, in one of its tool results, or that it wrote itself. The gate also checks that the object lies under the namespace's prefix and that its digest matches the reference. Anything else is `404 NotFound`, so a runner cannot read an object it was never given.

A runner that never uses artifacts needs no change: references are ordinary JSON objects to it.

## 5. Model protocols and provider types

| Provider type | Protocol | Runner sends (path after `baseURL`) | Forwarded to (upstream base) | Key added by the model gateway |
|---|---|---|---|---|
| `openai` | `openai-chat` | `POST /chat/completions` | `https://api.openai.com/v1` | `Authorization: Bearer` |
| `azure-openai` | `openai-chat` | `POST /chat/completions` (`model` = deployment name) | `https://<resource>.openai.azure.com/openai/v1` | `api-key` |
| `gemini` | `openai-chat` | `POST /chat/completions` | `https://generativelanguage.googleapis.com/v1beta/openai` | `Authorization: Bearer` |
| `openai-compatible` | `openai-chat` | `POST /chat/completions` | the provider's `url` (for example `http://ollama:11434/v1`) | `Authorization: Bearer`, if it has a key |
| `anthropic` | `anthropic-messages` | `POST /v1/messages` | `https://api.anthropic.com` | `x-api-key` |

- The gate forwards only the routes in this table and answers `404 NotFound` for anything else, so a runner cannot reach files, batches, fine-tuning, or other provider APIs through the agent's key.
- Provider headers other than the key (for example `anthropic-version`) pass through unchanged.
- What each protocol offers differs, and runners must not assume more (checked 2026-12-15, 0001 §14 #22): Gemini's OpenAI-compatible API is in beta and does not document token probabilities; Anthropic is reached through its own Messages API because its OpenAI-compatible layer is not meant for production use. Decision confidence needs token probabilities (`openai`, `azure-openai`, vLLM through `openai-compatible`); an `openai-compatible` provider declares them with `capabilities: [tokenProbabilities]` on the `ModelProvider`; the operator refuses `minConfidence` on other providers, and on runners without the `tokenProbabilities` capability (`ConfidenceUnsupported`).
- Providers with request signing (for example Amazon Bedrock) need a model gateway that signs; they are not provider types in v0.1.

## 6. Capability descriptor

`GET /v1/capabilities`:

```json
{
  "contract": "0.3",
  "harness": "nano",
  "version": "0.1.0",
  "protocols": ["openai-chat", "anthropic-messages"],
  "capabilities": [],
  "maxConcurrency": 4
}
```

| Field | Meaning |
|---|---|
| `contract` | The contract version the runner implements, `MAJOR.MINOR`. |
| `harness` | The runner's name. |
| `version` | The runner's own version, for status and telemetry. |
| `protocols` | The model protocols (§5) it speaks; `openai-responses` (from `0.5`, §4.2) serves an `openai-chat` provider. |
| `capabilities` | Optional capabilities it supports, from a fixed list (unknown names are ignored): `history` (sessions: `history` and `state`, §3.1), `streaming` (§3.5), `nativeTools` (local tools; gets `userContext`, §3.1), `skills`, `codeExecution`, from `0.2` `tokenProbabilities` (decision confidence, §2), and from `0.4` `checkpoints` (§3.6) |
| `maxConcurrency` | The most executions it serves at once; `1` for a runner with sequential isolation only. |

The gate reads the descriptor before it reports ready. It stays not ready while the contract version is incompatible, the Agent's provider protocol is not in `protocols`, or a capability the Agent needs is missing: `history` for an interface with a session, `tokenProbabilities` for `minConfidence`. It reports that as `UnsupportedCapability` in the Agent's `Degraded` condition (dependency `runner`), because only the gate sees the descriptor (0001 §4.2). A stream (§3.5) is not a need: without `streaming` the gate sends the whole result as the stream's only event. Compatibility: up to contract `0.2`, gate and runner must have the same `MAJOR.MINOR`. From `0.3`, the gate also accepts a runner of the previous minor version (a `0.3` gate runs `0.2` and `0.3` runners), because custom runners are supported from v0.3 and must keep working across one CrewKube release. Everything a minor version adds is a capability in this descriptor, so the gate never sends an older runner a field or route it does not know; an Agent that needs such a feature on an older runner gets `UnsupportedCapability`. From `1.0`, minor versions only add (0001 §14.2 D2).

## 7. Health and probes

- The gate's liveness (`/health/live`) checks the gate only.
- The gate's readiness (`/health/ready`) requires the gate to be ready and the runner to answer `/health/ready` with `200` and a compatible descriptor (§6).
- The runner container's liveness probe goes through the gate path `/health/runner/live` on `8080`, which forwards to the runner's `/health/live`, because the kubelet cannot reach loopback (decision 5). Its thresholds tolerate a gate restart (for example `failureThreshold: 6`, `periodSeconds: 10`), so a hung runner is restarted but a gate restart does not take the runner with it.

## 8. Shutdown

The gate gets `SIGTERM` first; the runner gets it 6 seconds later (a `preStop` sleep), after the gate's drain delay, so the calls the gate takes while its endpoint is removed still reach a running runner. Once it has it, each container:

1. Start answering `/health/ready` with `503`; accept no new work (the gate stops taking calls, the runner no new executions).
2. Let running executions finish until their deadline.
3. Exit.

The Pod's `terminationGracePeriodSeconds` is the interface timeout plus a margin. The gate keeps its internal endpoints open until its own running calls are finished, so a runner can complete its last model calls.

## 9. Telemetry and logs

- Runner logs go to stdout as JSON lines with `runId`; they never contain the execution token, the input, or the output unless an operator turns on debug logging.
- Runner spans use the OpenTelemetry GenAI conventions (0001 §4.2) and go to the gate's OTLP endpoint (§10), which forwards them. From step 12 of v0.1.

## 10. Reserved for later versions

Routes and names that later contract versions specify. A runner must not use them for anything else.

| Name | Purpose | Release |
|---|---|---|
| `POST /internal/otlp/v1/traces` (gate) | Runner spans, forwarded to the collector | v0.1 (step 12) |

## 11. Contract tests

`test/contract` holds a Go suite that checks a runner against this contract with a fake gate (internal endpoints backed by the fake model). Nano runs it on every `make test`. From v0.2 the suite also runs against a runner image, so runners in other languages can be checked: `make contract IMAGE=<image>` starts the image with host networking and a test configuration mounted at §2's path, and points it at the fake gate. Host networking needs a Linux Docker host (CI runs it on every push); Docker Desktop's host network is its VM's, which the test cannot reach.

| Test | Checks |
|---|---|
| Mandatory routes | The four routes answer as in §3. |
| Descriptor | Fields of §6 present and valid; `contract` is one the gate runs (`1.0`). |
| Sync execution | An execute request gets `200` with an `output` object. |
| Execution token | Every model call carries the execution's token in the protocol's key header, and only to the fake gate. |
| Cancellation | After the gate closes the connection, the in-flight model call is cancelled within one second and no new call follows. |
| Isolation | Concurrent executions each use only their own token and input. |
| Model failure | A failing model yields `ModelUnavailable`. |
| Tool definitions | The runner reads `GET /internal/tools` with the execution's token and offers the model exactly those tools. |
| Tool call | A tool the model calls goes to `POST /internal/tools/{name}/invoke` with the model's arguments and the execution's token, and the result reaches the model. |
| Tool error | An `error` answer reaches the model as the tool result, and the execution goes on. |
| Tool budget | A `BudgetExceeded` or `CallCycle` problem from the tool route ends the execution with that code. |
| Unknown tool | A tool name the model invents is answered by the runner, without a call to the gate. |
| Model settings | `temperature` and `maxOutputTokens` from `model.settings` reach every model request (from `0.3`). |
| History | With `history`: the earlier turns reach the model before the new input, in order (from `0.3`). |
| State | With `history` and a `stateSchema`: the state reaches the model, and the response carries a valid new `state` (from `0.3`). |
| Streaming | With `streaming`: `/v1/execute/stream` answers zero or more `delta` events and then one `result` (from `0.3`). |
| Tool route over MCP | A runner that takes its tools over MCP lists and calls them at `/internal/mcp` with the execution's token (from `0.3`, for such runners). |

A runner is checked against the tests of its own contract version and the capabilities it declares. The gate's side of compatibility (a `0.3` gate runs a `0.2` runner) is a gate test. Later versions add: deadline and limits (`DeadlineExceeded`, `BudgetExceeded`), shutdown, and loopback-only binding (needs the image).
| Approval wait | A tool result that arrives after several seconds, well within the deadline, still reaches the model, and an `ApprovalRejected` error reaches it as a tool result (from `0.4`). |
| Checkpoints | With `checkpoints`: the runner saves a checkpoint with the execution's token, and `/v1/executions/resume` with that checkpoint answers a valid output (from `0.4`). |
