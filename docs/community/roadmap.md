# Roadmap

| Milestone | Goal |
|---|---|
| **Design** *(now)* | Finalize the architecture and the runtime contract. |
| **v0.1** | Foundation: operator, `Agent` and `Skill`, built-in runner (Pydantic AI), Crewkube proxy, versioned typed interfaces with OpenAPI, local tools, OpenTelemetry, Helm chart. |
| **v0.2** | Distributed agents: peer calls, MCP tools, asynchronous runs with cancellation, user context, budgets across the whole call tree, revisions, `Application` status. |
| **v0.3** | Interoperability: runtime contract tests and a second runner (custom runners supported), `Flow` with the built-in engine and Argo Workflows, event integrations, artifacts by reference, verified user tokens, scale to zero. |
| **v0.4** | Governance: agent evaluation as a deployment gate, durable run store and checkpoints, shared profiles and policies, A2A, cost budgets. |
| **v1beta1** | Stable API with conversion and a compatibility guarantee. |

## Later candidates

- Streaming invocation
- A `Trigger` resource for event subscriptions, if the event recipes show repetition
- One Kubernetes Job per run, for batch and isolated work
- Skills as OCI artifacts, and a shared skill catalog across namespaces
