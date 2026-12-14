# Runner

## What a runner does

The **runner** is the container that runs an agent: it receives requests, runs the agent loop, calls the model and tools, and returns the result. It always runs next to the CrewKube gate, and the runtime contract is the boundary between them.

<figure markdown="span" id="figure-7-1">
  ![Every agent Pod runs the gate, the same for every runner, and a runner made of an adapter and a harness; the runtime contract is the boundary between them](../assets/diagrams/runner-overview.svg)
  <figcaption>Figure 7.1 · The runtime contract separates the CrewKube gate from any runner</figcaption>
</figure>

CrewKube sits one level above agent frameworks. Which framework runs an agent is an implementation detail, like choosing Spring Boot or Quarkus for a microservice.

<figure markdown="span" id="figure-7-2">
  ![CrewKube sits one level above agent frameworks](../assets/diagrams/framework-layers.svg)
  <figcaption>Figure 7.2 · CrewKube sits one level above agent frameworks</figcaption>
</figure>

### Built-in runner

By default, every agent uses the built-in CrewKube runner, built on [Pydantic AI](https://ai.pydantic.dev/). You don't configure it: leave out the `runner` section and name a model.

- **LLM-agnostic.** Anthropic, OpenAI, Gemini, Bedrock, and OpenAI-compatible endpoints such as local models or gateways. Switching models changes the `model` field, not your callers; re-run your evaluation, because quality changes with the model.
- **Typed.** Output is validated against the interface's output schema before it is returned. The schema guarantees structure, not correctness.
- **Stateless.** Each request runs independently, so replicas scale freely behind one Service.
- **No code needed.** The built-in runner is generic: it builds the agent from your YAML, with one tool per declared tool and the output type from your schema.
- **Local tools** are Python functions in an image built on the CrewKube runner image.

It is a Python service (Pydantic AI, FastAPI, Uvicorn, HTTPX, OpenTelemetry) with one asynchronous worker per container. It supports a documented subset of JSON Schema for output types; the gate validates full JSON Schema 2020-12.

<figure markdown="span" id="figure-7-3">
  ![Generic and custom runners: the built-in runner needs only YAML; a custom runner adds an adapter and its own code](../assets/diagrams/generic-custom-runner.svg)
  <figcaption>Figure 7.3 · Generic and custom runners</figcaption>
</figure>

### Custom runners

!!! info "Advanced"
    Custom runners will be documented as supported once a second runner passes the runtime contract tests (planned for v0.3).

<figure markdown="span" id="figure-7-4">
  ![Runner ecosystem: every runner implements the runtime contract under the gate](../assets/diagrams/runner-ecosystem.svg)
  <figcaption>Figure 7.4 · Runner ecosystem</figcaption>
</figure>

CrewKube is harness-agnostic by design: **another harness needs only an adapter.** A runner image is a harness (the agent loop) plus a thin adapter that implements the runtime contract. The built-in runner is built the same way: Pydantic AI plus the CrewKube adapter. With a custom runner you can deploy an agent built with another library, or a coding agent with skills and file tools, and callers see the same API.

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

### Small and local models

The built-in runner works with any OpenAI-compatible server, so a model running inside your cluster works like a hosted one:

```yaml
apiVersion: crewkube.com/v1alpha1
kind: ModelProvider
metadata:
  name: local
spec:
  type: openai-compatible
  url: http://ollama.models.svc:11434/v1
---
# in the Agent
model:
  provider: local
  name: qwen3:4b
```

- **In-cluster model.** The gate calls the server directly and counts the request; without a key, no model gateway is needed. Data locality also depends on what that endpoint forwards and on the configured tools and telemetry destinations.
- **Candidates** for bounded tasks: [decisions](interfaces.md#decisions), short extractions, classification.
- **Not for everything.** Long tool loops and multi-step reasoning need larger models. Measure with evaluation before you choose.

Run the model with Ollama, vLLM, or your model gateway. CrewKube connects to it; it does not deploy models.

### Model providers

An agent never holds a model endpoint or key. It names a **ModelProvider** in its namespace, which connects to one model service:

```yaml
apiVersion: crewkube.com/v1alpha1
kind: ModelProvider
metadata:
  name: anthropic
  namespace: support
spec:
  type: anthropic              # anthropic, openai, gemini, azure-openai, or openai-compatible
  credentialRef:               # a Secret in the same namespace
    name: anthropic-key
    key: api-key
  access:                      # optional; default: every Agent in the namespace
    - agentSelector:
        matchLabels:
          app: support
---
# in the Agent
spec:
  model:
    provider: anthropic        # the ModelProvider's name
    name: claude-sonnet-5-5
```

`type` sets the provider's URL and how its key is sent; `url` points elsewhere, such as a model in your cluster or an existing gateway. `access` limits which agents may use the provider. The Secret must allow it with the annotation `crewkube.com/usable-by: modelprovider/anthropic`.

<figure markdown="span" id="figure-7-5">
  ![Model gateway: each agent's gate calls the namespace's model gateway, which checks the agent, adds the provider key, and is the only workload that leaves the cluster](../assets/diagrams/model-gateway.svg)
  <figcaption>Figure 7.5 · The gate permits the call; the model gateway adds the key</figcaption>
</figure>

For a provider with a key or outside the cluster, CrewKube generates a small **model gateway** in the namespace. It checks that the caller is an agent the provider admits, adds the key, and forwards the request unchanged, streaming the response back.

- **Keys stay out of agent Pods.** One Secret per provider, in one place, rotated without touching any agent.
- **No internet for agents.** Only the gateway reaches the providers; agent Pods never reach the internet.
- **Nothing to install.** The gateway comes and goes with your model providers.

| The CrewKube gate decides | The model gateway does |
|---|---|
| Whether this run may call the model: its budget, deadline, and allowed models | Checks the agent, adds the key, forwards the call |
| Counting and tracing for the run | Request metrics per agent and provider |

### Advanced model gateways

The built-in gateway only forwards. For shared quotas across teams, model aliases, fallback between providers, translation between APIs, exact cost, or providers that sign requests such as Bedrock, run an existing model gateway and point a model provider at it:

```yaml
apiVersion: crewkube.com/v1alpha1
kind: ModelProvider
metadata:
  name: gateway
spec:
  type: openai-compatible
  url: http://llm.ai-gateway.svc/v1
  credentialRef:                 # the gateway's own key, if it needs one
    name: gateway-key
    key: api-key
```

CrewKube works with any gateway that offers the OpenAI-compatible API, answers `429` with `Retry-After`, honours deadlines, reports the model that answered, and passes token probabilities through for [decisions](interfaces.md#decisions). The gate records which model actually answered, so a switch behind an alias shows up in metrics, and it asks the gateway not to cache answers for runs on behalf of a user.

## Runtime contract

The runtime contract is the boundary between CrewKube and a runner. It keeps the `Agent` API independent of any one agent library. Its full specification is still in design.

### The CrewKube gate

Every agent Pod runs two containers: the runner and the **CrewKube gate**, a sidecar that is the same for every runner. It serves the agent's external API and mediates the runner's configured remote calls. It enforces identity, schemas, guardrails, budgets, and policies, holds all credentials, and keeps runs, sessions, and memory scoped to their owners. The gate owns the agent's Service port; the runner listens on loopback only. **The gate is the infrastructure runtime, the runner is the intelligence runtime, and the runtime contract is the boundary between them.**

<figure markdown="span" id="figure-7-6">
  ![Agent Pod: the gate is the infrastructure runtime, the runner the intelligence runtime](../assets/diagrams/agent-pod.svg)
  <figcaption>Figure 7.6 · Agent Pod: two runtimes, one contract</figcaption>
</figure>

This splits the work:

| CrewKube gate | Runner |
|---|---|
| Authenticates callers and checks `allowedCallers` and the user context | Runs the agent loop |
| Validates input and output against the interface schemas | Returns output in the schema it is given |
| Assigns run IDs, stores asynchronous runs, handles cancellation and idempotency keys | Serves the runner protocol on loopback; stops when the connection closes |
| Holds model and tool credentials, validates tool arguments, and forwards model, tool, and peer calls | Builds the prompt, chooses tools, interprets their results; calls models and tools through the gate |
| Enforces deadlines and budgets; exports metrics and traces | Exports agent-loop traces |

A compatible runner relies on the gate for asynchronous runs, sessions, events, remote budgets, and caller authorization. The trust assumptions for runner code and network access are described in [Security](security.md#runner-trust). **The runner decides which tool to call; the gate decides whether the call is permitted.**

<figure markdown="span" id="figure-7-7">
  ![One run: the gate creates the run, the runner reasons, every model and tool call is authorized by the gate, and the gate validates the output](../assets/diagrams/execution-lifecycle.svg)
  <figcaption>Figure 7.7 · One run: the runner decides, the gate permits</figcaption>
</figure>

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

<figure markdown="span" id="figure-7-8">
  ![Model calls go through the gate: the runner sends the execution token, the gate checks it and forwards the call to the model gateway with its own token](../assets/diagrams/model-invocation.svg)
  <figcaption>Figure 7.8 · Model calls go through the gate</figcaption>
</figure>

Tool calls take the same path; see [Figure 4.2](tools.md#figure-4-2).

## Skills

Every runner receives the agent's [skills](skills.md) as read-only files and places them where its agent loop expects them. The built-in runner loads instructions and reference files; runners with code execution may also run skill scripts.
