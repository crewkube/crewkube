<!-- Generated from the Agent CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | AgentSpec declares one agent. Defaults are applied in the operator's effective configuration, never written back into the spec, so GitOps tools see no drift. |
| `spec.applicationRef` | object | ApplicationRef makes the Agent a member of an Application in its namespace. Optional and mutable; the Application only reports, it never changes the Agent. |
| `spec.applicationRef.name` | string | Required. At most 253. |
| `spec.callers` | list of object | Callers are the allowed callers of the default interface. Refused together with interfaces. At most 64. |
| `spec.callers[].agent` | string | Agent of the agent's namespace; it calls with its own ServiceAccount. At most 253. |
| `spec.callers[].agentSelector` | object | AgentSelector allows every Agent of the namespace with these labels; empty allows every Agent. One guard agent can so serve all the Agents a policy covers. |
| `spec.callers[].agentSelector.matchExpressions` | list of object | matchExpressions is a list of label selector requirements. The requirements are ANDed. |
| `spec.callers[].agentSelector.matchExpressions[].key` | string | key is the label key that the selector applies to. Required. |
| `spec.callers[].agentSelector.matchExpressions[].operator` | string | operator represents a key's relationship to a set of values. Valid operators are In, NotIn, Exists and DoesNotExist. Required. |
| `spec.callers[].agentSelector.matchExpressions[].values` | list of string | values is an array of string values. If the operator is In or NotIn, the values array must be non-empty. If the operator is Exists or DoesNotExist, the values array must be empty. This array is replaced during a strategic merge patch. |
| `spec.callers[].agentSelector.matchLabels` | map of string | matchLabels is a map of {key,value} pairs. A single {key,value} in the matchLabels map is equivalent to an element of matchExpressions, whose key field is "key", the operator is "In", and the values array contains only "value". The requirements are ANDed. |
| `spec.callers[].assertsUser` | boolean | AssertsUser trusts the caller to send a user context; from any other caller, a call with one is refused. |
| `spec.callers[].flow` | string | Flow of the agent's namespace; its steps call with the Flow's ServiceAccount, flow-&lt;name&gt;. At most 58. |
| `spec.callers[].issuer` | object | Issuer admits callers outside the cluster with an OAuth bearer token of an issuer the cluster trusts (Helm value userIssuers, by name), issued for the audience crewkube.com/&lt;namespace&gt;/&lt;agent&gt;. The token's user is the caller and a verified user context. |
| `spec.callers[].issuer.groups` | list of string | Groups admits only users in one of these groups (the issuer's groupsClaim). Default: every user. At most 32. |
| `spec.callers[].issuer.name` | string | Name of the issuer in the Helm value userIssuers. Required. |
| `spec.callers[].serviceAccount` | string | ServiceAccount of the agent's namespace. At most 253. |
| `spec.callers[].trigger` | string | Trigger is an AgentTrigger of the agent's namespace; it calls with its own ServiceAccount. At most 52. |
| `spec.instructions` | string | Instructions is the system prompt handed to the runner. Required. At most 65536. |
| `spec.interfaces` | list of object | Interfaces are the agent's inbound operations. Without interfaces, the agent has the default interface ask/v1: input {prompt: string}, output {text: string}. At most 32. |
| `spec.interfaces[].allowedCallers` | list of object | AllowedCallers may call this interface. Without callers, nobody can. At most 64. |
| `spec.interfaces[].allowedCallers[].agent` | string | Agent of the agent's namespace; it calls with its own ServiceAccount. At most 253. |
| `spec.interfaces[].allowedCallers[].agentSelector` | object | AgentSelector allows every Agent of the namespace with these labels; empty allows every Agent. One guard agent can so serve all the Agents a policy covers. |
| `spec.interfaces[].allowedCallers[].agentSelector.matchExpressions` | list of object | matchExpressions is a list of label selector requirements. The requirements are ANDed. |
| `spec.interfaces[].allowedCallers[].agentSelector.matchExpressions[].key` | string | key is the label key that the selector applies to. Required. |
| `spec.interfaces[].allowedCallers[].agentSelector.matchExpressions[].operator` | string | operator represents a key's relationship to a set of values. Valid operators are In, NotIn, Exists and DoesNotExist. Required. |
| `spec.interfaces[].allowedCallers[].agentSelector.matchExpressions[].values` | list of string | values is an array of string values. If the operator is In or NotIn, the values array must be non-empty. If the operator is Exists or DoesNotExist, the values array must be empty. This array is replaced during a strategic merge patch. |
| `spec.interfaces[].allowedCallers[].agentSelector.matchLabels` | map of string | matchLabels is a map of {key,value} pairs. A single {key,value} in the matchLabels map is equivalent to an element of matchExpressions, whose key field is "key", the operator is "In", and the values array contains only "value". The requirements are ANDed. |
| `spec.interfaces[].allowedCallers[].assertsUser` | boolean | AssertsUser trusts the caller to send a user context; from any other caller, a call with one is refused. |
| `spec.interfaces[].allowedCallers[].flow` | string | Flow of the agent's namespace; its steps call with the Flow's ServiceAccount, flow-&lt;name&gt;. At most 58. |
| `spec.interfaces[].allowedCallers[].issuer` | object | Issuer admits callers outside the cluster with an OAuth bearer token of an issuer the cluster trusts (Helm value userIssuers, by name), issued for the audience crewkube.com/&lt;namespace&gt;/&lt;agent&gt;. The token's user is the caller and a verified user context. |
| `spec.interfaces[].allowedCallers[].issuer.groups` | list of string | Groups admits only users in one of these groups (the issuer's groupsClaim). Default: every user. At most 32. |
| `spec.interfaces[].allowedCallers[].issuer.name` | string | Name of the issuer in the Helm value userIssuers. Required. |
| `spec.interfaces[].allowedCallers[].serviceAccount` | string | ServiceAccount of the agent's namespace. At most 253. |
| `spec.interfaces[].allowedCallers[].trigger` | string | Trigger is an AgentTrigger of the agent's namespace; it calls with its own ServiceAccount. At most 52. |
| `spec.interfaces[].contract` | string | Contract names an InterfaceContract of the namespace; its version named like this interface's gives the description and schemas. Not with inputSchema, outputSchema, decision, or description. At most 253. |
| `spec.interfaces[].decision` | object | Decision makes the interface answer with one option from a fixed set; the operator generates the output schema. Not with outputSchema. |
| `spec.interfaces[].decision.examples` | list of object | Examples of inputs and their decisions, given to the model. At most 20. |
| `spec.interfaces[].decision.examples[].decision` | string | Required. |
| `spec.interfaces[].decision.examples[].input` | any | Required. |
| `spec.interfaces[].decision.minConfidence` | number | MinConfidence is the lowest confidence (the probability of the chosen option, from the model's token probabilities) a decision may have; below it, or without a confidence, the decision is whenUnsure with unsure true. Needs a provider with token probabilities (ConfidenceUnsupported). Maximum 1. Minimum 0. |
| `spec.interfaces[].decision.options` | map of string | Options maps each option's name to its description. Adding or renaming an option needs a new version. Required. |
| `spec.interfaces[].decision.reason` | boolean | Reason adds a short reason to the output. |
| `spec.interfaces[].decision.whenUnsure` | string | WhenUnsure is the option an unsure decision gets. Required with minConfidence. |
| `spec.interfaces[].description` | string | Description says what the interface does; discovery and OpenAPI show it. At most 1024. |
| `spec.interfaces[].guardrails` | object | Guardrails check the input before the runner sees it and the output before the caller does. The gate enforces them, for every runner. |
| `spec.interfaces[].guardrails.input` | list of object | Input guardrails run after input schema validation; a block answers GuardrailViolation (422). At most 16. |
| `spec.interfaces[].guardrails.input[].action` | string | Action on a match: block (default), redact (replace each match with [REDACTED:&lt;type&gt;]; built-in checks but size), or flag (only record it). One of `block`, `redact`, `flag`. |
| `spec.interfaces[].guardrails.input[].agent` | string | Agent is a guard: an Agent of the namespace whose interface answers {"allow": bool, "reason": string} for the JSON value it gets as input. It must allow this agent as a caller. A guard that does not answer counts as a block. Its calls are not charged to the run's budget. At most 253. |
| `spec.interfaces[].guardrails.input[].cel` | string | CEL is a rule on the JSON value, named self, that must be true, such as "self.refund.amount &lt;= 500". A rule that cannot be evaluated, for example on a missing field, fails. At most 2048. |
| `spec.interfaces[].guardrails.input[].check` | string | Check is a built-in check of every string in the JSON: secrets (private keys, cloud, Git host, and model provider tokens, JWTs), pii (see types), size, or denylist. One of `secrets`, `pii`, `size`, `denylist`. |
| `spec.interfaces[].guardrails.input[].interface` | string | Interface of the guard agent. Default: check. |
| `spec.interfaces[].guardrails.input[].maxBytes` | integer | MaxBytes bounds the whole JSON value (size check). Minimum 1. |
| `spec.interfaces[].guardrails.input[].maxLength` | integer | MaxLength bounds every string, in characters (size check). Minimum 1. |
| `spec.interfaces[].guardrails.input[].patterns` | list of string | Patterns the denylist check matches, as RE2 regular expressions. At most 64. |
| `spec.interfaces[].guardrails.input[].types` | list of string | Types limits the pii check: email, phone, iban, card, ip. Default: all. |
| `spec.interfaces[].guardrails.input[].version` | string | Version of the guard agent's interface. Default: v1. |
| `spec.interfaces[].guardrails.input[].words` | list of string | Words the denylist check matches as whole words, ignoring case. At most 256. |
| `spec.interfaces[].guardrails.output` | list of object | Output guardrails run after output schema validation; a block answers OutputBlocked (502). At most 16. |
| `spec.interfaces[].guardrails.output[].action` | string | Action on a match: block (default), redact (replace each match with [REDACTED:&lt;type&gt;]; built-in checks but size), or flag (only record it). One of `block`, `redact`, `flag`. |
| `spec.interfaces[].guardrails.output[].agent` | string | Agent is a guard: an Agent of the namespace whose interface answers {"allow": bool, "reason": string} for the JSON value it gets as input. It must allow this agent as a caller. A guard that does not answer counts as a block. Its calls are not charged to the run's budget. At most 253. |
| `spec.interfaces[].guardrails.output[].cel` | string | CEL is a rule on the JSON value, named self, that must be true, such as "self.refund.amount &lt;= 500". A rule that cannot be evaluated, for example on a missing field, fails. At most 2048. |
| `spec.interfaces[].guardrails.output[].check` | string | Check is a built-in check of every string in the JSON: secrets (private keys, cloud, Git host, and model provider tokens, JWTs), pii (see types), size, or denylist. One of `secrets`, `pii`, `size`, `denylist`. |
| `spec.interfaces[].guardrails.output[].interface` | string | Interface of the guard agent. Default: check. |
| `spec.interfaces[].guardrails.output[].maxBytes` | integer | MaxBytes bounds the whole JSON value (size check). Minimum 1. |
| `spec.interfaces[].guardrails.output[].maxLength` | integer | MaxLength bounds every string, in characters (size check). Minimum 1. |
| `spec.interfaces[].guardrails.output[].patterns` | list of string | Patterns the denylist check matches, as RE2 regular expressions. At most 64. |
| `spec.interfaces[].guardrails.output[].types` | list of string | Types limits the pii check: email, phone, iban, card, ip. Default: all. |
| `spec.interfaces[].guardrails.output[].version` | string | Version of the guard agent's interface. Default: v1. |
| `spec.interfaces[].guardrails.output[].words` | list of string | Words the denylist check matches as whole words, ignoring case. At most 256. |
| `spec.interfaces[].guardrails.toolResults` | list of object | ToolResults guardrails run on every tool and peer result before the runner sees it, where prompt injection enters; a block answers the runner with a GuardrailViolation tool error. At most 16. |
| `spec.interfaces[].guardrails.toolResults[].action` | string | Action on a match: block (default), redact (replace each match with [REDACTED:&lt;type&gt;]; built-in checks but size), or flag (only record it). One of `block`, `redact`, `flag`. |
| `spec.interfaces[].guardrails.toolResults[].agent` | string | Agent is a guard: an Agent of the namespace whose interface answers {"allow": bool, "reason": string} for the JSON value it gets as input. It must allow this agent as a caller. A guard that does not answer counts as a block. Its calls are not charged to the run's budget. At most 253. |
| `spec.interfaces[].guardrails.toolResults[].cel` | string | CEL is a rule on the JSON value, named self, that must be true, such as "self.refund.amount &lt;= 500". A rule that cannot be evaluated, for example on a missing field, fails. At most 2048. |
| `spec.interfaces[].guardrails.toolResults[].check` | string | Check is a built-in check of every string in the JSON: secrets (private keys, cloud, Git host, and model provider tokens, JWTs), pii (see types), size, or denylist. One of `secrets`, `pii`, `size`, `denylist`. |
| `spec.interfaces[].guardrails.toolResults[].interface` | string | Interface of the guard agent. Default: check. |
| `spec.interfaces[].guardrails.toolResults[].maxBytes` | integer | MaxBytes bounds the whole JSON value (size check). Minimum 1. |
| `spec.interfaces[].guardrails.toolResults[].maxLength` | integer | MaxLength bounds every string, in characters (size check). Minimum 1. |
| `spec.interfaces[].guardrails.toolResults[].patterns` | list of string | Patterns the denylist check matches, as RE2 regular expressions. At most 64. |
| `spec.interfaces[].guardrails.toolResults[].types` | list of string | Types limits the pii check: email, phone, iban, card, ip. Default: all. |
| `spec.interfaces[].guardrails.toolResults[].version` | string | Version of the guard agent's interface. Default: v1. |
| `spec.interfaces[].guardrails.toolResults[].words` | list of string | Words the denylist check matches as whole words, ignoring case. At most 256. |
| `spec.interfaces[].inputSchema` | object | InputSchema is the JSON Schema 2020-12 of the request body. Required without contract. |
| `spec.interfaces[].instructions` | string | Instructions are added to the agent's instructions for this interface. At most 16384. |
| `spec.interfaces[].name` | string | Name of the interface, part of its route /v1/interfaces/{name}/{version}. Required. |
| `spec.interfaces[].outputSchema` | object | OutputSchema is the JSON Schema 2020-12 of the response body. Not with decision. |
| `spec.interfaces[].requireUserContext` | boolean | RequireUserContext rejects calls without a user context (Crewkube-User) with UserContextRequired. |
| `spec.interfaces[].requireVerifiedUser` | boolean | RequireVerifiedUser rejects calls without a user token (Crewkube-User-Token) that the gate verified against an issuer the cluster trusts, with UserContextRequired. |
| `spec.interfaces[].session` | object | Session makes the interface conversational: the gate keeps each session's turns in the namespace's StateStore serving sessions and gives the runner the earlier turns with every new one. |
| `spec.interfaces[].session.maxHistoryTokens` | integer | MaxHistoryTokens bounds the history sent with a turn, estimated at four bytes a token; the oldest turns are left out first. Default: no bound beyond maxTurns. Minimum 1. |
| `spec.interfaces[].session.maxTurns` | integer | MaxTurns is how many turns the history keeps; older ones drop out. Default 50. Maximum 1000. Minimum 1. |
| `spec.interfaces[].session.owner` | string | Owner is user (default) or caller. One of `user`, `caller`. |
| `spec.interfaces[].session.stateSchema` | object | StateSchema is the JSON Schema of state the agent carries from turn to turn, at most 8 KiB; the caller never sees it in responses. |
| `spec.interfaces[].session.ttl` | string | TTL is how long a session lives after its last turn. Default 24h. |
| `spec.interfaces[].version` | string | Version of the interface, such as v1. Required. |
| `spec.knowledge` | list of object | Knowledge names the AgentKnowledges of the namespace the agent searches. The gate serves each as the tool &lt;name&gt;_search; agents never write knowledge. At most 8. |
| `spec.knowledge[].name` | string | Name of an AgentKnowledge in the agent's namespace; its search tool is named after it, and no memory of the agent may have the same name. Required. |
| `spec.limits` | object | Limits are the agent's own limits. Default: 60 s per call, 4 calls at once per replica. |
| `spec.limits.budget` | object | Budget bounds one call. |
| `spec.limits.budget.maxAgentInvocations` | integer | MaxAgentInvocations is the most peer agent calls the whole call tree below this agent may make. Minimum 1. |
| `spec.limits.budget.maxCost` | string | MaxCost is the most one call may cost across its call tree, in the cluster's currency, such as "0.50". The gate estimates each model answer's cost from the prices on the ModelProvider, or takes the cost a model gateway reports. |
| `spec.limits.budget.maxDelegationDepth` | integer | MaxDelegationDepth is how many levels of peer agent calls may follow below this agent; 0 allows none. Maximum 32. Minimum 0. |
| `spec.limits.budget.maxDuration` | string | MaxDuration is the call's deadline. Default 60s. |
| `spec.limits.budget.maxModelCalls` | integer | MaxModelCalls is the most model calls one call may make. Minimum 1. |
| `spec.limits.budget.maxTokens` | integer | MaxTokens is the most tokens one call may use. Minimum 1. |
| `spec.limits.budget.maxToolCalls` | integer | MaxToolCalls is the most tool calls one call may make; the gate counts them. Minimum 1. |
| `spec.limits.concurrency` | integer | Concurrency is the number of calls one replica serves at once. Default 4. Maximum 1024. Minimum 1. |
| `spec.limits.maxArtifactBytes` | integer or string | MaxArtifactBytes bounds one artifact the runner writes. Default 100Mi. |
| `spec.memory` | list of object | Memory names the AgentMemories of the namespace the agent uses. The gate serves each as the tools &lt;name&gt;_search, and with readWrite also &lt;name&gt;_save and &lt;name&gt;_forget. The effective mode is the lower of this one and the memory's access for the agent. At most 8. |
| `spec.memory[].mode` | string | Mode is read (default) or readWrite. One of `read`, `readWrite`. Default `read`. |
| `spec.memory[].name` | string | Name of an AgentMemory in the agent's namespace; its tools are named after it. Required. |
| `spec.model` | object | Model names a ModelProvider of the agent's namespace and the model to use. Optional with a profile that sets one. |
| `spec.model.name` | string | Name is the model's name at the provider, for example qwen3:0.6b or gpt-5. Required. At most 256. |
| `spec.model.provider` | string | Provider is the name of a ModelProvider in the agent's namespace. Required. At most 253. |
| `spec.model.serverTools` | list of string | ServerTools are the tools the provider runs itself that the agent's model requests may carry, such as web_search or code_execution: the tool type without its version date, mcp for an MCP connector in the request. The gate refuses every other one with ServerToolNotAllowed. They reach the internet for the agent, past the egress boundary and the gate's tool checks. At most 16. |
| `spec.profile` | string | Profile names an AgentProfile of the agent's namespace whose model, runner, limits, and workload are the agent's defaults; the agent's own values win, field by field. At most 253. |
| `spec.runner` | object | Runner sets a custom runner image. Default: the built-in runner nano. |
| `spec.runner.image` | string | Image of the runner, in place of the built-in runner nano. Required. At most 512. |
| `spec.skills` | list of object | Skills the agent may load, by Skill name in the agent's namespace. At most 32. |
| `spec.skills[].ignoreScripts` | boolean | IgnoreScripts loads only the instructions and files of a skill with scripts, for runners that cannot execute code, such as the built-in runner. |
| `spec.skills[].name` | string | Name of a Skill in the agent's namespace. Required. At most 64. |
| `spec.toolSearch` | object | ToolSearch, for an agent that declares more tools than its threshold, shows the model only the pinned tools and two tools the gate serves: tools_search finds declared tools by their names and descriptions, tools_call calls one. Nothing undeclared becomes reachable. |
| `spec.toolSearch.pinned` | list of string | Pinned names declared tools the model always sees, such as the most frequent ones. At most 16. |
| `spec.toolSearch.threshold` | integer | Threshold is the number of declared tools up to which the model sees them all. Required. Maximum 64. Minimum 1. |
| `spec.tools` | list of object | Tools are the outbound operations the agent's model may call, each bound to one target. At most 64. |
| `spec.tools[].approval` | object | Approval holds each call of the tool until an approver approves it (async runs only). |
| `spec.tools[].approval.approvers` | list of object | Approvers may approve or reject a waiting call, in the form of allowedCallers. They see the call's arguments, which are user data. Required. At most 16. At least 1. |
| `spec.tools[].approval.approvers[].agent` | string | Agent of the agent's namespace; it calls with its own ServiceAccount. At most 253. |
| `spec.tools[].approval.approvers[].agentSelector` | object | AgentSelector allows every Agent of the namespace with these labels; empty allows every Agent. One guard agent can so serve all the Agents a policy covers. |
| `spec.tools[].approval.approvers[].agentSelector.matchExpressions` | list of object | matchExpressions is a list of label selector requirements. The requirements are ANDed. |
| `spec.tools[].approval.approvers[].agentSelector.matchExpressions[].key` | string | key is the label key that the selector applies to. Required. |
| `spec.tools[].approval.approvers[].agentSelector.matchExpressions[].operator` | string | operator represents a key's relationship to a set of values. Valid operators are In, NotIn, Exists and DoesNotExist. Required. |
| `spec.tools[].approval.approvers[].agentSelector.matchExpressions[].values` | list of string | values is an array of string values. If the operator is In or NotIn, the values array must be non-empty. If the operator is Exists or DoesNotExist, the values array must be empty. This array is replaced during a strategic merge patch. |
| `spec.tools[].approval.approvers[].agentSelector.matchLabels` | map of string | matchLabels is a map of {key,value} pairs. A single {key,value} in the matchLabels map is equivalent to an element of matchExpressions, whose key field is "key", the operator is "In", and the values array contains only "value". The requirements are ANDed. |
| `spec.tools[].approval.approvers[].assertsUser` | boolean | AssertsUser trusts the caller to send a user context; from any other caller, a call with one is refused. |
| `spec.tools[].approval.approvers[].flow` | string | Flow of the agent's namespace; its steps call with the Flow's ServiceAccount, flow-&lt;name&gt;. At most 58. |
| `spec.tools[].approval.approvers[].issuer` | object | Issuer admits callers outside the cluster with an OAuth bearer token of an issuer the cluster trusts (Helm value userIssuers, by name), issued for the audience crewkube.com/&lt;namespace&gt;/&lt;agent&gt;. The token's user is the caller and a verified user context. |
| `spec.tools[].approval.approvers[].issuer.groups` | list of string | Groups admits only users in one of these groups (the issuer's groupsClaim). Default: every user. At most 32. |
| `spec.tools[].approval.approvers[].issuer.name` | string | Name of the issuer in the Helm value userIssuers. Required. |
| `spec.tools[].approval.approvers[].serviceAccount` | string | ServiceAccount of the agent's namespace. At most 253. |
| `spec.tools[].approval.approvers[].trigger` | string | Trigger is an AgentTrigger of the agent's namespace; it calls with its own ServiceAccount. At most 52. |
| `spec.tools[].approval.timeout` | string | Timeout is how long a call waits; a call not answered by then is rejected. Default and maximum: the run's remaining deadline. |
| `spec.tools[].budgetShare` | integer | BudgetShare is the percent of the remaining budget a call to this peer agent gets. Without it, each call gets an equal share of what remains among the calls in flight and the caller. Maximum 100. Minimum 1. |
| `spec.tools[].description` | string | Description tells the model what the tool does and when to use it. Required. At most 1024. |
| `spec.tools[].name` | string | Name the model calls the tool by. Required. |
| `spec.tools[].target` | object | Target is what the gate calls. Required. |
| `spec.tools[].target.agent` | object | Agent is an interface of another Agent of the namespace. Its input schema is the tool's. The peer must list this agent in the interface's allowedCallers. |
| `spec.tools[].target.agent.interface` | string | Interface of the Agent. Default ask, the default interface. |
| `spec.tools[].target.agent.name` | string | Name of the Agent. Required. At most 253. |
| `spec.tools[].target.agent.version` | string | Version of the interface. Default v1. |
| `spec.tools[].target.service` | object | Service is one HTTP operation of a Service of the namespace; the arguments are its JSON body. |
| `spec.tools[].target.service.contract` | object | Contract names an InterfaceContract version the operation implements; it gives the input and output schemas. Not with inputSchema or outputSchema. |
| `spec.tools[].target.service.contract.name` | string | Required. At most 253. |
| `spec.tools[].target.service.contract.version` | string | Required. |
| `spec.tools[].target.service.inputSchema` | object | InputSchema is the JSON Schema 2020-12 of the tool's arguments, the request body. Required without contract. |
| `spec.tools[].target.service.method` | string | Method of the operation. Default POST. With GET the arguments are the query string, one parameter per property (strings, numbers, booleans, or arrays of those), and there is no body. One of `GET`, `POST`, `PUT`, `PATCH`. |
| `spec.tools[].target.service.outputSchema` | object | OutputSchema is the JSON Schema 2020-12 the response must match; a response that does not is a failed call. |
| `spec.tools[].target.service.path` | string | Path of the operation, such as /orders/lookup. Required. At most 1024. |
| `spec.tools[].target.service.serviceRef` | object | ServiceRef names the Service and its port. Required. |
| `spec.tools[].target.service.serviceRef.name` | string | Required. At most 63. |
| `spec.tools[].target.service.serviceRef.port` | integer or string | Port is the Service port's number or name. Required. |
| `spec.tools[].target.toolProvider` | object | ToolProvider is one tool of a ToolProvider of the namespace. The model sees the description from this Agent, never the server's. |
| `spec.tools[].target.toolProvider.inputSchema` | object | InputSchema pins the tool's input schema: the gate refuses calls while the server's differs. |
| `spec.tools[].target.toolProvider.name` | string | Name of the ToolProvider. Required. At most 253. |
| `spec.tools[].target.toolProvider.outputSchema` | object | OutputSchema is what the tool's results must match. |
| `spec.tools[].target.toolProvider.tool` | string | Tool is the server's tool name. Required. At most 128. |
| `spec.workload` | object | Workload sets replicas and compute resources. |
| `spec.workload.mode` | string | Mode is Deployment (default); OnDemand: scaled to zero by KEDA and its HTTP add-on, which hold a call while the first Pod starts, and queued asynchronous runs start it too (needs KEDA installed); or Job: each asynchronous run gets a Job of its own with the gate and the runner, at most limits.concurrency at a time, deleted an hour after it ended; gates without a runner (replicas) accept the runs and answer synchronous calls 405 SyncNotSupported. One of `Deployment`, `OnDemand`, `Job`. |
| `spec.workload.onDemand` | object | OnDemand settings, for mode OnDemand. |
| `spec.workload.onDemand.idleTimeout` | string | IdleTimeout after the last call or run before the agent scales to zero. Default 5m. |
| `spec.workload.onDemand.maxReplicas` | integer | MaxReplicas KEDA may start. Default 10. Maximum 100. Minimum 1. |
| `spec.workload.replicas` | integer | Replicas of the agent. Unset, the agent starts with one replica and the operator leaves the count to a HorizontalPodAutoscaler (or kubectl scale) on its Deployment. In mode Job, the replicas that accept runs. Maximum 100. Minimum 0. |
| `spec.workload.resources` | object | Resources of the gate and the runner containers. |
| `spec.workload.resources.gate` | object | ResourceRequirements describes the compute resource requirements. |
| `spec.workload.resources.gate.claims` | list of object | Claims lists the names of resources, defined in spec.resourceClaims, that are used by this container. This field depends on the DynamicResourceAllocation feature gate. This field is immutable. It can only be set for containers. |
| `spec.workload.resources.gate.claims[].name` | string | Name must match the name of one entry in pod.spec.resourceClaims of the Pod where this field is used. It makes that resource available inside a container. Required. |
| `spec.workload.resources.gate.claims[].request` | string | Request is the name chosen for a request in the referenced claim. If empty, everything from the claim is made available, otherwise only the result of this request. |
| `spec.workload.resources.gate.limits` | map of integer or string | Limits describes the maximum amount of compute resources allowed. More info: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/ |
| `spec.workload.resources.gate.requests` | map of integer or string | Requests describes the minimum amount of compute resources required. If Requests is omitted for a container, it defaults to Limits if that is explicitly specified, otherwise to an implementation-defined value. Requests cannot exceed Limits. More info: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/ |
| `spec.workload.resources.runner` | object | ResourceRequirements describes the compute resource requirements. |
| `spec.workload.resources.runner.claims` | list of object | Claims lists the names of resources, defined in spec.resourceClaims, that are used by this container. This field depends on the DynamicResourceAllocation feature gate. This field is immutable. It can only be set for containers. |
| `spec.workload.resources.runner.claims[].name` | string | Name must match the name of one entry in pod.spec.resourceClaims of the Pod where this field is used. It makes that resource available inside a container. Required. |
| `spec.workload.resources.runner.claims[].request` | string | Request is the name chosen for a request in the referenced claim. If empty, everything from the claim is made available, otherwise only the result of this request. |
| `spec.workload.resources.runner.limits` | map of integer or string | Limits describes the maximum amount of compute resources allowed. More info: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/ |
| `spec.workload.resources.runner.requests` | map of integer or string | Requests describes the minimum amount of compute resources required. If Requests is omitted for a container, it defaults to Limits if that is explicitly specified, otherwise to an implementation-defined value. Requests cannot exceed Limits. More info: https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/ |
| `spec.workload.runtimeClassName` | string | RuntimeClassName runs the agent's Pods, and in mode Job its runs' Pods, under this RuntimeClass, such as a gVisor or Kata Containers sandbox the cluster provides. CrewKube installs none; an Agent naming a RuntimeClass that does not exist is not rolled out (RuntimeClassNotFound). At most 253. |
| `status` | object | AgentStatus is the observed state of an Agent. |
| `status.conditions` | list of object | Conditions: ResolvedRefs, WorkloadReady, Ready, Degraded, and PolicyCompliant when a policy covers the Agent. |
| `status.conditions[].lastTransitionTime` | string | lastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. Required. |
| `status.conditions[].message` | string | message is a human readable message indicating details about the transition. This may be an empty string. Required. At most 32768. |
| `status.conditions[].observedGeneration` | integer | observedGeneration represents the .metadata.generation that the condition was set based upon. For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. Minimum 0. |
| `status.conditions[].reason` | string | reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. Required. At most 1024. |
| `status.conditions[].status` | string | status of the condition, one of True, False, Unknown. Required. One of `True`, `False`, `Unknown`. |
| `status.conditions[].type` | string | type of condition in CamelCase or in foo.example.com/CamelCase. Required. At most 316. |
| `status.configDigest` | string | ConfigDigest identifies the effective configuration the agent runs. |
| `status.effectiveBudget` | object | EffectiveBudget is the Agent's budget with the policies' ceilings applied. |
| `status.effectiveBudget.maxAgentInvocations` | integer | MaxAgentInvocations is the most peer agent calls the whole call tree below this agent may make. Minimum 1. |
| `status.effectiveBudget.maxCost` | string | MaxCost is the most one call may cost across its call tree, in the cluster's currency, such as "0.50". The gate estimates each model answer's cost from the prices on the ModelProvider, or takes the cost a model gateway reports. |
| `status.effectiveBudget.maxDelegationDepth` | integer | MaxDelegationDepth is how many levels of peer agent calls may follow below this agent; 0 allows none. Maximum 32. Minimum 0. |
| `status.effectiveBudget.maxDuration` | string | MaxDuration is the call's deadline. Default 60s. |
| `status.effectiveBudget.maxModelCalls` | integer | MaxModelCalls is the most model calls one call may make. Minimum 1. |
| `status.effectiveBudget.maxTokens` | integer | MaxTokens is the most tokens one call may use. Minimum 1. |
| `status.effectiveBudget.maxToolCalls` | integer | MaxToolCalls is the most tool calls one call may make; the gate counts them. Minimum 1. |
| `status.endpoint` | string | Endpoint is the agent's in-cluster address. |
| `status.evaluations` | list of object | Evaluations are the AgentEvaluations of the Agent and the result of each one's last run. |
| `status.evaluations[].name` | string | Required. |
| `status.evaluations[].phase` | string | Phase of the run. One of `Running`, `Passed`, `Failed`, `Error`. |
| `status.evaluations[].revision` | integer | Revision the run evaluated. |
| `status.images` | list of object | Images are the image digests the running Pods of the current revision report, per container, so a tag that moved is visible. |
| `status.images[].container` | string | Container is the container's name. Required. |
| `status.images[].imageID` | string | ImageID is the image with its digest, as the Pod status reports it. Required. |
| `status.observedGeneration` | integer | ObservedGeneration is the generation the status describes. |
| `status.pendingDigest` | string | PendingDigest identifies a new configuration an AgentPolicy holds back until its evaluations passed on it; the agent keeps running ConfigDigest meanwhile. |
| `status.policies` | list of string | Policies are the AgentPolicies that cover the Agent. |
| `status.revision` | integer | Revision is the number of the agent revision (a ControllerRevision named &lt;agent&gt;-&lt;configDigest&gt;) the agent runs. |
