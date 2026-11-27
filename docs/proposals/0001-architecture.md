# 0001: kubeAgent Architecture

| | |
|---|---|
| **Status** | Draft |
| **API version** | v1alpha1 |
| **Created** | 2026-11-26 |
| **Depends on** | 0002 Runtime contract (to be written before CRD implementation) |

## 1. Top-level architecture

kubeAgent is a Kubernetes-native framework for deploying and composing task-focused AI agents. A minimal deployment is one `Agent` YAML. A multi-agent application adds Agent files that reference each other as tools, and optionally an `Application` that groups them and reports aggregate state. Every agent has its own workload, service endpoint, configuration, and scaling lifecycle.

The framework is general-purpose at the application boundary. Agents can participate in DevOps reviews, microservice request paths, monitoring pipelines, and scheduled workflows. An agent can call existing HTTP services and MCP tool servers and can be called by ordinary software. Existing workloads retain their Kubernetes and GitOps lifecycle.

```mermaid
flowchart TB
    Git["GitOps or kubectl"] --> API["Agent and Application resources"]
    API --> Operator["kubeAgent operator"]
    Operator -->|Reconciliation| A["Agent workload and Service"]
    Operator -->|Reconciliation| B["Peer agent workload and Service"]
    Caller["Client or workflow engine"] --> A
    A --> B
    A --> External["HTTP service or MCP tool server"]
    A --> Model["Model provider"]
```

**Control plane.** One operator binary watches the two resource kinds and reconciles native Kubernetes resources. It publishes observed state through the Kubernetes API.

**Runtime.** Agent Pods run a runner image: a harness plus an adapter that implements the kubeAgent runtime contract (§4). Agents call models, tools, and peers directly. The operator stays outside the request path. During an operator outage, existing workloads keep serving their last applied configuration; new reconciliation waits for recovery.

## 2. API surface and ownership

| Resource | Authored by | Responsibility |
|---|---|---|
| `Agent` | Application team or GitOps | Declares one executable agent: instructions, model, harness, interfaces, tools and their targets, policy, workload settings. Owns its generated resources. |
| `Application` | Application team or GitOps | Optional grouping. Members are the Agents whose `spec.applicationRef` names it. Reports membership, tool-graph resolution, and aggregate readiness. Owns nothing. |

Membership has a single source of truth: the Agent's `applicationRef`, the same way a Service selects Pods. The Application holds no roster and no bindings, so adding or removing an agent touches one file. `applicationRef` is optional and mutable. Deleting an Application does not affect its agents; they keep running and drop out of the aggregate.

Use namespaced resources and same-namespace references in v1alpha1. Use a versioned API group under the project's domain; examples use `kubeagent.example.com/v1alpha1` as a placeholder. Define structural OpenAPI schemas, name-keyed lists (`x-kubernetes-list-type: map`), CEL rules for discriminated variants, and a `/status` subresource. Validate cross-object references in reconciliation, not admission, so GitOps can apply files in any order. Expose printer columns for readiness and endpoint. Keep instructions, requests, outputs, and credentials out of status. [Kubernetes CRD documentation](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definitions/)

| Agent section | Meaning |
|---|---|
| `instructions` | What the agent does and how: the system prompt handed to the harness. One field; there is no separate task description. |
| `model` | Provider, model name, optional endpoint (for a gateway), and optional credential reference. Passed through to the harness; the harness owns the model call. |
| `harness` | Runner image, adapter name, runtime contract version, adapter-specific configuration, and optional skill sources. |
| `interfaces` | Named inbound operations: name, version, input and output schema references, and allowed callers. Served through the runtime contract's single invoke route. |
| `tools` | Named outbound operations. Each declares a description and exactly one target: a peer agent interface, an HTTP service operation, an MCP tool, or a trusted local handler. |
| `policy` | Runtime limits and permissions: deadlines, concurrency, tool-call budgets, harness-native tool allowlist. Each field states its enforcement point (§6). |
| `workload` | Replicas or autoscaling, compute resources, and credential mounts. |

### Example

These fragments illustrate the API shape. They assume a compatible runner image and separately provisioned credentials and services.

`application.yaml` (optional)

```yaml
apiVersion: kubeagent.example.com/v1alpha1
kind: Application
metadata:
  name: incident-response
spec: {}
```

`agents/triage.yaml`

