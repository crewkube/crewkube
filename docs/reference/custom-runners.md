# Custom runners

Concept: [Runner](../concepts/runner.md)

A custom runner runs an agent with another agent library: you build an image that implements the runtime contract, and the Agent names it in `spec.runner.image`. Callers, tools, budgets, and security stay the same, because the [CrewKube gate](../concepts/gate.md) in front of the runner handles all of them. Use a custom runner when the built-in runner's single model loop is not enough: planning, sub-agents, local tools, code execution, or a library your team already uses.

```yaml
spec:
  runner:
    image: registry.example.com/team/pydantic-ai-runner:1.0.0
```

The repository has a complete example in Python on Pydantic AI, [`runners/pydantic-ai/`](https://github.com/crewkube/crewkube/tree/main/runners/pydantic-ai) (about 250 lines). It passes the contract tests and runs in the end-to-end tests. It is an example to copy, not a supported CrewKube component; each release also publishes it as `ghcr.io/crewkube/runner-pydantic-ai:<version>`, signed, to try as it is. A second example, [`runners/codex/`](https://github.com/crewkube/crewkube/tree/main/runners/codex), runs a coding agent: see [Coding agents](#coding-agents).

## What the image must do

The runner listens on `127.0.0.1:8081` only; the gate reaches it over loopback.

| Route | Answer |
|---|---|
| `GET /health/live` | `200` while the process works. |
| `GET /health/ready` | `200` once it can take executions. |
| `GET /v1/capabilities` | The capability descriptor (below). |
| `POST /v1/execute` | Runs one execution and answers `{"output": …}`, or a problem. |
| `POST /v1/execute/stream` | Optional, with `streaming`: the same execution as `text/event-stream`, see below. |

**Configuration.** The operator mounts the agent's effective configuration at `/etc/crewkube/agent/config.json`: the instructions, the model (`baseURL`, `name`, `protocol`, optional `settings` with `temperature` and `maxOutputTokens`), the interfaces with their input and output schemas, and `gateURL`, the gate's internal base URL. Unknown fields are ignored. A runner accepts a configuration of its own contract minor version or the next one, and refuses to start on any other.

**Execution.** The request carries `runId`, `executionToken`, `interface` (name and version), the validated `input`, a `deadline`, the remaining `limits` (`modelCalls`, `toolCalls`, `tokens`), and for a session `history` (earlier `{input, output}` turns) and `state`. Answer `{"output": …}`, plus `"state": …` for an interface with session state. The gate validates the output against the interface's schema, so a runner may pass the model's answer on as it is. Stop at once when the gate closes the connection: that is how the gate cancels.

**Checkpoints.** A runner that declares `checkpoints` may save its progress during an asynchronous execution: `PUT /internal/checkpoints/{runId}` on the gate with the execution's token and any JSON value of at most 1 MiB, its own format; a newer one replaces the older. The gate answers `204`, or `409 CheckpointsUnavailable` when the run cannot keep checkpoints (a synchronous call, or runs not kept in PostgreSQL); go on without them. When the caller resumes an `Interrupted` run, the gate calls `POST /v1/executions/resume` with the execute request and `checkpoint`, the last saved value, and expects the execute answer. No runner CrewKube ships declares it; `test/checkpointrunner` in the repository is a small example used by the tests.

**Artifacts.** A runner writes a file for its output with `PUT /internal/artifacts/{name}` on the gate: the execution's token, the content as the body, its `Content-Type`, and a name of 1 to 128 characters of `a-z`, `0-9`, `.`, `_`, `-`. The gate stores it and answers `201` with the reference `{uri, mediaType, size, digest}`, which the runner puts into an output field marked `"format": "crewkube-artifact"`. `GET /internal/artifacts?uri=<uri>` reads a file whose reference the execution got in its input or a tool result, or wrote itself; anything else is `404`. Problems: `409 ArtifactsUnavailable` (no artifact store serves the namespace; `503` when it fails), `409 ArtifactExists`, `413 PayloadTooLarge` (over `limits.maxArtifactBytes`). A runner that never uses artifacts needs no change.

**Streaming.** A runner that declares `streaming` also serves `POST /v1/execute/stream` with the same request. It answers `200` with `text/event-stream`: `delta` events `{"text": …}` as the model writes, for display only, then exactly one `result` event with the execute answer or one `error` event with a problem. A failure before the first event may be a plain problem. The gate calls it only when a caller asks for a stream; without the capability, the caller's stream carries the final output alone.

**Errors.** Answer with a problem (`application/problem+json`, `{"title", "status", "code", "detail"}`): `ModelUnavailable` (503) when the model fails, `BudgetExceeded` (422) at a limit, `DeadlineExceeded` (504), `InvalidOutput` (502). When the tool route answers with a problem, end the execution and pass that problem on unchanged.

**Isolation.** Keep nothing between executions, and keep concurrent executions apart: no per-request state in globals. A runner that cannot do that declares `maxConcurrency: 1`.

**Image.** Agent Pods run as non-root with a read-only root filesystem: give the image a numeric `USER`. The only writable directory is `/workspace` (an `emptyDir` of at most 1 GiB, contract `0.5`), for files an execution works on; it lives as long as the Pod, so delete what an execution leaves behind.

## Models and tools

Every outbound call goes to the gate with the execution token, never to the internet. The runner never holds a credential.

- **Models.** Point the library's provider SDK at the configuration's `model.baseURL` and use the execution token as its API key. The gate swaps it for the real key. `protocol` says which API to speak: `openai-chat` (Chat Completions) or `anthropic-messages`. A runner that speaks only OpenAI's Responses API declares the protocol `openai-responses` and sends `POST {baseURL}/responses` to an `openai-chat` provider (contract `0.5`); the gate forwards it like a chat call. Providers that serve no Responses API, such as Gemini and many OpenAI-compatible servers, answer it with an error. Turn off the SDK's own retries, so the budget and the deadline count every call.
- **Tools, over HTTP.** `GET {gateURL}/internal/tools` lists the agent's tools with their JSON Schemas; `POST {gateURL}/internal/tools/{name}/invoke` with `{"arguments": …}` calls one. Register each as a function tool of the library. An answer `{"error": …}` is a result the model should see; a problem ends the execution.
- **Tools, over MCP.** A library that takes tools from MCP servers connects to `{gateURL}/internal/mcp` (Streamable HTTP) with `Authorization: Bearer <executionToken>`, one connection per execution. It gives the same tools with the same checks. A tool error comes back as an `isError` result; a problem that ends the execution comes back as a JSON-RPC error with code `-32000` and the problem in its data. The Pydantic AI example uses this form.

- **Long tool calls.** A tool call can stay open until the execution's `deadline`, for example while a person approves it. Never end a tool call with a shorter timeout of your own; with MCP, set the client's request timeout to the remaining deadline. A rejected approval comes back as an `ApprovalRejected` tool error, which the model gets like any other (from contract `0.4`).

Either way, every target (MCP server, HTTP service, peer agent) looks the same to the runner, and the gate checks the arguments, the budget, and the caller's permissions.

## Capabilities

```json
{
  "contract": "1.0",
  "harness": "pydantic-ai",
  "version": "1.0.0",
  "protocols": ["openai-chat"],
  "capabilities": ["history"],
  "maxConcurrency": 16
}
```

`capabilities` lists the optional features the runner supports: `history` (sessions: `history` and `state`), `streaming`, `tokenProbabilities` (decision confidence), `nativeTools`, `skills`, `codeExecution`, `checkpoints`. An Agent that needs one the runner lacks is not served: `history` for an interface with a session, `tokenProbabilities` for `minConfidence`. The gate then stays not ready and reports `UnsupportedCapability` in the Agent's `Degraded` condition, under `runner`. Without `streaming`, the gate still serves streams, with the whole result as the only event.

The contract is at version `1.0`. A gate runs runners of its own contract version and of the minor version before it, so a runner keeps working across one CrewKube release; a new major version is a breaking change. Everything a minor version adds is a capability.

## Test it

The contract tests check a runner against every rule above with a fake gate and a fake model:

```sh
make contract IMAGE=registry.example.com/team/pydantic-ai-runner:1.0.0   # the image, on a Linux Docker host
make contract COMMAND="python runner.py"                                  # a local process, while you write it
```

With `COMMAND`, the configuration's path is in the environment variable `CREWKUBE_AGENT_CONFIG`; read it there when it is set. The tests skip what a runner does not declare, such as streaming.

## Coding agents

A headless coding agent, such as OpenAI's Codex CLI or Claude Code, runs as a custom runner when a small wrapper serves the runner routes and starts the agent once per execution. The wrapper points the agent's model at the gate's model route and its MCP client at the tool route over MCP, so the agent's own loop, shell, and file edits stay inside the Pod while every model and tool call goes through the gate.

```yaml
spec:
  runner:
    image: registry.example.com/team/codex-runner:1.0.0
  workload:
    mode: Job                   # one Pod per run: every run starts with an empty /workspace
    runtimeClassName: gvisor    # a sandbox for the commands the agent runs
    resources:
      runner:
        limits:
          memory: 1Gi
```

- **Sandbox.** The agent runs commands the model chooses. Run it in `Job` mode, so no two runs share a Pod, and on a sandboxing RuntimeClass (gVisor, Kata) where the cluster has one. The agent's own sandbox can stay off: the Pod has no credentials, reaches nothing but its gate, and has a read-only root filesystem.
- **Provider-run tools.** Turn off the agent's web search: the gate refuses a model request that carries it (`ServerToolNotAllowed`) unless the Agent lists it in `model.serverTools`. Tools the agent runs itself (shell, file edits) are plain function tools to the gate.
- **The execution token.** Keep it out of the agent's environment, because the agent's commands could read it. The Codex example starts a loopback proxy per execution that adds the token to each call and watches the gate's answers, so a refused call ends the execution with the gate's problem.

**Codex.** [`runners/codex/`](https://github.com/crewkube/crewkube/tree/main/runners/codex) is a Go wrapper around `codex exec` (the CLI release binary, pinned by checksum). It writes a `config.toml` per execution: a model provider with `wire_api = "responses"` and no retries, the gate's tool route as the MCP server `crewkube`, approvals off, the Agent's instructions as `developer_instructions`, and web search off. It passes the interface's output schema with `--output-schema` and answers the last message as the output. It passes the contract tests (no sessions, streaming, or checkpoints) and runs in the end-to-end tests in `Job` mode. Build it from the repository root: `docker build -f runners/codex/Dockerfile .`. Each release also publishes it as `ghcr.io/crewkube/runner-codex:<version>`, signed, with the Codex CLI's LICENSE and NOTICE in `/usr/share/doc/codex`.

**Claude Code.** CrewKube ships no Claude Code image: the Claude Agent SDK, which bundles Claude Code, is governed by Anthropic's Commercial Terms of Service. A wrapper on the SDK (`claude-agent-sdk` for Python, `@anthropic-ai/claude-agent-sdk` for TypeScript) follows the same pattern, with an Agent whose ModelProvider has `type: anthropic` and a runner that declares the protocol `anthropic-messages`:

- `env` with `ANTHROPIC_BASE_URL` set to the configuration's `model.baseURL` and `ANTHROPIC_API_KEY` set to the execution token (or a loopback proxy, as in the Codex example);
- `mcp_servers={"crewkube": {"type": "http", "url": gateURL + "/internal/mcp", "headers": {"Authorization": "Bearer " + token}}}` and `allowed_tools=["mcp__crewkube__*"]`;
- `disallowed_tools=["WebSearch", "WebFetch"]`, a `system_prompt` from the Agent's instructions, `max_turns`, and `cwd` in a fresh directory under `/workspace`;
- `output_format={"type": "json_schema", "schema": outputSchema}`, answering the result message's `structured_output`.
