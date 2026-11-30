# Roadmap

| Milestone | Goal |
|---|---|
| **Design** *(now)* | Finalize the architecture and the runtime contract. |
| **v0.1** | Operator, `Agent` CRD, reference harness: a single agent is callable and loads skills and local tools. |
| **v0.2** | Multi-agent: peer calls, MCP tools, caller authorization, `Application` status, Helm chart. |
| **v0.3** | Second harness passing the runtime contract tests; workflow engine integration example. |
| **v1beta1** | Stable API with conversion and a compatibility guarantee. |

## Later candidates

- Asynchronous and streaming invocation (`AgentRun`)
- Shared model and harness profiles
- An egress proxy for out-of-process policy enforcement
- Portable skill artifacts
