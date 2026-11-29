# Concepts

Crewkube adds AI agents to applications that already run on Kubernetes. Each agent is declared as a custom resource, deployed as its own workload, and called like any other service.

```mermaid
flowchart TB
    Git["GitOps or kubectl"] --> API["Agent and Application resources"]
    API --> Operator["Crewkube operator"]
    Operator -->|reconciles| A["Agent workload and Service"]
    Operator -->|reconciles| B["Peer agent workload and Service"]
    Caller["Client or workflow engine"] --> A
    A --> B
    A --> External["HTTP service or MCP tool server"]
    A --> Model["Model provider"]
```

The **operator** watches `Agent` and `Application` resources and creates the native Kubernetes objects for each agent. It stays out of the request path: callers talk to agents directly, and agents keep serving if the operator is down.

## Building blocks

| Concept | What it is |
|---|---|
| [Agent](agent.md) | One deployable agent: instructions, model, harness, interfaces, tools, policy, workload. |
| Application | Optional grouping of agents with aggregate status. |
| [Interface](interfaces-and-tools.md) | A named, versioned operation an agent offers to callers. |
| [Tool](interfaces-and-tools.md#tools) | An operation an agent may use, bound to one target: a peer agent, an HTTP service, an MCP tool, or a local handler. |
| [Harness](harness.md) | The runtime that executes the agent loop, packaged as a runner image. |
| [Runtime contract](harness.md#runtime-contract) | The versioned HTTP contract every harness implements, which makes harnesses interchangeable. |

## Agents decide, workflows order

Crewkube does not replace workflow engines. Tools describe what an agent *may* call. When steps *must* happen in a fixed order, with approvals or durable retries, use a workflow engine and have it call agent interfaces.

## Design principles

1. **Kubernetes-native.** CRDs, controllers, ServiceAccounts, NetworkPolicies, and GitOps. No parallel control plane.
2. **Standards over inventions.** MCP for tools, OpenTelemetry GenAI conventions for telemetry, plain HTTP for invocation.
3. **Small core.** Two resource kinds. A new kind is added only when it has its own owner, lifecycle, or permission boundary.
4. **Secure by default.** Per-agent identity, caller allowlists, harness-native tools denied unless allowed, restricted Pods.
5. **Out of the request path.** The operator configures; it never proxies traffic.
