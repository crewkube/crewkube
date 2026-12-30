<!-- Generated from the AgentProfile CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | AgentProfileSpec holds defaults for four sections of the Agents that name the profile. An Agent's own value wins, field by field; lists are never merged. What an agent does and who may reach it stay in the Agent. |
| `spec.limits` | object | Limits are the agent's own limits, enforced by the gate. |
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
| `spec.model` | object | ModelRef names the agent's model. |
| `spec.model.name` | string | Name is the model's name at the provider, for example qwen3:0.6b or gpt-5. Required. At most 256. |
| `spec.model.provider` | string | Provider is the name of a ModelProvider in the agent's namespace. Required. At most 253. |
| `spec.model.serverTools` | list of string | ServerTools are the tools the provider runs itself that the agent's model requests may carry, such as web_search or code_execution: the tool type without its version date, mcp for an MCP connector in the request. The gate refuses every other one with ServerToolNotAllowed. They reach the internet for the agent, past the egress boundary and the gate's tool checks. At most 16. |
| `spec.runner` | object | Runner is a custom runner: an image that implements the runtime contract. |
| `spec.runner.image` | string | Image of the runner, in place of the built-in runner nano. Required. At most 512. |
| `spec.workload` | object | Workload sets the mode, replicas, and compute resources. |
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
| `status` | object |  |
| `status.observedGeneration` | integer |  |
| `status.usedBy` | integer | UsedBy is the number of Agents in the namespace that name the profile. |
