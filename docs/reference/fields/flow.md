<!-- Generated from the Flow CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | FlowSpec is a fixed set of steps, their order, and who may start a run. |
| `spec.allowedCallers` | list of object | AllowedCallers may start a run over HTTP, as for an interface. Creating a FlowRun with kubectl needs RBAC instead. At most 64. |
| `spec.allowedCallers[].agent` | string | Agent of the agent's namespace; it calls with its own ServiceAccount. At most 253. |
| `spec.allowedCallers[].agentSelector` | object | AgentSelector allows every Agent of the namespace with these labels; empty allows every Agent. One guard agent can so serve all the Agents a policy covers. |
| `spec.allowedCallers[].agentSelector.matchExpressions` | list of object | matchExpressions is a list of label selector requirements. The requirements are ANDed. |
| `spec.allowedCallers[].agentSelector.matchExpressions[].key` | string | key is the label key that the selector applies to. Required. |
| `spec.allowedCallers[].agentSelector.matchExpressions[].operator` | string | operator represents a key's relationship to a set of values. Valid operators are In, NotIn, Exists and DoesNotExist. Required. |
| `spec.allowedCallers[].agentSelector.matchExpressions[].values` | list of string | values is an array of string values. If the operator is In or NotIn, the values array must be non-empty. If the operator is Exists or DoesNotExist, the values array must be empty. This array is replaced during a strategic merge patch. |
| `spec.allowedCallers[].agentSelector.matchLabels` | map of string | matchLabels is a map of {key,value} pairs. A single {key,value} in the matchLabels map is equivalent to an element of matchExpressions, whose key field is "key", the operator is "In", and the values array contains only "value". The requirements are ANDed. |
| `spec.allowedCallers[].assertsUser` | boolean | AssertsUser trusts the caller to send a user context; from any other caller, a call with one is refused. |
| `spec.allowedCallers[].flow` | string | Flow of the agent's namespace; its steps call with the Flow's ServiceAccount, flow-&lt;name&gt;. At most 58. |
| `spec.allowedCallers[].issuer` | object | Issuer admits callers outside the cluster with an OAuth bearer token of an issuer the cluster trusts (Helm value userIssuers, by name), issued for the audience crewkube.com/&lt;namespace&gt;/&lt;agent&gt;. The token's user is the caller and a verified user context. |
| `spec.allowedCallers[].issuer.groups` | list of string | Groups admits only users in one of these groups (the issuer's groupsClaim). Default: every user. At most 32. |
| `spec.allowedCallers[].issuer.name` | string | Name of the issuer in the Helm value userIssuers. Required. |
| `spec.allowedCallers[].serviceAccount` | string | ServiceAccount of the agent's namespace. At most 253. |
| `spec.allowedCallers[].trigger` | string | Trigger is an AgentTrigger of the agent's namespace; it calls with its own ServiceAccount. At most 52. |
| `spec.engine` | string | Engine that runs the Flow. Default crewkube. One of `crewkube`, `argo`. Default `crewkube`. |
| `spec.inputSchema` | object | InputSchema is the JSON Schema 2020-12 the flow input must match. Default: any object. |
| `spec.output` | any | Output of a run: literal JSON, or values written exactly "${expr}" in CEL over flow.input and steps. Default: the output of the last step listed. |
| `spec.retention` | string | Retention is how long a finished run and its outputs are kept. Default 168h, at most 168h. |
| `spec.steps` | list of object | Steps of the Flow. Steps without a dependency between them run in parallel. Required. At most 20. At least 1. |
| `spec.steps[].approval` | object | Approval pauses the run until an approver approves or rejects the step. |
| `spec.steps[].approval.approvers` | list of object | Approvers are Kubernetes users or groups; one of them approves or rejects through the FlowRun. Required. At most 20. At least 1. |
| `spec.steps[].approval.approvers[].group` | string | At most 253. |
| `spec.steps[].approval.approvers[].user` | string | At most 253. |
| `spec.steps[].approval.timeout` | string | Timeout fails the step (ApprovalTimeout) when nobody decided in time. Default: the run's retention. |
| `spec.steps[].call` | object | Call is one target. |
| `spec.steps[].call.agent` | string | Agent called; the Flow calls it with its own ServiceAccount (allowedCallers entry flow: &lt;name&gt;). At most 63. |
| `spec.steps[].call.interface` | string | Interface name. Default ask. |
| `spec.steps[].call.method` | string | Method of the operation. Default POST. With GET the arguments are the query string, one parameter per property (strings, numbers, booleans, or arrays of those), and there is no body. One of `GET`, `POST`, `PUT`, `PATCH`. |
| `spec.steps[].call.path` | string | Path of the operation, such as /v1/incidents. At most 1024. |
| `spec.steps[].call.port` | integer or string | Port of the Service, by number or name. |
| `spec.steps[].call.service` | string | Service called: the step input is the JSON body, the JSON response its output. At most 63. |
| `spec.steps[].call.version` | string | Version of the interface. Default v1. |
| `spec.steps[].continueOnError` | boolean | ContinueOnError keeps a forEach step going when an item fails: its output is null and its error is in steps.&lt;name&gt;.errors. |
| `spec.steps[].dependsOn` | list of string | DependsOn lists steps that end before this one starts. A skipped step counts as ended. At most 20. |
| `spec.steps[].evaluate` | object | Evaluate judges each output and runs the step again with feedback until it is accepted. |
| `spec.steps[].evaluate.accept` | string | Accept is a CEL expression over evaluation (the evaluator's output, or the step's own without call). Required. At most 1024. |
| `spec.steps[].evaluate.call` | object | Call is the evaluator; without it, accept is checked over the step's own output. |
| `spec.steps[].evaluate.call.agent` | string | Agent called; the Flow calls it with its own ServiceAccount (allowedCallers entry flow: &lt;name&gt;). At most 63. |
| `spec.steps[].evaluate.call.interface` | string | Interface name. Default ask. |
| `spec.steps[].evaluate.call.method` | string | Method of the operation. Default POST. With GET the arguments are the query string, one parameter per property (strings, numbers, booleans, or arrays of those), and there is no body. One of `GET`, `POST`, `PUT`, `PATCH`. |
| `spec.steps[].evaluate.call.path` | string | Path of the operation, such as /v1/incidents. At most 1024. |
| `spec.steps[].evaluate.call.port` | integer or string | Port of the Service, by number or name. |
| `spec.steps[].evaluate.call.service` | string | Service called: the step input is the JSON body, the JSON response its output. At most 63. |
| `spec.steps[].evaluate.call.version` | string | Version of the interface. Default v1. |
| `spec.steps[].evaluate.feedback` | string | Feedback is a CEL expression over evaluation, given to the next attempt as attempt.feedback. At most 1024. |
| `spec.steps[].evaluate.input` | object | Input of the evaluator, with attempt.output the output judged. |
| `spec.steps[].evaluate.maxAttempts` | integer | MaxAttempts bounds the loop. Default 3, at most 5. Maximum 5. Minimum 1. |
| `spec.steps[].evaluate.onExhausted` | string | OnExhausted: Fail (default) or UseLast. One of `Fail`, `UseLast`. Default `Fail`. |
| `spec.steps[].forEach` | string | ForEach is a CEL expression yielding a list; the step runs once per item, with item and index in its input. steps.&lt;name&gt;.outputs holds the outputs in item order. At most 1024. |
| `spec.steps[].input` | object | Input of the call: literal JSON, or values written exactly "${expr}" in CEL over flow.input, steps, item, index, and attempt. Default {}. |
| `spec.steps[].maxItems` | integer | MaxItems bounds the forEach list; a longer list fails the step (TooManyItems). Default 20, at most 50. Maximum 50. Minimum 1. |
| `spec.steps[].maxParallel` | integer | MaxParallel is how many items run at once. Default 5. Maximum 20. Minimum 1. |
| `spec.steps[].name` | string | Name of the step; CEL reads its output as steps.&lt;name&gt;.output. Required. |
| `spec.steps[].retries` | integer | Retries of a failed call, each with its own idempotency key. Default 0: a service that does not deduplicate on the key must not be retried. Maximum 5. Minimum 0. |
| `spec.steps[].route` | object | Route calls one of several targets, chosen by a CEL expression. |
| `spec.steps[].route.cases` | map of object | Cases by value. Required. |
| `spec.steps[].route.default` | object | Default is called when no case matches; without it, an unmatched value fails the step (NoRoute). |
| `spec.steps[].route.default.agent` | string | Agent called; the Flow calls it with its own ServiceAccount (allowedCallers entry flow: &lt;name&gt;). At most 63. |
| `spec.steps[].route.default.interface` | string | Interface name. Default ask. |
| `spec.steps[].route.default.method` | string | Method of the operation. Default POST. With GET the arguments are the query string, one parameter per property (strings, numbers, booleans, or arrays of those), and there is no body. One of `GET`, `POST`, `PUT`, `PATCH`. |
| `spec.steps[].route.default.path` | string | Path of the operation, such as /v1/incidents. At most 1024. |
| `spec.steps[].route.default.port` | integer or string | Port of the Service, by number or name. |
| `spec.steps[].route.default.service` | string | Service called: the step input is the JSON body, the JSON response its output. At most 63. |
| `spec.steps[].route.default.version` | string | Version of the interface. Default v1. |
| `spec.steps[].route.on` | string | On is a CEL expression whose string value names the case. Required. At most 1024. |
| `spec.steps[].timeout` | string | Timeout of one call. Default 5m. |
| `spec.steps[].when` | string | When is a CEL expression; false skips the step. At most 1024. |
| `status` | object | FlowStatus is the observed state of a Flow. |
| `status.conditions` | list of object | Conditions: Ready once every step is valid and every target exists and admits the Flow. |
| `status.conditions[].lastTransitionTime` | string | lastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. Required. |
| `status.conditions[].message` | string | message is a human readable message indicating details about the transition. This may be an empty string. Required. At most 32768. |
| `status.conditions[].observedGeneration` | integer | observedGeneration represents the .metadata.generation that the condition was set based upon. For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. Minimum 0. |
| `status.conditions[].reason` | string | reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. Required. At most 1024. |
| `status.conditions[].status` | string | status of the condition, one of True, False, Unknown. Required. One of `True`, `False`, `Unknown`. |
| `status.conditions[].type` | string | type of condition in CamelCase or in foo.example.com/CamelCase. Required. At most 316. |
| `status.observedGeneration` | integer |  |
| `status.serviceAccount` | string | ServiceAccount the Flow calls with. |
| `status.url` | string | URL starts a run over HTTP: POST the flow input. |