```yaml
apiVersion: kubeagent.example.com/v1alpha1
kind: Agent
metadata:
  name: triage
spec:
  applicationRef:
    name: incident-response
  instructions: |
    Classify incidents and recommend next steps.
  model:
    provider: anthropic
    name: claude-sonnet-5-5
    credentialsRef:
      name: model-credentials
      key: api-key
  harness:
    adapter: claude-code
    contractVersion: v1alpha1
    image: registry.example.com/kubeagent/claude-triage:0.1.0
    skills:
      - name: incident-triage
        format: claude-code
        source:
          imagePath: /opt/skills/incident-triage
  interfaces:
    - name: classify
      version: v1
      allowedCallers:
        - serviceAccount: incident-api
  tools:
    - name: summarizeLogs
      description: Summarize incident log evidence.
      target:
        agent:
          name: log-summary
          interface: summarize
    - name: normalizeSeverity
      description: Map a severity label to the application's severity scale.
      target:
        mcp:
          serviceRef:
            name: incident-tools
            port: http
          path: /mcp
          tool: normalize-severity
  policy:
    requestTimeoutSeconds: 45
    maxToolCalls: 5
    nativeTools: [Read, Grep]
  workload:
    replicas: 1
```

A separate `agents/log-summary.yaml` exposes the `summarize` interface with `allowedCallers: [{agent: triage}]`. The `incident-tools` Service fronts a deterministic MCP server. A minimal deployment is one Agent with no `applicationRef` and no targeted tools; it can still use trusted local tools packaged in its runner image. Schema reference fields are omitted until their format is decided (§9).

## 3. Interfaces, tools, and workflows

An **interface** is an operation the agent offers to callers. A **tool** is an operation available to the agent, bound to exactly one target. Multiple interfaces share one Service. Ingress, TLS termination, and public routing use the cluster's existing infrastructure.

Tool targets are a discriminated union:

