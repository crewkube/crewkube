# Roadmap

| Milestone | Goal |
|---|---|
| **Design** *(now)* | Finalize the architecture and the runtime contract. |
| **v0.1** | Operator, `Agent` CRD, built-in runner (Pydantic AI): a single agent is callable, returns schema-validated output, and uses local tools. |
| **v0.2** | Multi-agent: peer calls, MCP tools, caller authorization, `Flow` with the built-in engine, `Application` status, Helm chart. |
| **v0.3** | Second runner passing the runtime contract tests, opening custom runners; Argo Workflows as a flow engine. |
| **v1beta1** | Stable API with conversion and a compatibility guarantee. |

## Later candidates

- Asynchronous and streaming invocation (`AgentRun`)
- Shared model and runner profiles
- An egress proxy for out-of-process policy enforcement
- Skills as OCI artifacts, and a shared skill catalog across namespaces
