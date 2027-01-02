# Errors and conditions

Two kinds of answers say what went wrong: a failed call returns a problem with a `code` ([call errors](#call-errors)), and every resource reports its state in status conditions with a `reason` ([condition reasons](#condition-reasons)). [Troubleshooting](../guides/troubleshooting.md) says what to do about the common ones.

## Call errors

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details (`application/problem+json`) with a `code`:

| Status | `code` | Meaning |
|---|---|---|
| 400 | `InvalidInput` | The input does not match the interface's schema, or a header is invalid. |
| 400 | `UserContextRequired` | The interface requires `Crewkube-User`, or with `requireVerifiedUser` a verified `Crewkube-User-Token`. |
| 401 | `Unauthenticated` | No token, or a token that is invalid, expired, or for another audience; also an invalid `Crewkube-User-Token`. |
| 403 | `Forbidden` | The caller is not allowed on this interface, or sent a user context without `assertsUser`. |
| 403 | `MemoryAccessDenied` | On `/v1/memory`: a `user` memory without a user context, or a `caller` memory with one. |
| 409 | `KnowledgeFull` | On `/v1/knowledge`: a new key in a knowledge that holds its `maxRecords`. |
| 404 | `NotFound` | Unknown interface, version, or run. |
| 404 | `SessionNotFound` | Unknown or expired session, or one of another owner or interface version. |
| 409 | `SessionBusy` | Another turn of the session is running. |
| 409 | `ApprovalNotPending` | No call of the run waits for this approver, or several do and `call` names none of them. |
| 409 | `ResumeUnsupported` | The run is not `Interrupted`, the namespace's run store keeps no checkpoints, the agent's runner does not declare `checkpoints`, or it saved none. |
| 405 | `SyncNotSupported` | The agent runs in `Job` mode: send the call with `Prefer: respond-async`. |
| 412 | `SessionConflict` | `If-Match` names another turn count, or the session changed during the turn; the turn was not added. |
| 413 | `PayloadTooLarge` | The body is larger than 1 MiB, or larger than 256 KiB for an asynchronous run. |
| 422 | `BudgetExceeded` | The call reached a budget limit, here or in a peer agent below it. |
| 422 | `CallCycle` | A tool call would come back to an agent already in the call chain. |
| 422 | `GuardrailViolation` | An input guardrail blocked the call. |
| 429 | `RateLimited` | The agent's queue of asynchronous runs is full; retry after `Retry-After`. |
| 502 | `InvalidOutput` | The model's output does not match the schema, also after one repair. |
| 502 | `OutputBlocked` | An output guardrail blocked the answer. |
| 502 | `ToolFailed` | A tool failed in a way the runner could not recover from. |
| 502 | `ServerToolNotAllowed` | The agent's model request carried a tool the provider runs itself (web search, code execution, an MCP connector) that the Agent does not list in `model.serverTools`. |
| 503 | `PolicyViolation` | The agent is suspended: a policy change made it violate a `Hard` [AgentPolicy](agentpolicy.md) rule. Not retryable until the agent or the policy is fixed. |
| 503 | `Overloaded` | The replica is at its concurrency limit; retry after `Retry-After`. |
| 503 | `ModelUnavailable` | The model provider did not answer or refused, or the gate's circuit breaker is open after three failures in a row (`Retry-After`). |
| 503 | `ArtifactsUnavailable` | An input names an artifact, and no artifact store serves the namespace, or it did not answer. |
| 503 | `SessionStoreUnavailable` | The session store did not answer; the turn was not added. |
| 504 | `DeadlineExceeded` | The call reached `maxDuration`. |
| 500 | `Internal` | An unexpected error in the agent. |

## Condition reasons

Agent:

| Reason | Condition | Meaning |
|---|---|---|
| `Ready` | `Ready` | The agent accepts calls. During a rollout it stays True while a replica serves; `WorkloadReady` turns True when the new revision has rolled out. |
| `LastConfiguration` | `Ready` (True) | The agent serves its last valid configuration; `ResolvedRefs` says what is wrong with the current spec. |
| `NoAllowedCallers` | `Ready` | Deployed, but no interface has an allowed caller. |
| `PolicyViolation` | `Ready` (False), `PolicyCompliant` (False) | The agent violates an [AgentPolicy](agentpolicy.md) rule; the message names the policy, rule, and field. On `Ready`: a new agent is not deployed, or a running one is suspended under a `Hard` rule. |
| `Compliant` | `PolicyCompliant` (True) | The agent meets every policy that covers it. Without a covering policy the condition is absent. |
| `RollingOut`, `Available` | `WorkloadReady` | The Deployment is rolling out, or all replicas are available. After a change, wait for `WorkloadReady` before calling what the change added. On `Ready`, `RollingOut` means no replica is available yet. |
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
| `InputSchemaRequired` | `ResolvedRefs` | A tool on an A2A ToolProvider has no `inputSchema`. |
| `IssuerNotFound` | `ResolvedRefs` | An `allowedCallers[].issuer` names no issuer of the chart's `userIssuers`. |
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
