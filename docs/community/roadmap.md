# Roadmap

| Milestone | Goal |
|---|---|
| **Design** *(now)* | Finalize the architecture and the runtime contract. |
| **v0.1** | Foundation: operator, `Agent` and `Skill`, model providers with a built-in model gateway, built-in runner (Pydantic AI), CrewKube gate, versioned typed interfaces with OpenAPI, decision interfaces, a `kubectl` plugin to call agents, local tools, graceful shutdown, OpenTelemetry, Helm chart. Target: first agent in five minutes on a prepared cluster. |
| **v0.2** | Distributed agents: the nano runner, support for existing model gateways, peer calls, MCP tools, skills as OCI artifacts, asynchronous runs with cancellation, user context, budgets across the whole call tree, backpressure and rate limiting, guardrails, decision confidence and metrics, revisions, `Application` status, an interface catalog for developer portals, runtime contract tests, Argo Workflows and Temporal examples, Grafana dashboards. |
| **v0.3** | Interoperability and conversation: a runner outside CrewKube passing the contract tests (custom runners supported), sessions (including group sessions and session state) and streaming, live run events, tool search for agents with many tools, agent evaluation as a deployment gate, `Flow` with the built-in engine and Argo Workflows, event integrations, verified user tokens, guard agents, agent policies, scale to zero, a read-only dashboard. |
| **v0.4** | Governance: durable run store and checkpoints, long-term memory (`AgentMemory`), shared knowledge (`AgentKnowledge`), artifacts by reference, egress gateway, shared profiles, tool approval, egress rules in agent policies, A2A and MCP adapters, A2A agents as tools, cost budgets, sandbox runtimes. |
| **v1beta1** | Stable API with conversion and a compatibility guarantee. |

## Later candidates

- A `Trigger` resource for event subscriptions, if the event recipes show repetition
- A shared skill catalog across namespaces
- Reusable agent packages distributed through Helm, OCI, or Git
