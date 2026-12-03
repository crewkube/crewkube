# Runner and runtime contract

## Runner

The **runner** is the container that runs an agent: it receives requests, runs the agent loop, calls the model and tools, and returns the result.

Crewkube sits one level above agent frameworks. Which framework runs an agent is an implementation detail, like choosing Spring Boot or Quarkus for a microservice.

![Crewkube sits one level above agent frameworks](../assets/diagrams/framework-layers.svg)

### Built-in runner

By default, every agent uses the built-in Crewkube runner, built on [Pydantic AI](https://ai.pydantic.dev/). You don't configure it: leave out the `runner` section and name a model.

- **LLM-agnostic.** Anthropic, OpenAI, Gemini, Bedrock, and OpenAI-compatible endpoints such as local models or gateways. Switching models changes the `model` field, not your callers.
- **Typed.** Output is validated against the interface's output schema before it is returned. The schema guarantees structure, not correctness.
- **Stateless.** Each request runs independently, so replicas scale freely behind one Service.
- **Local tools** are Python functions in an image built on the Crewkube runner image.

### Custom runners

!!! info "Advanced"
    Custom runners will be documented as supported once a second runner passes the runtime contract tests (planned for v0.3).

Crewkube is harness-agnostic by design: **another harness needs only an adapter.** A runner image is a harness (the agent loop) plus a thin adapter that implements the runtime contract. The built-in runner is built the same way: Pydantic AI plus the Crewkube adapter. With a custom runner you can deploy an agent built with another library, or a coding agent with skills and file tools, and callers see the same API.

```yaml
spec:
  runner:
    harness: claude-agent-sdk
    image: registry.example.com/crewkube/runner-claude-agent-sdk:0.1.0
    contractVersion: v1alpha1
```

### Mix runners per agent

Each agent chooses its own runner, so one application can combine them:

| Agent | Runner | Task |
|---|---|---|
| `incident-gate` | A minimal decision runner | Decide quickly whether an incident needs attention |
| `triage` | Built-in (`pydantic-ai`) | Classify with tools and skills |
| `fixer` | A coding-agent runner | Change code with file tools |

A **decision runner** has no agent loop and no tools. It makes one call to a decision or classification model (for example Jev from TypeSafe AI) or a small LLM, and returns a label from a fixed set:

```yaml
spec:
  instructions: Decide whether an incident needs a human.
  runner:
    harness: decision
    image: registry.example.com/team/runner-decision:0.1.0
  interfaces:
    - name: decide
      version: v1          # output schema: {"decision": "escalate" | "auto-resolve" | "ignore", "confidence": number}
```

You get the same pattern with the built-in runner, a small model, and an enum output schema. A dedicated decision runner pays off when a specialized model gives better calibrated confidence. Hosted decision models send the input outside your cluster.

## Runtime contract

The runtime contract is the boundary between Crewkube and a runner. It keeps the `Agent` API independent of any one agent library. Its full specification is still in design.

### The Crewkube proxy

Every agent Pod runs two containers: the runner and the **Crewkube proxy**, a sidecar that is the same for every runner. The proxy owns the agent's Service port; the runner listens on localhost only. This splits the work:

| Crewkube proxy | Runner |
|---|---|
| Authenticates callers and checks `allowedCallers` and the user context | Runs the agent loop |
| Validates input and output against the interface schemas | Returns output in the schema it is given |
| Assigns run IDs, stores asynchronous runs, handles cancellation and idempotency keys | Serves one synchronous route on localhost; stops when the connection closes |
| Holds model and tool credentials and forwards model, tool, and peer calls | Calls models, tools, and peers through the proxy |
| Enforces deadlines and budgets; exports metrics and traces | Exports agent-loop traces |

Security therefore never depends on runner code, and a custom runner only has to implement the agent loop: asynchronous runs, events, budgets, and authorization come from the proxy.

### Contract areas

| Area | Contract |
|---|---|
| Configuration | The operator mounts the agent's effective configuration as one file. Credentials go to the proxy only. |
| Inbound | The proxy forwards validated, authorized requests to the runner on localhost, with the run ID, deadline, output schema, and, for sessions, the earlier turns. |
| Outbound | The runner calls models, tools, and peer agents through localhost endpoints of the proxy. |
| Isolation | No data carries over between requests, and concurrent requests cannot see each other's data. A runner that cannot guarantee this runs one request at a time. |
| Health | Liveness and readiness endpoints. Readiness fails on invalid configuration or missing capabilities. |
| Capabilities | Every runner must support synchronous calls, health checks, cancellation, trace propagation, isolation, and graceful shutdown. Streaming, history for sessions, checkpoints, code execution, skill formats, and native tools are optional and declared. An agent that needs a capability its runner lacks is not deployed, never silently degraded. |
| Telemetry | OpenTelemetry export using the GenAI semantic conventions. |

Contract tests check a runner image against the contract; the built-in runner passes them from v0.2. Candidates for the second runner are LangGraph, CrewAI, and the Claude Agent SDK.

## Skills

Every runner receives the agent's [skills](skills.md) as read-only files and places them where its agent loop expects them. The built-in runner loads instructions and reference files; runners with code execution may also run skill scripts.
