# Runner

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

By default, every agent uses the built-in CrewKube runner, built on [Pydantic AI](https://ai.pydantic.dev/). You don't configure it: leave out the `runner` section and name a model.

- **LLM-agnostic.** Anthropic, OpenAI, Gemini, and OpenAI-compatible servers such as local models or gateways, connected through [model providers](models.md). Switching models changes the `model` field, not your callers; re-run your evaluation, because quality changes with the model.
- **Typed.** Output is validated against the interface's output schema before it is returned. The schema guarantees structure, not correctness.
- **Stateless.** Each request runs independently, so replicas scale freely behind one Service.
- **No code needed.** The built-in runner is generic: it builds the agent from your YAML, with one tool per declared tool and the output type from your schema.
- **Local tools** are Python functions in an image built on the CrewKube runner image.

It is a Python service (Pydantic AI, FastAPI, Uvicorn, HTTPX, OpenTelemetry) with one asynchronous worker per container. It supports a documented subset of JSON Schema for output types; the gate validates full JSON Schema 2020-12.

<figure markdown="span" id="figure-8-3">
  ![Generic and custom runners: the built-in runner needs only YAML; a custom runner adds an adapter and its own code](../assets/diagrams/generic-custom-runner.svg)
  <figcaption>Figure 8.3 · Generic and custom runners</figcaption>
</figure>

### Custom runners

!!! info "Advanced"
    Custom runners will be documented as supported once a second runner passes the runtime contract tests (planned for v0.3).

<figure markdown="span" id="figure-8-4">
  ![Runner ecosystem: every runner implements the runtime contract under the gate](../assets/diagrams/runner-ecosystem.svg)
  <figcaption>Figure 8.4 · Runner ecosystem</figcaption>
</figure>

**Bring your own agent.** CrewKube is harness-agnostic by design: **another harness needs only an adapter.** A runner image is a harness (the agent loop) plus a thin adapter that implements the runtime contract. The built-in runner is built the same way: Pydantic AI plus the CrewKube adapter. With a custom runner you can deploy an agent built with another library, or a coding agent with skills and file tools, and callers see the same API.

```yaml
spec:
  runner:
    harness: claude-agent-sdk
    image: registry.example.com/crewkube/runner-claude-agent-sdk:0.1.0
    contractVersion: v1alpha1
```

### Nano runner

!!! info "Planned for v0.2"

The **nano runner** is a second built-in runner, written without any agent framework. Because the CrewKube gate already handles identity, schemas, budgets, tool calls, sessions, memory, and guardrails, the agent loop left to the runner is small, and nano does only that:

- It talks to any OpenAI-compatible model provider: OpenAI, vLLM, Ollama, or a model gateway.
- It returns output that matches the interface's schema, with one repair attempt.
- It calls tools through the gate until the model answers or a limit is reached.
- It runs [decision interfaces](interfaces.md#decisions) with confidence from token probabilities.
- It supports sessions and loads skills on demand.

It is a small binary that starts fast, which suits agents that scale to zero. Choose it with:

```yaml
runner:
  harness: nano
```

Nano deliberately has no planning, sub-agents, local Python tools, code execution, or checkpoints. Agents that need those use the Pydantic AI runner or a custom runner. Once nano matches the Pydantic AI runner on CrewKube's evaluation and contract tests, it becomes the default for new agents; the Pydantic AI runner stays available.

### Mix runners per agent

Each agent chooses its own runner, so one application can combine them:

| Agent | Runner | Task |
|---|---|---|
| `incident-check` | Built-in, with a small local model | Decide quickly whether an incident needs attention |
| `triage` | Built-in (`pydantic-ai`) | Classify with tools and skills |
| `extract` | Nano (`nano`) | Pull fields from a ticket, scaling to zero when idle |
| `fixer` | A coding-agent runner | Change code with file tools |

## Runtime contract

The runtime contract is the boundary between CrewKube and a runner. It keeps the `Agent` API independent of any one agent library. Its full specification is still in design.

### The CrewKube gate

Every agent Pod runs the runner next to the [CrewKube gate](gate.md), a sidecar that is the same for every runner. The gate serves the agent's API and checks and forwards every call the runner makes; the runner listens on loopback only. A runner relies on the gate for asynchronous runs, sessions, events, budgets, and caller authorization. The trust assumptions for runner code are described in [Security](security.md#runner-trust).

### Contract areas

| Area | Contract |
|---|---|
| Configuration | The operator mounts the agent's effective configuration as one file. Credentials go to the gate only. |
| Inbound | The gate calls `POST /v1/execute` on the runner (`127.0.0.1:8081`) with the run ID, a short-lived execution token, the interface, the validated input, the remaining limits, and, for sessions, the earlier turns. |
| Outbound | The runner calls models and tools through loopback-only endpoints of the gate, always with the run's execution token. Model calls use each provider's own API with the gate as base URL; the gate swaps the token for the real key. Every tool, whether MCP, HTTP, or a peer agent, uses one route, and the gate validates the arguments. |
| Isolation | No data carries over between requests, and concurrent requests cannot see each other's data; per-request state never lives in global variables. A runner may process one request at a time if it supports sequential isolation only. It still must clear request-specific state before accepting the next request. |
| Health | `GET /health/live` and `GET /health/ready`, reached through the gate. Readiness fails on invalid configuration or missing capabilities. |
| Capabilities | Every runner must support synchronous calls, health checks, cancellation, trace propagation, isolation, and graceful shutdown. Streaming, history for sessions, checkpoints, code execution, skill formats, and native tools are optional and declared. An agent that needs a capability its runner lacks is not deployed, never silently degraded. |
| Capability descriptor | `GET /v1/capabilities` lists the contract version, harness, and capabilities. |
| Telemetry | OpenTelemetry export through the gate, using the GenAI semantic conventions. Direct network reachability is governed by Pod-level policy, which both containers share. |

Contract tests check a runner image against the contract; the built-in runner passes them from v0.2. Candidates for the second runner are LangGraph, CrewAI, the OpenAI Agents SDK, and the Claude Agent SDK.

## Skills

Every runner receives the agent's [skills](skills.md) as read-only files and places them where its agent loop expects them. The built-in runner loads instructions and reference files; runners with code execution may also run skill scripts.
