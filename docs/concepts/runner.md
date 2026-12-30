# Runner

Core · the built-in runner needs only the chart. A custom runner needs your runner image.
{ .ck-tier }

## What a runner does

The **runner** is the container that runs an agent: it receives requests, runs the agent loop, calls the model and tools, and returns the result. It always runs next to the CrewKube gate, and the runtime contract is the boundary between them.

<figure markdown="span" id="figure-8-1">
  ![Every agent Pod runs the gate, the same for every runner, and a runner made of an adapter and a harness; the runtime contract is the boundary between them](../assets/diagrams/runner-overview.svg)
  <figcaption>Figure 8.1 · The runtime contract separates the CrewKube gate from any runner</figcaption>
</figure>

CrewKube sits one level above agent frameworks. Which framework runs an agent is an implementation detail, like choosing Spring Boot or Quarkus for a microservice.

<figure markdown="span" id="figure-8-2">
  ![CrewKube sits one level above agent frameworks](../assets/diagrams/framework-layers.svg)
  <figcaption>Figure 8.2 · CrewKube sits one level above agent frameworks</figcaption>
</figure>

### Built-in runner

By default, every agent uses the built-in CrewKube runner, **nano**, and it is the only built-in runner. You don't configure it: leave out the `runner` section and name a model. Nano is written in Go without an agent framework: the CrewKube gate already handles identity, schemas, budgets, tool calls, sessions, memory, and guardrails, so the agent loop left to the runner is small, and nano does only that.

