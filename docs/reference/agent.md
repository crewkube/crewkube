# Agent

Concept: [Agent](../concepts/agent.md)

```yaml
apiVersion: crewkube.com/v1beta1
kind: Agent
```

| Field | Type | Meaning |
|---|---|---|
| `metadata.name` | string | A DNS label of at most 58 characters that starts with a letter: the agent's Services are named `<name>` and `<name>-pods`. |
| `spec.instructions` | string, required | The system prompt handed to the runner. |
| `spec.profile` | string | An [AgentProfile](agentprofile.md) of the agent's namespace whose `model`, `runner`, `limits`, and `workload` are this agent's defaults; the agent's own values win, field by field. |
| `spec.model.provider` | string, required unless the profile sets a model | Name of a [ModelProvider](modelprovider.md) in the agent's namespace. |
| `spec.model.name` | string, required with `model` | The model's name at the provider, for example `qwen3:0.6b` or `gpt-5`. |
| `spec.model.serverTools[]` | strings, at most 16 | Tools the provider runs itself that the agent's model requests may carry: the tool type without its version date (`web_search`, `web_fetch`, `code_execution`, Gemini's `google_search`), `mcp` for an MCP connector in the request, `web_search` for OpenAI's `web_search_options`. The gate refuses every other one, and every tool type it does not know, with `ServerToolNotAllowed` (`502` to the caller). Off by default: these tools reach the internet for the agent, past the egress boundary and the gate's tool checks. |
| `spec.runner.image` | string, required in `runner` | A runner image in place of the built-in runner nano: a [custom runner](custom-runners.md) that implements the runtime contract, or another build of nano. |
| `spec.skills[].name` | string | A [Skill](skill.md) in the agent's namespace. |
| `spec.skills[].ignoreScripts` | bool | Load only the instructions and files of a skill with scripts. Required for such skills on nano, which cannot run code. |
| `spec.interfaces[]` | list | The agent's operations; see [Interface](#interface). Without interfaces, the agent has the default interface `ask/v1`: input `{"prompt": string}`, output `{"text": string}`. |
| `spec.callers[]` | list of [Caller](#caller) | The allowed callers of the default interface. Refused together with `interfaces`. |
| `spec.tools[]` | list of [Tool](#tool) | Operations the agent's model may call, at most 64. The names `tools_search` and `tools_call` are reserved. |
| `spec.toolSearch.threshold` | int, 1–64 | With more declared tools than this, the model sees only the pinned tools plus `tools_search` and `tools_call`, served by the gate ([Many tools](../concepts/tools.md#many-tools)). |
| `spec.toolSearch.pinned[]` | strings | Declared tools the model always sees, at most 16. |
| `spec.memory[]` | list | The [AgentMemories](agentmemory.md) of the namespace the agent uses, at most 8: `name` and `mode`, `read` (default) or `readWrite`. The gate serves each as tools; the effective mode is the lower of this one and the memory's `access`. A memory that is missing or grants no access holds the Agent back (`MemoryAccessDenied`). |
| `spec.knowledge[]` | list | The [AgentKnowledges](agentknowledge.md) of the namespace the agent searches, at most 8: `name`. The gate serves each as the tool `<name>_search`; agents never write knowledge. A knowledge that is missing or grants no access holds the Agent back (`KnowledgeAccessDenied`). |
| `spec.applicationRef.name` | string | Makes the agent a member of an [Application](application.md) in its namespace. |
| `spec.limits.concurrency` | int | Calls one replica serves at once, synchronous and asynchronous together. Default 4. More synchronous calls get `503 Overloaded` with `Retry-After`. |
| `spec.limits.budget.maxDuration` | duration | Deadline of one call, at least `1s`. Default `60s`. |
| `spec.limits.budget.maxModelCalls` | int | Most model calls one call may make. |
| `spec.limits.budget.maxTokens` | int | Most tokens one call may use. |
| `spec.limits.budget.maxToolCalls` | int | Most tool calls one call may make. |
| `spec.limits.budget.maxCost` | string | Most one call may cost across its call tree, a decimal amount in the cluster's currency such as `"0.50"` (at most six places). The gate estimates each answer's cost from the model's [pricing](modelprovider.md), or takes the cost a model gateway reports; a model without a price costs nothing. |
| `spec.limits.budget.maxDelegationDepth` | int, 0–32 | How many levels of peer agent calls may follow below this agent; `0` allows none. |
| `spec.limits.budget.maxAgentInvocations` | int | Most peer agent calls the whole call tree below this agent may make. |
| `spec.limits.maxArtifactBytes` | quantity | Largest [artifact](http-api.md#artifacts) one run may write, such as `10Mi`. Default `100Mi`. |
| `spec.workload.mode` | string | `Deployment` (default); `OnDemand`: scaled to zero with KEDA and its HTTP add-on, see [OnDemand](../concepts/agent.md#ondemand); or `Job`: each asynchronous run in a Job of its own, synchronous calls refused, see [Job](../concepts/agent.md#job). An interface with a `session` is refused with `Job`. |
| `spec.workload.onDemand.maxReplicas` | int | For `OnDemand`: the most replicas KEDA starts. Default 10. |
| `spec.workload.onDemand.idleTimeout` | duration | For `OnDemand`: how long without calls or runs before the agent scales to zero. Default `5m`. |
| `spec.workload.replicas` | int | Replicas. Unset, the agent starts with one replica and the operator leaves the count to a HorizontalPodAutoscaler or `kubectl scale`. Set, the operator keeps it; above 1 it adds a PodDisruptionBudget. Not with `OnDemand`. With `Job`, the replicas that accept runs. |
| `spec.workload.resources.gate` | ResourceRequirements | Resources of the `crewkube-gate` container. Default requests 50m CPU, 64Mi memory. |
| `spec.workload.resources.runner` | ResourceRequirements | Resources of the runner container. Default requests 100m CPU, 128Mi memory. |
| `spec.workload.runtimeClassName` | string | A [RuntimeClass](https://kubernetes.io/docs/concepts/containers/runtime-class/) the agent's Pods run under, such as a gVisor or Kata sandbox, see [Sandbox runtimes](../concepts/security.md#sandbox-runtimes). Not rolled out while it does not exist (`ResolvedRefs` `False`, reason `RuntimeClassNotFound`). |
| `status.endpoint` | string | The agent's in-cluster address, `http://<name>.<namespace>.svc`. |
| `status.configDigest` | string | Digest of the effective configuration the agent runs; recorded in every audit line. |
| `status.pendingDigest` | string | A new configuration an AgentPolicy holds back until its [evaluations](agentevaluation.md#gating-rollouts) passed on it. |
| `status.revision` | int | Number of the revision the agent runs: a ControllerRevision named `<agent>-<configDigest>`. The newest ten are kept. |
| `status.images[]` | `{container, imageID}` | The image digests the running Pods report, so a moved tag is visible. |
| `status.policies[]` | strings | The [AgentPolicies](agentpolicy.md) that cover the agent. |
| `status.effectiveBudget` | Budget | The agent's budget under the policies' ceilings. |
| `status.evaluations[]` | `{name, revision, phase}` | The [AgentEvaluations](agentevaluation.md) of the agent and the result of each one's last run. |
| `status.conditions` | list | `ResolvedRefs`, `WorkloadReady`, `Ready`, `Degraded`, and `PolicyCompliant` when a policy covers the agent; see [condition reasons](errors.md#condition-reasons). |

A budget arriving with a call from a peer (`Crewkube-Budget`, see [HTTP API](http-api.md#headers)) lowers these limits for that call; it never raises them.

## Interface

| Field | Type | Meaning |
|---|---|---|
| `name` | string, required | Part of the route `/v1/interfaces/{name}/{version}`. |
| `version` | string, required | Such as `v1`. A deployed version cannot change incompatibly. |
| `description` | string | Shown in discovery and OpenAPI. |
| `instructions` | string | Added to the agent's instructions for this interface. |
| `contract` | string | An [InterfaceContract](interfacecontract.md) of the namespace whose version named like this interface's gives `description`, `inputSchema`, and `outputSchema` or `decision`; those are then not set here. |
| `inputSchema` | JSON Schema 2020-12, required without `contract` | Schema of the request body. |
| `outputSchema` | JSON Schema 2020-12 | Schema of the response body. Not with `decision`. |
| `decision.options` | map of name to description | Makes this a decision interface: the answer is one option. Adding or renaming an option needs a new version. |
| `decision.reason` | bool | Adds a short `reason` to the answer. |
| `decision.examples[]` | `{input, decision}` | Example inputs and their decisions for the model. Each input must match `inputSchema`, each decision must be an option. |
| `decision.minConfidence` | number, 0 < x ≤ 1 | The lowest confidence a decision may have. Needs a provider with token probabilities, else `ConfidenceUnsupported`. |
| `decision.whenUnsure` | string | The option a decision below `minConfidence`, or without a confidence, becomes. Required with `minConfidence`. |
| `guardrails.input[]`, `guardrails.output[]`, `guardrails.toolResults[]` | list of [Guardrail](#guardrail) | Checks on the input before the runner sees it, on the output before the caller does, and on every tool and peer result before the runner sees it; at most 16 each. |
| `session.ttl` | duration | How long a session is kept after its last turn. Default `24h`. Needs a [StateStore](statestore.md) serving `sessions`, else `SessionStoreUnavailable` ([Sessions](../concepts/memory.md#sessions)). |
| `session.maxTurns` | int, 1–1000 | The newest turns kept and sent to the runner. Default 50. |
| `session.maxHistoryTokens` | int | Sends the runner only the newest turns that fit, estimated at four bytes a token. |
| `session.owner` | `user` \| `caller` | Whose session it is: the user in the user context (default; the caller without one), or the caller, for group conversations through a trusted front end. |
| `session.stateSchema` | JSON Schema 2020-12, ≤ 8 KiB | A small state the runner carries from turn to turn, validated by the gate and never returned to the caller. Needs a runner with `history`. |
| `allowedCallers[]` | list of [Caller](#caller) | Who may call this interface. Without callers, nobody can. |
| `requireUserContext` | bool | Refuses calls without `Crewkube-User` with `400 UserContextRequired`. |
| `requireVerifiedUser` | bool | Refuses calls without a `Crewkube-User-Token` that the gate verified against an issuer in the chart's `userIssuers`, with `400 UserContextRequired` ([Verified users](../concepts/security.md)). Implies `requireUserContext`. |

A decision interface answers `{"decision": <option>, "unsure": false}`, plus `"reason"` when `decision.reason` is set and `"confidence"` when the model reports token probabilities. Confidence is the joint probability of the tokens that spell the chosen option. Below `minConfidence`, the answer is `whenUnsure` with `"unsure": true`. Its generated schema appears in OpenAPI.

## Guardrail

Each entry is a built-in `check`, a `cel` rule, or a guard `agent`. Guardrails run in order; input guardrails before an asynchronous run is stored.

| Field | Meaning |
|---|---|
| `check` | `secrets` (private keys, cloud, Git host, and model provider tokens, JWTs), `pii` (see `types`), `size`, or `denylist`. Applies to every string of the JSON value. |
| `cel` | A rule on the JSON value, named `self`, that must be true, such as `self.refund.amount <= 500`. A rule that cannot be evaluated fails. |
| `agent`, `interface` (default `check`), `version` (default `v1`) | A guard: an Agent of the namespace whose interface answers an object with a required boolean `allow` and a `reason`. The gate posts the JSON value to it with the agent's own token, so the guard must list this agent in `allowedCallers`. A guard that does not answer blocks. Guard calls are not charged to the call's budget; the audit line counts them as `guardCalls`. |
| `action` | `block` (default; input `422 GuardrailViolation`, output `502 OutputBlocked`, tool result: the runner gets a `GuardrailViolation` tool error), `redact` (not for a guard agent) (replaces each match with `[REDACTED:<type>]`, then checks the schema again; for `secrets`, `pii`, `denylist`), or `flag` (only records it). |
| `types` | For `pii`: any of `email`, `phone`, `iban`, `card`, `ip`. Default all. |
| `maxBytes`, `maxLength` | For `size`: the whole value in bytes, every string in characters. |
| `words`, `patterns` | For `denylist`: whole words ignoring case, and RE2 regular expressions. |

The decision of every guardrail that matched is in the audit line and the metric `crewkube_guardrail_decisions_total`, never the matched content.

## Caller

| Field | Meaning |
|---|---|
| `serviceAccount` | A ServiceAccount of the agent's namespace. |
| `agent` | An Agent of the agent's namespace; it calls with its own ServiceAccount. |
| `trigger` | An [AgentTrigger](agenttrigger.md) of the agent's namespace; it calls with its ServiceAccount `trigger-<name>` and sends no user context. |
| `flow` | A [Flow](flow.md) of the agent's namespace; its steps call with its ServiceAccount `flow-<name>`. With `assertsUser`, the run's user context reaches the agent. |
| `agentSelector` | Every other Agent of the namespace with these labels; `{}` allows them all. For a guard agent that serves every agent a policy covers. Not with `assertsUser`. |
| `issuer` | `{name, groups}`: callers outside the cluster with an OAuth bearer token of the trusted issuer `name` (the chart's `userIssuers`), issued for the audience `crewkube.com/<namespace>/<agent>`; with `groups`, only users in one of them (the issuer's `groupsClaim`). The token's user is the caller and a verified user context. An issuer the chart does not name: `IssuerNotFound`. Not with `assertsUser`, and not on a Flow. See [Callers outside the cluster](../concepts/security.md#callers-outside-the-cluster). |
| `assertsUser` | Trusts the caller to send a user context (`Crewkube-User`). From any other caller, a call with one is refused with `403 Forbidden`. |

Removing a caller revokes its access as soon as the agent's gate has the new configuration; the caller needs no change.

## Tool

| Field | Type | Meaning |
|---|---|---|
| `name` | string, required | The name the model calls the tool by. |
| `description` | string, required | What the tool does and when to use it. The model sees this description, never a server's. |
| `target` | required | Exactly one of `agent`, `service`, or `toolProvider`. |
| `budgetShare` | int, 1–100 | For an `agent` target: the percent of the remaining budget a call gets. Default: an equal share of what remains among the calls in flight and the caller. |
| `approval.approvers[]` | list of [Caller](#caller), 1–16, required in `approval` | Who may approve or reject a held call ([Approval](../concepts/tools.md#approval)). They see the call's arguments. |
| `approval.timeout` | duration | How long a call waits; unanswered, it is rejected. Default and maximum: the run's remaining deadline. |

| Target | Fields | Meaning |
|---|---|---|
| `agent` | `name`, `interface` (default `ask`), `version` (default `v1`) | An interface of another Agent of the namespace; its input schema is the tool's. The peer must list this agent in the interface's `allowedCallers`. |
| `service` | `serviceRef {name, port}` (port by number or name), `method` (`POST` default, `PUT`, `PATCH`, or `GET`: the arguments become the query string, one parameter per property, which must be a string, number, integer, boolean, or an array of those, else `InvalidSchema`), `path`, `inputSchema`, `outputSchema`, or `contract {name, version}` instead of the schemas | One HTTP operation of a Service of the namespace; the arguments are its JSON body. A response that does not match `outputSchema` is a failed call. With `contract`, an [InterfaceContract](interfacecontract.md) version gives both schemas. |
| `toolProvider` | `name`, `tool`, `inputSchema`, `outputSchema` | One tool of a [ToolProvider](toolprovider.md). A pinned `inputSchema` refuses calls while the server's differs. |

The gate makes every tool call with the agent's own token (audience `crewkube.com/<namespace>` for peers, `crewkube.com/<namespace>/<service>` for Services), the call chain, an idempotency key, and the user context. A call chain that comes back to an agent ends the call with `422 CallCycle`.

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/agent.md"
