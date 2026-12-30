<!-- Generated from the AgentEvaluation CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | AgentEvaluationSpec runs a dataset of cases against one interface of one Agent and checks every answer. The cases call a candidate copy of the Agent with mocked tools, never the live Agent. |
| `spec.cases` | list of object | Cases are the dataset, inline. At most 500. |
| `spec.cases[].expect` | object | Expect holds the assertions; the answer is always checked against the output schema. |
| `spec.cases[].expect.cel` | string | CEL must be true over input, output, and run (toolCalls[]{name, input}, latency, tokens). At most 2048. |
| `spec.cases[].expect.decision` | string | Decision is the option a decision interface must answer. At most 64. |
| `spec.cases[].expect.error` | string | Error is the problem code the call must fail with, such as GuardrailViolation. At most 64. |
| `spec.cases[].expect.judge` | string | Judge is the criterion the judge must say the answer meets. At most 2048. |
| `spec.cases[].expect.output` | any | Output must be contained in the answer: objects by key, arrays and scalars equal. |
| `spec.cases[].input` | any | Input of the call. Required. |
| `spec.cases[].name` | string | Required. |
| `spec.cases[].user` | string | User is sent as the call's user context, for interfaces with requireUserContext. At most 256. |
| `spec.casesFrom` | object | CasesFrom reads more cases from a ConfigMap's key cases.yaml, a YAML list of cases. |
| `spec.casesFrom.configMapRef` | object | LocalObjectReference contains enough information to let you locate the referenced object inside the same namespace. |
| `spec.casesFrom.configMapRef.name` | string | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names Default ``. |
| `spec.casesFrom.oci` | object | OCI is a dataset artifact, one tar+gzip layer with cases.yaml at its root, pinned by digest. A pull secret's crewkube.com/usable-by annotation lists agentevaluation/&lt;name&gt;. |
| `spec.casesFrom.oci.plainHTTP` | boolean | PlainHTTP talks to the registry without TLS, as many in-cluster registries serve. |
| `spec.casesFrom.oci.pullSecretRef` | object | PullSecretRef names a Secret of type kubernetes.io/dockerconfigjson in the namespace whose crewkube.com/usable-by annotation lists the referring object, such as skill/&lt;name&gt;. |
| `spec.casesFrom.oci.pullSecretRef.name` | string | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names Default ``. |
| `spec.casesFrom.oci.reference` | string | Reference is &lt;registry&gt;/&lt;repository&gt;@sha256:&lt;digest&gt;, such as registry.skills.svc:5000/team/incident-triage@sha256:0f3a... Required. At most 512. |
| `spec.judge` | object | Judge answers judge assertions: an interface returning {pass, reason} for {criterion, input, output}. |
| `spec.judge.agent` | string | Required. At most 63. |
| `spec.judge.interface` | string | Interface name. Default ask. |
| `spec.judge.version` | string | Version of the interface. Default v1. |
| `spec.parallelism` | integer | Parallelism is how many cases are called at a time. Default 2. Maximum 16. Minimum 1. |
| `spec.repeat` | integer | Repeat runs every case this many times; a case passes only if every repetition does. Default 1. Maximum 10. Minimum 1. |
| `spec.rerun` | string | Rerun: OnRevision (default) runs again whenever the Agent's revision changes; Manual only on creation, on a spec change, or on request (annotation crewkube.com/run-requested). One of `OnRevision`, `Manual`. Default `OnRevision`. |
| `spec.target` | object | Target is the interface evaluated. Required. |
| `spec.target.agent` | string | Required. At most 63. |
| `spec.target.interface` | string | Interface name. Default ask. |
| `spec.target.version` | string | Version of the interface. Default v1. |
| `spec.thresholds` | object | Thresholds the run must meet to pass. With none, every case must pass. |
| `spec.thresholds.accuracy` | number | Accuracy is the least share of right decisions, for decision interfaces. Maximum 1. Minimum 0. |
| `spec.thresholds.maxCost` | string | MaxCost is the most all cases together may cost, in the cluster's currency. |
| `spec.thresholds.maxTokens` | integer | MaxTokens is the most model tokens all cases together may use. Minimum 1. |
| `spec.thresholds.p95Latency` | string | P95Latency is the most the 95th percentile of call latencies may be. |
| `spec.thresholds.passRate` | number | PassRate is the least share of passed cases, 0 to 1. Maximum 1. Minimum 0. |
| `spec.thresholds.schemaCompliance` | number | SchemaCompliance is the least share of answers valid against the output schema. Maximum 1. Minimum 0. |
| `spec.timeout` | string | Timeout of a whole run. Default 30m. |
| `spec.tools` | list of object | Tools are the mocked tool answers. A tool call without a mock fails the case with ToolNotMocked. At most 64. |
| `spec.tools[].name` | string | Name of the Agent's tool. Required. At most 64. |
| `spec.tools[].output` | any | Output is the tool's answer, as JSON. Required. |
| `status` | object | AgentEvaluationStatus is the result of the last run. |
| `status.cases` | object | Cases counts the cases of the last run. |
| `status.cases.failed` | integer | Required. |
| `status.cases.passed` | integer | Required. |
| `status.cases.total` | integer | Required. |
| `status.completionTime` | string |  |
| `status.conditions` | list of object | Conditions: Passed once the last run met every threshold. |
| `status.conditions[].lastTransitionTime` | string | lastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. Required. |
| `status.conditions[].message` | string | message is a human readable message indicating details about the transition. This may be an empty string. Required. At most 32768. |
| `status.conditions[].observedGeneration` | integer | observedGeneration represents the .metadata.generation that the condition was set based upon. For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. Minimum 0. |
| `status.conditions[].reason` | string | reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. Required. At most 1024. |
| `status.conditions[].status` | string | status of the condition, one of True, False, Unknown. Required. One of `True`, `False`, `Unknown`. |
| `status.conditions[].type` | string | type of condition in CamelCase or in foo.example.com/CamelCase. Required. At most 316. |
| `status.configDigest` | string | ConfigDigest is the Agent configuration the last run evaluated. |
| `status.confusion` | map of map of integer | Confusion counts, for decision interfaces, expected option -&gt; answered option -&gt; cases. |
| `status.failed` | list of object | Failed lists at most 20 failed cases, name and reason, never payloads. At most 20. |
| `status.failed[].case` | string | Required. |
| `status.failed[].reason` | string | Required. |
| `status.job` | string | Job is the last run's Job; its log holds every case's input, output, and verdict. |
| `status.metrics` | object | Metrics of the last run. |
| `status.metrics.accuracy` | number |  |
| `status.metrics.cost` | string | Cost of all cases, in the cluster's currency; omitted when no model has a price. |
| `status.metrics.p95Latency` | string |  |
| `status.metrics.passRate` | number |  |
| `status.metrics.schemaCompliance` | number |  |
| `status.metrics.tokens` | integer |  |
| `status.observedGeneration` | integer |  |
| `status.phase` | string | Phase of the last run. One of `Running`, `Passed`, `Failed`, `Error`. |
| `status.revision` | integer | Revision is the Agent revision the last run evaluated; unset for a configuration that waits for its evaluations (the Agent's status.pendingDigest). |
| `status.startTime` | string | StartTime and CompletionTime of the last run. |
