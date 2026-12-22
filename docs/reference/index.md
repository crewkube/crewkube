# Reference

This page describes the API that v0.1 implements: the resources in `crewkube.com/v1alpha1`, the HTTP API of every agent, and the `kubectl crewkube` plugin. [Concepts](../concepts/index.md) describe the complete design, including what later versions add.

| Reference | Status |
|---|---|
| `Agent` API | v0.1 |
| `ModelProvider` API | v0.1 |
| `Skill` API (inline skills) | v0.1; OCI sources in v0.2 |
| Agent HTTP API | v0.1 |
| Runtime contract (synchronous execution) | v0.1; conformance suite for custom runners in v0.2 |
| `Application` API | In design (v0.2) |
| `Flow` and `FlowRun` APIs | In design (v0.3) |
| `AgentPolicy` API | In design (v0.3) |
| `AgentMemory` API | In design (v0.4) |
| `AgentKnowledge` API | In design (v0.4) |

`kubectl explain agent.spec` shows the same fields from the installed CRDs.

## Pages

| Page | Contents |
|---|---|
| [Agent](agent.md) | Agent fields, interfaces, decisions, callers |
| [ModelProvider](modelprovider.md) | Model connection, credentials, the model gateway |
| [Skill](skill.md) | Inline skills and their limits |
| [Condition reasons](conditions.md) | Why an Agent, ModelProvider, or Skill is not ready |
| [HTTP API](http-api.md) | Routes and error codes of every agent |
| [Telemetry](telemetry.md) | Metrics, traces, the audit log |
| [kubectl crewkube](kubectl-plugin.md) | The plugin |
| [API versioning](versioning.md) | What v1alpha1 promises |
| [Coding assistants](assistants.md) | Teach Claude Code, Codex, and other coding assistants to use CrewKube |
