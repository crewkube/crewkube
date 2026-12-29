# Roadmap

| Milestone | Goal |
|---|---|
| **v0.1** | Foundation: operator, `Agent` and `Skill`, model providers with a built-in model gateway, built-in runner (nano, written in Go), CrewKube gate, versioned typed interfaces with OpenAPI, decision interfaces, a `kubectl` plugin to call agents, graceful shutdown, OpenTelemetry, Helm chart. Target: first agent in five minutes on a prepared cluster. |
| **v0.2** | Distributed agents: support for existing model gateways, peer calls, MCP tools through tool providers, skills as OCI artifacts, asynchronous runs with cancellation, user context, budgets across the whole call tree, backpressure and rate limiting, guardrails, decision confidence and metrics, revisions, `Application` status, an interface catalog for developer portals, runtime contract tests, Argo Workflows and Temporal examples, Grafana dashboards. |
| **v0.3** | Interoperability and conversation: a runner outside CrewKube passing the contract tests (custom runners supported, with the gate's tool route over MCP for harnesses that need it), sessions (including group sessions and session state) on Redis state stores, and streaming, live run events, tool search for agents with many tools, scheduled agents, shared interface contracts, agent evaluation as a deployment gate, `Flow` with the built-in engine and Argo Workflows, event integrations, verified user tokens, guard agents, agent policies, scale to zero with KEDA. |
| **v0.4** | State and governance: PostgreSQL state stores for sessions and durable runs, runner checkpoints, long-term memory (`AgentMemory`), shared knowledge (`AgentKnowledge`), erasing and exporting one user's data, agent profiles, tool approval, cost budgets, `Job` mode, sandbox runtime classes, evaluation as a rollout gate. |
| **v0.5** | Reaching outside the cluster: egress gateway, tool providers outside the cluster and egress rules in agent policies, A2A agents as tools, A2A and MCP adapters, artifacts by reference, a read-only dashboard, memory and knowledge on Redis 8. |
| **v0.6** *(now)* | The `crewkube.com/v1beta1` API with a compatibility guarantee, runtime contract `1.0`, high availability of the operator and flow engine, security verification, benchmarks with up to 1,000 agents, backup and recovery, a release evaluation on a local and a hosted model. |

## Later candidates

- Event sources for `AgentTrigger`, if the event recipes show repetition
- A shared skill catalog across namespaces
- Reusable agent packages distributed through Helm, OCI, or Git
