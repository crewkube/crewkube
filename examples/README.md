# Examples

Runnable use cases for CrewKube, from one agent to a multi-agent application. Each folder will hold the YAML, any small helper services, and a README with the steps. They are placeholders until the code is implemented; the version says which release each one needs.

| Example | Use case | Shows | Needs |
|---|---|---|---|
| [hello-agent](hello-agent/) | The smallest agent | One `Agent`, a `ModelProvider`, a sync call | v0.1 |
| [ticket-triage](ticket-triage/) | Route support tickets | Decision interface, small local model | v0.1 |
| [pr-review](pr-review/) | Review pull requests in CI | An agent called from a pipeline, typed findings | v0.1 |
| [document-extraction](document-extraction/) | Pull fields from invoices or contracts | Typed output schema, async runs | v0.2 |
| [customer-support](customer-support/) | Answer questions about orders | Existing services as tools, a peer agent, user context, approval for refunds | v0.2 (approval v0.4) |
| [soc-alert-triage](soc-alert-triage/) | Sort security alerts | Decision interface with confidence, events, escalation to an analyst | v0.2 |
| [k8s-troubleshooting](k8s-troubleshooting/) | Explain why a workload fails | Read-only tools and RBAC, typed diagnosis, tool budget | v0.2 |
| [supervisor](supervisor/) | One agent asks specialist agents | Peer agents as tools, shared budget, no call cycles | v0.2 |
| [chat-assistant](chat-assistant/) | Chat with an assistant | Sessions, streaming, long-term memory, guardrails | v0.3 (memory v0.4) |
| [log-monitoring](log-monitoring/) | Explain alerts from Loki and Grafana | Events from Alertmanager, Loki as a tool, decisions | v0.3 |
| [incident-flow](incident-flow/) | Investigate an incident end to end | `Flow`: parallel steps, routing, approval | v0.3 |
| [invoice-approval](invoice-approval/) | Check invoices, approve exceptions | `Flow` with routing and approval, reused agents | v0.3 |

Every example runs on a local kind cluster with a model key or a local model server.