| Target | Resolves to |
|---|---|
| `agent` | A peer Agent's declared interface, at its stable Service address, called through the runtime contract's invoke route. |
| `service` | An ordinary Service: port, method, path, and explicit operation contract. |
| `mcp` | One named tool on an existing MCP endpoint over a supported transport. The adapter is the MCP client. [MCP TypeScript SDK](https://ts.sdk.modelcontextprotocol.io/client.html) |
| `local` | A trusted handler packaged in the runner image. |

Each `mcp` target maps one agent tool to one MCP tool. This is deliberate least privilege: the agent sees only the tools it was granted, not everything a server offers. The cost is verbosity for servers with many tools; a grouping construct can be added later if that cost shows up in practice. If the adapter uses MCP discovery, it validates that the named tool exists and reports mismatches in readiness.

Reject duplicate, undeclared, and incompatible targets during reconciliation. Check declared interface versions. Validate payloads at runtime where schemas are available. When changing an interface incompatibly, publish both versions, migrate callers, then remove the old one. The operator resolves addresses from Service identity without waiting for Pods or calling third-party endpoints.

Local deterministic tools run as trusted handlers in the runner image, or as a sidecar when they need separate packaging. Shared tools and tools needing their own credentials run as a separate Deployment and Service. An agent may additionally expose an MCP interface when its adapter supports it.

**Tools describe available calls. Workflows define execution order.** A triage agent can decide to ask a peer for a log summary. A workflow engine can require log and metric collection in parallel, pass both outputs to classification, and require approval before publishing a critical report. Give each mandatory step one owner. CronJobs, CI pipelines, and workflow engines invoke the same interfaces as conventional applications.

Propagate deadlines, cancellation where supported, trace context, and bounded delegation depth across calls. Bound retries at one clear layer and use idempotency keys for retried operations with side effects. Durable execution history belongs with the workflow engine or backing service.

## 4. Runtime contract

The runtime contract is the boundary that makes harnesses replaceable. Every other section depends on it, so it is specified in its own proposal (0002) and accepted before CRD types are implemented. This section fixes its scope.

| Area | Contract |
|---|---|
| Configuration | The operator mounts the effective agent configuration as one file and Secrets at referenced paths. The adapter validates it at startup. |
| Inbound | One route: `POST /v1/interfaces/{name}` with a JSON envelope carrying input, deadline, delegation depth, and idempotency key; W3C `traceparent` for correlation. One error envelope with stable codes. Adapters implement one route, not one per interface. |
| Invocation modes | v1alpha1 requires synchronous request/response. The contract reserves asynchronous (`202 Accepted` plus an operation resource) and streaming (`text/event-stream`) modes now, so adding them later is not breaking. Adapters reject unsupported modes with a defined error. |
| Outbound | Agent targets use the same invoke route with a caller identity token (§6). MCP and HTTP targets use their own protocols. |
| Health | Liveness and readiness endpoints. Readiness fails on invalid configuration or missing required capabilities, not on peer health. |
| Capabilities | The adapter publishes a descriptor: supported model providers, tool target types, skill formats, invocation modes, and which policy fields it enforces. |
| Telemetry | OTLP export using the [OpenTelemetry GenAI semantic conventions](https://opentelemetry.io/docs/specs/semconv/gen-ai/) (`invoke_agent`, `execute_tool`, model call spans and `gen_ai.*` attributes). kubeAgent adds attributes only under its own namespace. |

**A2A.** [A2A](https://a2a-protocol.org/) was considered as the native invocation protocol. It brings asynchronous tasks and streaming but requires every caller, including ordinary microservices and workflow engines, to speak JSON-RPC task semantics. The native contract stays a plain HTTP envelope for those callers; an adapter may additionally expose A2A as a capability. Revisit if A2A becomes the dominant caller protocol.

## 5. Harnesses, models, and skills

The **harness** runs the agent loop and decides how it implements planning, tool registration, skill discovery, and execution. The **adapter** maps kubeAgent's configuration into the harness and implements the runtime contract. There is no separate model adapter: `model` settings pass through to the harness, which owns the model call. Harnesses that constrain model providers declare that in their capability descriptor.

Allow custom runner images that implement the contract. Keep adapter-specific configuration inside `harness`. The runner reports unsupported features through readiness and diagnostics. Portability across models and harnesses is a tested compatibility property, not an assumption.

**Skill behavior belongs to the harness.** kubeAgent delivers files; the adapter arranges the harness's native layout. For Claude Code, the adapter places a skill directory under `.claude/skills/` with its `SKILL.md`. Selecting a Claude model alone does not add Claude Code's skill discovery. A runner image that already contains skills, or a harness with no skill system, omits `harness.skills`. [Claude Code skills documentation](https://code.claude.com/docs/en/skills)

Start with image-bundled skills and optional read-only ConfigMap sources for small files. Add digest-pinned artifact sources once delivery, integrity, and caching are defined. A portable Agent Skills bundle is an optional adapter capability; adapters reject formats they cannot load. A skill can refer to tools, but tool access comes only from declared tools and runtime authorization. [Agent Skills specification](https://agentskills.io/specification)

## 6. Security

| Area | Design |
|---|---|
| Workload identity | Each agent gets its own ServiceAccount, named after the agent. The default token is not automounted. |
| Peer authentication | Callers send a projected ServiceAccount token whose audience is the target agent. The destination adapter verifies it (TokenReview or the cluster OIDC issuer) and checks the caller against the interface's `allowedCallers` (`agent` or `serviceAccount`). An unlisted caller is rejected. A tool target provides addressing; it never grants access. |
| Policy enforcement | Every policy field names its enforcement point. Adapter-enforced fields (`maxToolCalls`, `nativeTools`, concurrency) are only as strong as the adapter; the adapter must list them in its descriptor, and the runner fails readiness if a requested field is unsupported. Out-of-process controls (NetworkPolicy, destination authorization, gateway quotas) are the actual security boundary. An out-of-process egress proxy is a roadmap candidate. |
| Harness-native tools | Harnesses such as Claude Code can read files and run shell commands. `policy.nativeTools` is an allowlist, empty by default; the adapter maps it into the harness's own permission settings. The Pod is the backstop: non-root, read-only root filesystem, no privilege escalation, dropped capabilities, read-only skill mounts. |
| Prompt injection | Treat tool and peer outputs as untrusted input. Destination authorization and bounded delegation depth limit what an injected instruction can reach. |
| Network | Generate (where the platform enables it) a default-deny egress NetworkPolicy that allows the model endpoint and declared targets. |
| Tenant isolation | Agent authorship is privileged workload creation. Enforce allowed images, Secret references, and Pod settings through namespace and admission policy. Separate tenants by namespace. |
| Secrets and telemetry | Keep Secret values out of CRs, ConfigMaps, status, and logs. Keep prompts and tool payloads out of default telemetry. |

## 7. Reconciliation and lifecycle

| Controller | Responsibilities |
|---|---|
| Agent reconciler | Validate the spec and tool targets, render the effective configuration, and reconcile generated objects. Publish endpoint and rollout state. |
| Application reconciler | Read-only aggregation. List member Agents by `applicationRef`, report membership, unresolved targets, and aggregate readiness. |

For each Agent, generate a Deployment, ClusterIP Service, ServiceAccount, one ConfigMap holding the effective configuration, and the egress NetworkPolicy when enabled. Use existing Secrets through explicit references.

1. **Resolve.** Validate tool targets and adapter compatibility. Resolve peer addresses by Service identity, independent of target readiness. Index Agents and referenced Services so relevant changes enqueue affected agents.
2. **Apply.** Use stable names, owner references to the Agent, and server-side apply with a dedicated field manager. Report ownership conflicts instead of adopting unrelated objects. [Owner references](https://kubernetes.io/docs/concepts/overview/working-with-objects/owners-dependents/) · [Server-side apply](https://kubernetes.io/docs/reference/using-api/server-side-apply/)
3. **Roll out.** Write the effective configuration to the agent's ConfigMap and put its checksum in a Pod template annotation, so only agents whose configuration changed roll out. Secret rotation follows adapter-supported reload or a controlled restart. [Kubernetes ConfigMaps](https://kubernetes.io/docs/concepts/configuration/configmap/)
4. **Report.** Conditions `ResolvedRefs`, `WorkloadReady`, and `Ready`, each with `observedGeneration` and actionable reasons. Record the last applied configuration checksum.
5. **Invalid spec.** An invalid spec is not applied. A new agent waits; a running agent keeps its last applied configuration, and status says why. Revoking access is enforced at the destination, where `allowedCallers` is checked on every call: it needs only the destination's configuration update, never the caller's rollout or cooperation.
6. **Delete.** Deleting an Agent garbage-collects its owned objects. Referenced external resources keep their owners.

Reconciliation is idempotent and recovers from partial writes. A change spanning several agents is not an atomic rollout; coordinate breaking changes through interface versions.

## 8. Scaling and operations

| Area | Initial design |
|---|---|
| Workload scaling | Stateless replicas. When HPA is enabled, the operator omits `replicas` from its applied intent. Shared session state lives in an external store. |
| Capacity | Per-agent resource requests, concurrency, deadlines, and tool budgets. Shared model quotas are enforced at the provider or a gateway; per-Pod limits control only local load. |
| Operator scaling | Indexed watches, bounded workers, rate-limited retries, status writes only on change, leader election. Namespace sharding when load warrants it. |
| Observability | Traces, metrics, and logs per §4 telemetry. Measure latency, errors, concurrency, token usage, and reconciliation lag. |

### API versioning

- **v1alpha1**: no compatibility guarantee; fields may change between releases. One served and stored version.
- **v1beta1**: introduced once acceptance criteria (§10) pass. From here, follow the [Kubernetes API deprecation policy](https://kubernetes.io/docs/reference/using-api/deprecation-policy/). Serve both versions with a conversion webhook, using the newest version as the hub.
- **Storage migration**: after a new storage version ships, rewrite stored objects, then drop the old version from `status.storedVersions` before removing it from the CRD.
- Every version change ships with round-trip conversion tests.

## 9. Extension roadmap

Keep the core at two CRDs. Introduce a kind only when it has its own owner, lifecycle, permission boundary, or demonstrated reuse.

| Candidate | What would justify it |
|---|---|
| `ModelProfile` | Shared provider configuration and credentials managed independently of agents. |
| `HarnessProfile` | Shared adapter settings and runner images; enables static capability validation in the operator. |
| `Tool` or `CapabilityBinding` | Independent publishing of operation contracts or shared endpoint bindings. |
| `Skill` | Independent publishing and versioning of skill artifacts. |
| `ToolServer` | kubeAgent provisioning HTTP or MCP tool workloads. |
| `AgentRun` | A Kubernetes API to submit and track one-off executions (pairs with the reserved async mode). |
| `Workflow` / `WorkflowRun` | Portable workflows, once adapters preserve retries, cancellation, approvals, and output semantics. |
| Persistent storage | Per-agent volumes, retention API, StatefulSet support — when a scenario requires durable local state. |
| Egress proxy | Out-of-process enforcement of tool budgets and destinations. |
| Entry points | Application-level published operations, once a gateway or catalog consumes them. |

## 10. First-release acceptance criteria

| Scenario | Observable result |
|---|---|
| Single agent | One Agent YAML becomes callable and loads a native skill and a trusted local tool. |
| Any order | Agent and Application YAMLs applied in any order converge to the same state. |
| Mixed application | An ordinary service calls an agent, which calls a peer and an MCP tool server. |
| Workflow | An existing workflow engine invokes the same interfaces with explicit ordering and approval. |
| Rollout and recovery | A configuration change rolls out only the affected agent. An invalid target produces actionable status and leaves the running agent unchanged. |
| Authorization | A caller not in `allowedCallers` is rejected; removing a caller from the list revokes access once the destination applies its configuration, with no change to the caller. |
| Portability | The same task and interface pass against two model configurations. A second harness passes the runtime contract tests before harness portability is claimed. |
| Scaling | Stateless replicas scale behind a stable Service. Request budgets behave as configured. |
| Ownership | GitOps manages the CRs; the operator manages generated children. External Services survive Agent and Application deletion. |

## 11. Open decisions

1. Runtime contract details (proposal 0002).
2. Schema reference format for interface input and output.
3. Supported MCP transport version.
4. Token verification method at the destination: TokenReview versus OIDC issuer discovery.

The example manifests are design illustrations and have not been validated against an implemented CRD.
