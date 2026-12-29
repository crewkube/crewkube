# Reference

This page describes the API that v0.6 implements: the resources in `crewkube.com/v1beta1`, the HTTP API of every agent, and the `kubectl crewkube` plugin. [Concepts](../concepts/index.md) describe the complete design, including what later versions add.

| Reference | Status |
|---|---|
| `Agent` API | v0.2 |
| `ModelProvider` API | v0.2 |
| `ToolProvider` API (MCP) | v0.2; A2A in v0.5 |
| `Skill` API (inline and OCI skills) | v0.2 |
| `StateStore` API | v0.3 (Redis); PostgreSQL with sessions and runs in v0.4 |
| `InterfaceContract` API | v0.3 |
| `AgentTrigger` API (schedules) | v0.3; event sources later |
| `Application` API | v0.2 |
| `AgentRun` API (asynchronous runs) | v0.2 |
| Agent HTTP API | v0.2 |
| Runtime contract `0.2` (synchronous execution, tool route) | v0.2 |
| Runtime contract `0.3` (history and state, streaming, tool route over MCP, model settings; runs `0.2` runners) | v0.3 |
| Custom runners | v0.3 |
| `Flow` and `FlowRun` APIs (built-in engine, Argo Workflows) | v0.3 |
| `AgentPolicy` API | v0.3 |
| `AgentEvaluation` API | v0.3; OCI datasets and promotion gating in v0.4 |
| `AgentMemory` API | v0.4 (PostgreSQL), v0.5 (Redis) |
| `AgentKnowledge` API | v0.4 (PostgreSQL), v0.5 (Redis) |

`kubectl explain agent.spec` shows the same fields from the installed CRDs.

## Pages

| Page | Contents |
|---|---|
| [Agent](agent.md) | Agent fields, interfaces, decisions, guardrails, callers, tools |
| [ModelProvider](modelprovider.md) | Model connection, credentials, the model gateway, existing gateways |
| [ToolProvider](toolprovider.md) | Connections to MCP servers |
| [StateStore](statestore.md) | The Redis connection for a namespace's sessions, and its checks |
| [InterfaceContract](interfacecontract.md) | Schemas shared by the interfaces implementing one operation |
| [AgentTrigger](agenttrigger.md) | Calling an interface on a schedule |
| [AgentPolicy](agentpolicy.md) | Allowed models, limit ceilings, session bounds, required guardrails, and tool approvals for a namespace's agents |
| [AgentProfile](agentprofile.md) | Shared defaults for model, runner, limits, and workload |
| [AgentMemory](agentmemory.md) | Long-term memory per user or caller, served to agents as tools |
| [AgentKnowledge](agentknowledge.md) | Shared knowledge its editors write and agents only search |
| [Flow and FlowRun](flow.md) | Steps, routes, loops, approvals, the HTTP endpoint, and the built-in engine |
| [AgentEvaluation](agentevaluation.md) | Checking an interface against a dataset of cases, with mocked tools and thresholds |
| [Custom runners](custom-runners.md) | Writing a runner image for another agent library |
| [Skill](skill.md) | Inline and OCI skills and their limits |
| [Application](application.md) | Grouping agents with aggregate status |
| [AgentRun](agentrun.md) | Stored asynchronous runs |
| [Condition reasons](conditions.md) | Why a resource is not ready |
| [HTTP API](http-api.md) | Routes, headers, asynchronous runs, and error codes of every agent |
| [Telemetry](telemetry.md) | Metrics, dashboards, traces, the audit log |
| [kubectl crewkube](kubectl-plugin.md) | The plugin |
| [API versioning](versioning.md) | What v1beta1 promises, upgrading from earlier releases |
| [Coding assistants](assistants.md) | Teach Claude Code, Codex, and other coding assistants to use CrewKube |
