# Roadmap

| Milestone | Goal |
|---|---|
| **Design** *(now)* | Finalize the architecture and the runtime contract. |
| **v0.1** | Foundation: operator, `Agent` and `Skill`, built-in runner (Pydantic AI), Crewkube proxy, versioned typed interfaces with OpenAPI, local tools, graceful shutdown, OpenTelemetry, Helm chart. First agent in five minutes. |
| **v0.2** | Distributed agents: peer calls, MCP tools, asynchronous runs with cancellation, user context, budgets across the whole call tree, backpressure and rate limiting, revisions, `Application` status, runtime contract tests, Argo Workflows and Temporal examples. |
| **v0.3** | Interoperability and quality: a second runner (custom runners supported), agent evaluation as a deployment gate, `Flow` with the built-in engine and Argo Workflows, event integrations, artifacts by reference, verified user tokens, scale to zero. |
| **v0.4** | Governance: durable run store and checkpoints, shared profiles and policies, A2A and MCP adapters, cost budgets, sandbox runtimes. |
| **v1beta1** | Stable API with conversion and a compatibility guarantee. |

## Later candidates

- Streaming invocation
- A `Trigger` resource for event subscriptions, if the event recipes show repetition
- One Kubernetes Job per run, for batch and isolated work
- Skills as OCI artifacts, and a shared skill catalog across namespaces
