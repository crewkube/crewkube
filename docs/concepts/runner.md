# Runner and runtime contract

## Runner

The **runner** is the container that runs an agent: it receives requests, runs the agent loop, calls the model and tools, and returns the result.

### Built-in runner

By default, every agent uses the built-in Crewkube runner, built on [Pydantic AI](https://ai.pydantic.dev/). You don't configure it: leave out the `runner` section and name a model.

- **LLM-agnostic.** Anthropic, OpenAI, Gemini, Bedrock, and OpenAI-compatible endpoints such as local models or gateways. Switching models changes the `model` field, not your callers.
- **Typed.** Output is validated against the interface's output schema before it is returned.
- **Stateless.** Each request runs independently, so replicas scale freely behind one Service.
- **Local tools** are Python functions in an image built on the Crewkube runner image.

### Custom runners

!!! info "Advanced"
    Custom runners will be documented as supported once a second runner passes the runtime contract tests (planned for v0.3).

A custom runner image lets you deploy an agent built with another library, or a coding agent with skills and file tools. It implements the same runtime contract, so callers see the same API.

```yaml
spec:
  runner:
    image: registry.example.com/team/my-runner:1.0.0
    contractVersion: v1alpha1
```

## Runtime contract

The runtime contract is the HTTP boundary between Crewkube and a runner. It keeps the `Agent` API independent of any one agent library. Its full specification is still in design.

| Area | Contract |
|---|---|
| Configuration | The operator mounts the agent's effective configuration as one file, and Secrets at referenced paths. |
| Inbound | One route, `POST /v1/interfaces/{name}`, with a JSON envelope carrying input, deadline, delegation depth, and idempotency key. One error envelope with stable codes. |
| Invocation modes | Synchronous request/response first. Asynchronous and streaming modes are reserved so they can be added without breaking changes. |
| Health | Liveness and readiness endpoints. Readiness fails on invalid configuration or missing capabilities. |
| Capabilities | Each runner publishes what it supports: model providers, tool target types, invocation modes, and enforced policy fields. |
| Telemetry | OpenTelemetry export using the GenAI semantic conventions. |

## Skills

Skills are a custom-runner feature for now. Crewkube delivers skill files, and the runner places them where its agent loop expects them. Skills in the built-in runner are on the roadmap.
