# Harness and runtime contract

## Harness

The **harness** runs the agent loop: planning, tool calls, skill discovery, and the model call. It is packaged as a **runner image** together with an **adapter** that translates Crewkube's configuration into the harness and implements the runtime contract.

Because every runner image speaks the same contract, you can switch harnesses without changing the YAML your callers depend on. Custom runner images are supported.

## Runtime contract

The runtime contract is the boundary that makes harnesses interchangeable. Its full specification is planned as proposal 0002.

| Area | Contract |
|---|---|
| Configuration | The operator mounts the agent's effective configuration as one file, and Secrets at referenced paths. |
| Inbound | One route, `POST /v1/interfaces/{name}`, with a JSON envelope carrying input, deadline, delegation depth, and idempotency key. One error envelope with stable codes. |
| Invocation modes | Synchronous request/response first. Asynchronous and streaming modes are reserved so they can be added without breaking changes. |
| Health | Liveness and readiness endpoints. Readiness fails on invalid configuration or missing capabilities. |
| Capabilities | Each adapter publishes what it supports: model providers, tool target types, skill formats, invocation modes, and enforced policy fields. |
| Telemetry | OpenTelemetry export using the GenAI semantic conventions. |

## Skills

Skill behavior belongs to the harness. Crewkube delivers skill files, and the adapter places them where the harness expects them. Skills can be bundled in the runner image or mounted read-only from a ConfigMap.
