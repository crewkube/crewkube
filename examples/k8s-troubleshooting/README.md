# Kubernetes troubleshooting

> Placeholder: the code follows once v0.2 is implemented.

**Use case.** Ask why a workload is failing and get a typed diagnosis: the likely cause, the evidence, and a suggested fix. The agent can look, never change.

**Shows.**

- Read-only tools: an MCP server for the Kubernetes API and a metrics query service
- An agent ServiceAccount with `get`, `list`, and `watch` only
- A typed output: `cause`, `evidence`, `suggestedFix`
- A budget on tool calls, so one question cannot scan the whole cluster
- The call from `kubectl crewkube call` and from a chat front end

**Planned files.** `agent.yaml`, `rbac.yaml`, `broken-app.yaml` (something to diagnose), `README.md`.

**Needs.** v0.2.