- **LLM-agnostic.** It speaks the OpenAI-compatible API, which OpenAI, Azure OpenAI, Gemini, vLLM, Ollama, and model gateways offer, and Anthropic's own API, connected through [model providers](models.md). Switching models changes the `model` field, not your callers; re-run your evaluation, because quality changes with the model.
- **Typed.** Output must match the interface's output schema, with one repair attempt; a plain `{text}` output is asked for as text. The gate validates the output against full JSON Schema 2020-12 before it is returned. The schema guarantees structure, not correctness.
- **Tools through the gate.** It calls tools until the model answers or a limit is reached.
- **Decisions.** It runs [decision interfaces](interfaces.md#decisions), with confidence from token probabilities.
- **Skills and sessions.** It loads skills on demand; in a session it gets the conversation from the gate.
- **Stateless.** Each request runs independently, so replicas scale freely behind one Service.
- **No code needed.** It builds the agent from your YAML, with one tool per declared tool and the output type from your schema.

It is one small binary that starts fast, which suits agents that scale to zero. Nano deliberately has no planning, sub-agents, local tools, code execution, or checkpoints; agents that need those use a custom runner.

<figure markdown="span" id="figure-8-3">
  ![Generic and custom runners: the built-in runner needs only YAML; a custom runner adds an adapter and its own code](../assets/diagrams/generic-custom-runner.svg)
  <figcaption>Figure 8.3 · Generic and custom runners</figcaption>
</figure>

### Custom runners

!!! info "Advanced"
    [Custom runners](../reference/custom-runners.md) describes how to write one; the repository has working examples on Pydantic AI and, for coding agents, on the Codex CLI.

<figure markdown="span" id="figure-8-4">
  ![Runner ecosystem: every runner implements the runtime contract under the gate](../assets/diagrams/runner-ecosystem.svg)
  <figcaption>Figure 8.4 · Runner ecosystem</figcaption>
</figure>

**Bring your own agent.** CrewKube is harness-agnostic by design: **another harness needs only an adapter.** A runner image is a harness (the agent loop) plus a thin adapter that implements the runtime contract. The built-in runner implements the same contract. With a custom runner you can deploy an agent built with another library, or a coding agent with skills and file tools, and callers see the same API.

```yaml
spec:
  runner:
    image: registry.example.com/team/pydantic-ai-runner:1.0.0
```

**Tools for any harness.** The adapter gives the harness the agent's tools in one of two ways. Most libraries register them as their own function tools, each sending its calls to the gate's tool route. A harness that takes tools only from MCP servers, such as a coding agent run headless, points its MCP client at the gate instead; for each run it connects with that run's execution token. Both ways give the same tools with the same checks, and the harness never connects to a tool server itself.

### Mix runners per agent

Each agent chooses its own runner, so one application can combine them:

| Agent | Runner | Task |
|---|---|---|
| `incident-check` | Built-in, with a small local model | Decide quickly whether an incident needs attention |
| `triage` | Built-in | Classify with tools and skills |
| `extract` | Built-in, scaling to zero when idle | Pull fields from a ticket |
| `research` | A custom runner on an agent framework | Plan and search across sources |
| `fixer` | A coding-agent runner | Change code with file tools |

## Runtime contract

The runtime contract is the boundary between CrewKube and a runner. It keeps the `Agent` API independent of any one agent library. It is at version 1.0: synchronous execution, the tool route over HTTP and as an MCP server, session history and state, streaming, per-model settings, artifacts, and checkpoints for resuming interrupted runs. A gate runs runners of its own contract version and of the minor version before, so a custom runner keeps working across one CrewKube release; everything a minor version adds is an optional capability. The built-in runner passes the contract tests on every build.

### The CrewKube gate

Every agent Pod runs the runner next to the [CrewKube gate](gate.md), a sidecar that is the same for every runner. The gate serves the agent's API and checks and forwards every call the runner makes; the runner listens on loopback only. A runner relies on the gate for asynchronous runs, sessions, events, budgets, and caller authorization. The trust assumptions for runner code are described in [Security](security.md#runner-trust).

### Contract areas

| Area | Contract |
|---|---|
| Configuration | The operator mounts the agent's effective configuration as one file. Credentials go to the gate only. |
| Inbound | The gate calls `POST /v1/execute` on the runner (`127.0.0.1:8081`) with the run ID, a short-lived execution token, the interface, the validated input, the remaining limits, and, for sessions, the earlier turns. |
| Outbound | The runner calls models and tools through loopback-only endpoints of the gate, always with the run's execution token. Model calls use each provider's own API with the gate as base URL; the gate swaps the token for the real key. Every tool, whether MCP, HTTP, or a peer agent, uses one route, and the gate validates the arguments. A harness that takes tools only from MCP servers reaches the same route as an MCP server on the gate. |
| Isolation | No data carries over between requests, and concurrent requests cannot see each other's data; per-request state never lives in global variables. A runner may process one request at a time if it supports sequential isolation only. It still must clear request-specific state before accepting the next request. |
| Health | `GET /health/live` and `GET /health/ready`, reached through the gate. Readiness fails on invalid configuration or missing capabilities. |
| Capabilities | Every runner must support synchronous calls, health checks, cancellation, trace propagation, isolation, and graceful shutdown. Streaming, history for sessions, checkpoints, code execution, skill formats, and native tools are optional and declared. An agent that needs a capability its runner lacks is not deployed, never silently degraded. |
| Capability descriptor | `GET /v1/capabilities` lists the contract version, harness, its version, the model APIs it speaks, its optional capabilities, and how many calls it serves at once. |
| Telemetry | OpenTelemetry export through the gate, using the GenAI semantic conventions. Direct network reachability is governed by Pod-level policy, which both containers share. |

Contract tests check a runner image against the contract; the built-in runner and the Pydantic AI and Codex examples pass them on every build. `make contract IMAGE=<image>` runs the same suite against any runner image; see [Custom runners](../reference/custom-runners.md).

## Skills

Every runner receives the agent's [skills](skills.md) as read-only files and places them where its agent loop expects them. The built-in runner loads instructions and reference files; runners with code execution may also run skill scripts.

Reference: [Custom runners](../reference/custom-runners.md).

[Next: Security](security.md){ .md-button .md-button--primary }
