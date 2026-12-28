# Condition reasons

Agent:

| Reason | Condition | Meaning |
|---|---|---|
| `Ready` | `Ready` | The agent accepts calls. |
| `LastConfiguration` | `Ready` (True) | The agent serves its last valid configuration; `ResolvedRefs` says what is wrong with the current spec. |
| `NoAllowedCallers` | `Ready` | Deployed, but no interface has an allowed caller. |
| `PolicyViolation` | `Ready` (False), `PolicyCompliant` (False) | The agent violates an [AgentPolicy](agentpolicy.md) rule; the message names the policy, rule, and field. On `Ready`: a new agent is not deployed, or a running one is suspended under a `Hard` rule. |
| `Compliant` | `PolicyCompliant` (True) | The agent meets every policy that covers it. Without a covering policy the condition is absent. |
| `RollingOut`, `Available` | `WorkloadReady` | The Deployment is rolling out, or all replicas are available. |
| `ScaledToZero` | `WorkloadReady` | An `OnDemand` agent has no replica; the next call or queued run starts one. |
| `OnDemandUnavailable` | `ResolvedRefs` | `workload.mode: OnDemand`, but KEDA, its HTTP add-on, or the add-on's interceptor is missing. The Agent is not rolled out. |
| `DependencyFailing`, `Healthy` | `Degraded` | A gate reported its model, a tool, or a tool server failing within the last five minutes; the message names them (`model`, `tool/<name>`, `toolprovider/<name>`, or `runner` with `UnsupportedCapability` when the runner lacks a capability the Agent needs; such a gate stays not ready). `Degraded` never changes readiness or traffic. |
| `ModelProviderNotFound`, `ModelProviderNotReady`, `ModelProviderAccessDenied` | `ResolvedRefs` | The ModelProvider is missing, not ready, or does not admit this Agent. |
| `ProfileNotFound` | `ResolvedRefs` | The [AgentProfile](agentprofile.md) the Agent names does not exist. |
| `ConfidenceUnsupported` | `ResolvedRefs` | `minConfidence` is set, but the provider has no token probabilities. |
| `SkillNotFound`, `SkillNotReady`, `SkillsTooLarge` | `ResolvedRefs` | A skill is missing, invalid, or not fetched yet, or the inline skills together are too large. |
| `SkillToolMissing` | `ResolvedRefs` | A skill requires a tool the Agent does not declare. |
| `ArtifactStoreUnavailable` | `ResolvedRefs` | A StateStore in the namespace serves `artifacts`, and it is not ready. |
| `RunStoreUnavailable` | `ResolvedRefs` | A StateStore in the namespace serves `runs`, and it is not ready. The Agent's async runs never move silently to another store; a running Agent keeps its last configuration. |
| `MemoryAccessDenied` | `ResolvedRefs` | An [AgentMemory](agentmemory.md) the Agent names does not exist or grants it no access. |
| `KnowledgeAccessDenied` | `ResolvedRefs` | An [AgentKnowledge](agentknowledge.md) the Agent names does not exist or grants it no access. |
| `MemoryStoreUnavailable` | `ResolvedRefs` | The Agent uses a memory or knowledge, but no ready StateStore in the namespace serves `memory`. |
| `StoreUnsuitable` | `ResolvedRefs` | The Agent uses a vector memory or knowledge, but the StateStore serving `memory` has no pgvector (`status.vectorSearch` is false). |
| `EmbeddingUnsupported` | `ResolvedRefs` | A vector memory's or knowledge's embedding provider is not of type `openai` or `openai-compatible`. A missing or not admitting provider is `ModelProviderNotFound` or `ModelProviderAccessDenied`. |
| `SessionStoreUnavailable` | `ResolvedRefs` | An interface has a `session`, but no ready StateStore in the namespace serves `sessions`. |
| `UnsupportedCapability` | `ResolvedRefs` | A skill has scripts, the runner cannot run code, and `ignoreScripts` is not set. |
| `ToolTargetNotFound` | `ResolvedRefs` | A tool's peer Agent, its interface version, or its Service or port does not exist. |
| `InvalidTool` | `ResolvedRefs` | A tool is invalid, for example a schema that does not compile or an agent calling itself. |
| `ToolProviderNotFound`, `ToolProviderNotReady`, `ToolProviderAccessDenied` | `ResolvedRefs` | The ToolProvider is missing, not ready, or does not admit this Agent. |
| `InputSchemaRequired` | `ResolvedRefs` | A tool on an A2A ToolProvider has no `inputSchema` (v0.5). |
| `IssuerNotFound` | `ResolvedRefs` | An `allowedCallers[].issuer` names no issuer of the chart's `userIssuers` (v0.5). |
| `UnsupportedRunner` | `ResolvedRefs` | A runner other than `nano`. |
| `InvalidSchema`, `InvalidLimits`, `InvalidGuardrail` | `ResolvedRefs` | An interface, a limit, or a guardrail (CEL rule, pattern, a guard whose interface does not answer `allow`) is invalid. |
| `GuardNotFound` | `ResolvedRefs` | A guardrail's guard agent, or its interface, does not exist. |
| `IncompatibleInterfaceChange` | `ResolvedRefs` | A change, of the Agent or of an InterfaceContract it implements, would break callers of a deployed version; add a new version instead. |
| `ContractNotFound` | `ResolvedRefs` | An interface's InterfaceContract does not exist. |
| `ContractVersionMissing` | `ResolvedRefs` | The InterfaceContract has no version named like the interface's. |
| `OwnershipConflict` | `Ready` | An object the operator would create already exists and belongs to someone else. |

ModelProvider: `SecretNotFound`, `SecretKeyMissing`, `SecretNotUsable`, `GatewayUnavailable`.

StateStore: `StoreConflict`, `StoreNotIsolated`, `StoreAccessDenied`, `StoreUnreachable`, `InvalidURL`, `SecretNotFound`, `SecretNotUsable`, `SecretKeyMissing` ([checks](statestore.md#checks)).

ToolProvider: `ServiceNotFound`, `InvalidURL` (also an address outside the cluster without `https`), `EgressGatewayUnavailable` (the namespace's egress gateway has no available replica yet), `SecretNotFound`, `SecretNotUsable`; `Degraded` with `DependencyFailing` or `Healthy`.

Skill: `InvalidSkill`; for OCI skills also `EgressGatewayRequired` (registry outside the cluster), `PullFailed` (retried every minute), `SecretNotFound`, `SecretNotUsable`.

Application: `AllReady`, `MembersNotReady`, `NoMembers`.

InterfaceContract: `InvalidSchema`.

Flow: `InvalidStep`, `TargetNotFound`, `CallerNotAllowed`, `UserRequired`, `EngineNotInstalled` (the flow engine, or Argo Workflows for `engine: argo`), `OwnershipConflict` ([fields](flow.md#flow-fields)).

AgentTrigger: `TargetNotFound`, `CallerNotAllowed`, `InvalidInput`, `InputSchemaMismatch`, `OwnershipConflict` ([checks](agenttrigger.md#checks)).

AgentEvaluation (condition `Passed`): `ThresholdsMet`, `ThresholdNotMet`, `Running`, `TargetNotReady`, `EvaluationError`, `TargetNotFound`, `InvalidCase`, `CasesNotFound`, `OwnershipConflict` ([status](agentevaluation.md#status)).
