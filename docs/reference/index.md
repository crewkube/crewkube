# Reference

Every field of the resources in `crewkube.com/v1beta1` (each kind's page ends with all its fields, generated from the CRD), the HTTP API of every agent, and the `kubectl crewkube` plugin. The pages are grouped like the [concepts](../concepts/index.md#core-and-optional): what every agent uses, what is built in, and what needs an integration. `kubectl explain agent.spec` shows the same fields from the installed CRDs.

## Core

| Page | Contents | Concept |
|---|---|---|
| [Agent](agent.md) | Agent fields, interfaces, decisions, guardrails, callers, tools | [Agent](../concepts/agent.md) |
| [ModelProvider](modelprovider.md) | Model connection, credentials, the model gateway, existing gateways | [Models](../concepts/models.md) |

## Built in

| Page | Contents | Concept |
|---|---|---|
| [Skill](skill.md) | Inline and OCI skills and their limits | [Skills](../concepts/skills.md) |
| [ToolProvider](toolprovider.md) | Connections to MCP servers and A2A agents | [Tools](../concepts/tools.md) |
| [InterfaceContract](interfacecontract.md) | Schemas shared by the interfaces implementing one operation | [Interfaces](../concepts/interfaces.md) |
| [AgentPolicy](agentpolicy.md) | Allowed models, limit ceilings, required guardrails, approvals, and more for a namespace's agents | [Policies and profiles](../concepts/policies.md) |
| [AgentProfile](agentprofile.md) | Shared defaults for model, runner, limits, and workload | [Policies and profiles](../concepts/policies.md#profiles) |
| [AgentRun](agentrun.md) | Stored asynchronous runs | [Runs and events](../concepts/runs.md) |
| [AgentTrigger](agenttrigger.md) | Calling an interface on a schedule | [Runs and events](../concepts/runs.md#schedules) |
| [Flow and FlowRun](flow.md) | Steps, routes, loops, approvals, the HTTP endpoint, and the built-in engine | [Flows](../concepts/flows.md) |
| [AgentEvaluation](agentevaluation.md) | Checking an interface against a dataset of cases, with mocked tools and thresholds | [Evaluation](../concepts/evaluation.md) |
| [Application](application.md) | Grouping agents with aggregate status | [Agent](../concepts/agent.md#grouping-agents-in-an-application) |

## Integrations

| Page | Contents | Concept |
|---|---|---|
| [StateStore](statestore.md) | The Redis, PostgreSQL, or S3 storage of a namespace, and its checks | [State and memory](../concepts/memory.md#state-stores) |
| [AgentMemory](agentmemory.md) | Long-term memory per user or caller, served to agents as tools | [State and memory](../concepts/memory.md#long-term-memory) |
| [AgentKnowledge](agentknowledge.md) | Shared knowledge its editors write and agents only search | [State and memory](../concepts/memory.md#knowledge) |

## APIs and tools

| Page | Contents |
|---|---|
| [HTTP API](http-api.md) | Routes, headers, asynchronous runs, sessions, MCP and A2A of every agent; also as [OpenAPI](openapi.yaml) |
| [Custom runners](custom-runners.md) | The runtime contract, and writing a runner image for another agent library |
| [Errors and conditions](errors.md) | Every error code of a call, every condition reason of a resource |
| [Telemetry](telemetry.md) | Metrics, dashboards, traces, the audit log |
| [kubectl crewkube](kubectl-plugin.md) | The plugin |
| [API versioning](versioning.md) | What the release, API, and contract versions promise |
| [Coding assistants](assistants.md) | Teach Claude Code, Codex, and other coding assistants to use CrewKube |
