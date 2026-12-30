<!-- Generated from the AgentPolicy CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | AgentPolicySpec constrains the Agents of its namespace. It never grants access. |
| `spec.agentSelector` | object | AgentSelector picks the Agents the policy covers; empty covers every Agent of the namespace. |
| `spec.agentSelector.matchExpressions` | list of object | matchExpressions is a list of label selector requirements. The requirements are ANDed. |
| `spec.agentSelector.matchExpressions[].key` | string | key is the label key that the selector applies to. Required. |
| `spec.agentSelector.matchExpressions[].operator` | string | operator represents a key's relationship to a set of values. Valid operators are In, NotIn, Exists and DoesNotExist. Required. |
| `spec.agentSelector.matchExpressions[].values` | list of string | values is an array of string values. If the operator is In or NotIn, the values array must be non-empty. If the operator is Exists or DoesNotExist, the values array must be empty. This array is replaced during a strategic merge patch. |
| `spec.agentSelector.matchLabels` | map of string | matchLabels is a map of {key,value} pairs. A single {key,value} in the matchLabels map is equivalent to an element of matchExpressions, whose key field is "key", the operator is "In", and the values array contains only "value". The requirements are ANDed. |
| `spec.approvals` | object | Approvals names tools that must declare an approval, by name or by target. |
| `spec.approvals.agents` | list of string | At least 1. |
| `spec.approvals.enforcement` | string | Enforcement says what a violated rule does. Required. One of `Hard`, `Soft`. |
| `spec.approvals.services` | list of string | At least 1. |
| `spec.approvals.toolProviders` | list of string | At least 1. |
| `spec.approvals.tools` | list of string | At least 1. |
| `spec.egress` | object | Egress limits the hosts of the ToolProviders outside the cluster the Agents use. Several matching policies allow only the hosts every one of them allows. |
| `spec.egress.allowedHosts` | list of string | AllowedHosts are host names such as api.example.com, or *.example.com for any name under example.com, each optionally with :port; without a port any port matches. Required. At most 64. At least 1. |
| `spec.egress.enforcement` | string | Enforcement says what a violated rule does. Required. One of `Hard`, `Soft`. |
| `spec.evaluations` | object | Evaluations gates the Agents' rollouts on their evaluations. |
| `spec.evaluations.required` | boolean | Required turns the gate on. Required. |
| `spec.guardrails` | object | Guardrails are required on every interface of the Agents, always applied: input guardrails before the Agent's own, output guardrails after them, tool-result guardrails before them. |
| `spec.guardrails.input` | list of object | Input guardrails run after input schema validation; a block answers GuardrailViolation (422). At most 16. |
| `spec.guardrails.input[].action` | string | Action on a match: block (default), redact (replace each match with [REDACTED:&lt;type&gt;]; built-in checks but size), or flag (only record it). One of `block`, `redact`, `flag`. |
| `spec.guardrails.input[].agent` | string | Agent is a guard: an Agent of the namespace whose interface answers {"allow": bool, "reason": string} for the JSON value it gets as input. It must allow this agent as a caller. A guard that does not answer counts as a block. Its calls are not charged to the run's budget. At most 253. |
| `spec.guardrails.input[].cel` | string | CEL is a rule on the JSON value, named self, that must be true, such as "self.refund.amount &lt;= 500". A rule that cannot be evaluated, for example on a missing field, fails. At most 2048. |
| `spec.guardrails.input[].check` | string | Check is a built-in check of every string in the JSON: secrets (private keys, cloud, Git host, and model provider tokens, JWTs), pii (see types), size, or denylist. One of `secrets`, `pii`, `size`, `denylist`. |
| `spec.guardrails.input[].interface` | string | Interface of the guard agent. Default: check. |
| `spec.guardrails.input[].maxBytes` | integer | MaxBytes bounds the whole JSON value (size check). Minimum 1. |
| `spec.guardrails.input[].maxLength` | integer | MaxLength bounds every string, in characters (size check). Minimum 1. |
| `spec.guardrails.input[].patterns` | list of string | Patterns the denylist check matches, as RE2 regular expressions. At most 64. |
| `spec.guardrails.input[].types` | list of string | Types limits the pii check: email, phone, iban, card, ip. Default: all. |
| `spec.guardrails.input[].version` | string | Version of the guard agent's interface. Default: v1. |
| `spec.guardrails.input[].words` | list of string | Words the denylist check matches as whole words, ignoring case. At most 256. |
| `spec.guardrails.output` | list of object | Output guardrails run after output schema validation; a block answers OutputBlocked (502). At most 16. |
| `spec.guardrails.output[].action` | string | Action on a match: block (default), redact (replace each match with [REDACTED:&lt;type&gt;]; built-in checks but size), or flag (only record it). One of `block`, `redact`, `flag`. |
| `spec.guardrails.output[].agent` | string | Agent is a guard: an Agent of the namespace whose interface answers {"allow": bool, "reason": string} for the JSON value it gets as input. It must allow this agent as a caller. A guard that does not answer counts as a block. Its calls are not charged to the run's budget. At most 253. |
| `spec.guardrails.output[].cel` | string | CEL is a rule on the JSON value, named self, that must be true, such as "self.refund.amount &lt;= 500". A rule that cannot be evaluated, for example on a missing field, fails. At most 2048. |
| `spec.guardrails.output[].check` | string | Check is a built-in check of every string in the JSON: secrets (private keys, cloud, Git host, and model provider tokens, JWTs), pii (see types), size, or denylist. One of `secrets`, `pii`, `size`, `denylist`. |
| `spec.guardrails.output[].interface` | string | Interface of the guard agent. Default: check. |
| `spec.guardrails.output[].maxBytes` | integer | MaxBytes bounds the whole JSON value (size check). Minimum 1. |
| `spec.guardrails.output[].maxLength` | integer | MaxLength bounds every string, in characters (size check). Minimum 1. |
| `spec.guardrails.output[].patterns` | list of string | Patterns the denylist check matches, as RE2 regular expressions. At most 64. |
| `spec.guardrails.output[].types` | list of string | Types limits the pii check: email, phone, iban, card, ip. Default: all. |
| `spec.guardrails.output[].version` | string | Version of the guard agent's interface. Default: v1. |
| `spec.guardrails.output[].words` | list of string | Words the denylist check matches as whole words, ignoring case. At most 256. |
| `spec.guardrails.toolResults` | list of object | ToolResults guardrails run on every tool and peer result before the runner sees it, where prompt injection enters; a block answers the runner with a GuardrailViolation tool error. At most 16. |
| `spec.guardrails.toolResults[].action` | string | Action on a match: block (default), redact (replace each match with [REDACTED:&lt;type&gt;]; built-in checks but size), or flag (only record it). One of `block`, `redact`, `flag`. |
| `spec.guardrails.toolResults[].agent` | string | Agent is a guard: an Agent of the namespace whose interface answers {"allow": bool, "reason": string} for the JSON value it gets as input. It must allow this agent as a caller. A guard that does not answer counts as a block. Its calls are not charged to the run's budget. At most 253. |
| `spec.guardrails.toolResults[].cel` | string | CEL is a rule on the JSON value, named self, that must be true, such as "self.refund.amount &lt;= 500". A rule that cannot be evaluated, for example on a missing field, fails. At most 2048. |
| `spec.guardrails.toolResults[].check` | string | Check is a built-in check of every string in the JSON: secrets (private keys, cloud, Git host, and model provider tokens, JWTs), pii (see types), size, or denylist. One of `secrets`, `pii`, `size`, `denylist`. |
| `spec.guardrails.toolResults[].interface` | string | Interface of the guard agent. Default: check. |
| `spec.guardrails.toolResults[].maxBytes` | integer | MaxBytes bounds the whole JSON value (size check). Minimum 1. |
| `spec.guardrails.toolResults[].maxLength` | integer | MaxLength bounds every string, in characters (size check). Minimum 1. |
| `spec.guardrails.toolResults[].patterns` | list of string | Patterns the denylist check matches, as RE2 regular expressions. At most 64. |
| `spec.guardrails.toolResults[].types` | list of string | Types limits the pii check: email, phone, iban, card, ip. Default: all. |
| `spec.guardrails.toolResults[].version` | string | Version of the guard agent's interface. Default: v1. |
| `spec.guardrails.toolResults[].words` | list of string | Words the denylist check matches as whole words, ignoring case. At most 256. |
| `spec.limits` | object | Limits are ceilings on each Agent's limits. Several matching policies give the lowest. |
| `spec.limits.budget` | object | Budget ceilings; an Agent value above one is a violation, an unset one becomes the ceiling. |
| `spec.limits.budget.maxAgentInvocations` | integer | MaxAgentInvocations is the most peer agent calls the whole call tree below this agent may make. Minimum 1. |
| `spec.limits.budget.maxCost` | string | MaxCost is the most one call may cost across its call tree, in the cluster's currency, such as "0.50". The gate estimates each model answer's cost from the prices on the ModelProvider, or takes the cost a model gateway reports. |
| `spec.limits.budget.maxDelegationDepth` | integer | MaxDelegationDepth is how many levels of peer agent calls may follow below this agent; 0 allows none. Maximum 32. Minimum 0. |
| `spec.limits.budget.maxDuration` | string | MaxDuration is the call's deadline. Default 60s. |
| `spec.limits.budget.maxModelCalls` | integer | MaxModelCalls is the most model calls one call may make. Minimum 1. |
| `spec.limits.budget.maxTokens` | integer | MaxTokens is the most tokens one call may use. Minimum 1. |
| `spec.limits.budget.maxToolCalls` | integer | MaxToolCalls is the most tool calls one call may make; the gate counts them. Minimum 1. |
| `spec.limits.enforcement` | string | Enforcement says what a violated rule does. Required. One of `Hard`, `Soft`. |
| `spec.limits.maxArtifactBytes` | integer or string | MaxArtifactBytes is the ceiling on limits.maxArtifactBytes, the default 100Mi included. |
| `spec.memory` | object | Memory caps how long the memories the agents use keep records. |
| `spec.memory.enforcement` | string | Enforcement says what a violated rule does. Required. One of `Hard`, `Soft`. |
| `spec.memory.maxRecords` | integer | MaxRecords is the highest maxRecords a used memory may have; a memory without maxRecords violates it. The gate keeps no memory fuller than this, whatever the AgentMemory says. Minimum 1. |
| `spec.memory.maxRetention` | string | MaxRetention is the longest retention.ttl a used memory may have. |
| `spec.models` | object | Models allowed to the Agents. Several matching policies allow what all of them allow. |
| `spec.models.allowed` | list of object | Allowed models: a ModelProvider of the namespace, and optionally one model name of it. Absent allows every model. At most 64. At least 1. |
| `spec.models.allowed[].name` | string | Name of the model; empty allows every model of the provider. At most 256. |
| `spec.models.allowed[].provider` | string | Provider is a ModelProvider's name. Required. At most 253. |
| `spec.models.enforcement` | string | Enforcement says what a violated rule does. Required. One of `Hard`, `Soft`. |
| `spec.models.serverTools` | list of string | ServerTools are the provider-run tools an Agent may list in model.serverTools; absent or empty allows none. At most 16. |
| `spec.runtime` | object | Runtime requires the Agents to run under one of these RuntimeClasses, such as a sandbox. |
| `spec.runtime.enforcement` | string | Enforcement says what a violated rule does. Required. One of `Hard`, `Soft`. |
| `spec.runtime.runtimeClassNames` | list of string | RuntimeClassNames the Agents may run under. Required. At most 16. At least 1. |
| `spec.sessions` | object | Sessions bounds the session settings of the Agents' interfaces. |
| `spec.sessions.enforcement` | string | Enforcement says what a violated rule does. Required. One of `Hard`, `Soft`. |
| `spec.sessions.maxTtl` | string | MaxTTL is the longest session ttl an interface may set. Required. |
| `status` | object | AgentPolicyStatus reports the Agents the policy covers. |
| `status.matchedAgents` | integer | MatchedAgents is how many Agents the policy covers. |
| `status.observedGeneration` | integer | ObservedGeneration is the generation the status describes. |
| `status.violations` | list of object | Violations of this policy by the Agents it covers. |
| `status.violations[].agent` | string | Agent that violates the rule. Required. |
| `status.violations[].enforcement` | string | Enforcement of the rule. Required. One of `Hard`, `Soft`. |
| `status.violations[].field` | string | Field of the Agent, such as spec.model. Required. |
| `status.violations[].rule` | string | Rule is the violated rule's field of the policy spec, such as models, limits, or egress. Required. |
