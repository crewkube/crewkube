<!-- Generated from the ModelProvider CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | ModelProviderSpec is one connection to a model service. |
| `spec.access` | list of object | Access limits which Agents of the namespace may use the provider; an Agent matching any entry may. Default: every Agent in the namespace. At most 16. |
| `spec.access[].agentSelector` | object | A label selector is a label query over a set of resources. The result of matchLabels and matchExpressions are ANDed. An empty label selector matches all objects. A null label selector matches no objects. Required. |
| `spec.access[].agentSelector.matchExpressions` | list of object | matchExpressions is a list of label selector requirements. The requirements are ANDed. |
| `spec.access[].agentSelector.matchExpressions[].key` | string | key is the label key that the selector applies to. Required. |
| `spec.access[].agentSelector.matchExpressions[].operator` | string | operator represents a key's relationship to a set of values. Valid operators are In, NotIn, Exists and DoesNotExist. Required. |
| `spec.access[].agentSelector.matchExpressions[].values` | list of string | values is an array of string values. If the operator is In or NotIn, the values array must be non-empty. If the operator is Exists or DoesNotExist, the values array must be empty. This array is replaced during a strategic merge patch. |
| `spec.access[].agentSelector.matchLabels` | map of string | matchLabels is a map of {key,value} pairs. A single {key,value} in the matchLabels map is equivalent to an element of matchExpressions, whose key field is "key", the operator is "In", and the values array contains only "value". The requirements are ANDed. |
| `spec.capabilities` | list of string | Capabilities the provider's models offer beyond its type's. tokenProbabilities declares that an openai-compatible provider returns token probabilities (logprobs), which decision confidence needs; openai and azure-openai have them by type. At most 8. |
| `spec.credentialRef` | object | CredentialRef names the Secret key that holds the provider's API key. The Secret must allow this provider in its crewkube.com/usable-by annotation. Only the namespace's model gateway reads it. |
| `spec.credentialRef.key` | string | Required. At most 253. |
| `spec.credentialRef.name` | string | Required. At most 253. |
| `spec.models` | list of object | Models holds settings for single model names of the provider, which runners send with every request for that model. A model not listed gets the provider's own defaults. At most 64. |
| `spec.models[].maxOutputTokens` | integer | MaxOutputTokens caps each answer's output tokens. The run's token limit caps it further. Minimum 1. |
| `spec.models[].name` | string | Name is the model name, as Agents give it in spec.model.name. Required. At most 253. |
| `spec.models[].pricing` | object | Pricing is what the model costs, for cost budgets. |
| `spec.models[].pricing.input` | string | Input is the price per million input (prompt) tokens. Required. |
| `spec.models[].pricing.output` | string | Output is the price per million output (completion) tokens. Required. |
| `spec.models[].temperature` | number | Temperature for every request; leave it out for models that accept only their default. Maximum 2. Minimum 0. |
| `spec.type` | string | Type of the model service. Required. One of `anthropic`, `openai`, `gemini`, `azure-openai`, `openai-compatible`. |
| `spec.url` | string | URL is the base URL of the provider's API, for example http://ollama.models:11434/v1. At most 2048. |
| `status` | object | ModelProviderStatus is the observed state of a ModelProvider. |
| `status.conditions` | list of object | Conditions: Ready. |
| `status.conditions[].lastTransitionTime` | string | lastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. Required. |
| `status.conditions[].message` | string | message is a human readable message indicating details about the transition. This may be an empty string. Required. At most 32768. |
| `status.conditions[].observedGeneration` | integer | observedGeneration represents the .metadata.generation that the condition was set based upon. For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. Minimum 0. |
| `status.conditions[].reason` | string | reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. Required. At most 1024. |
| `status.conditions[].status` | string | status of the condition, one of True, False, Unknown. Required. One of `True`, `False`, `Unknown`. |
| `status.conditions[].type` | string | type of condition in CamelCase or in foo.example.com/CamelCase. Required. At most 316. |
| `status.gateway` | boolean | Gateway is true when Agents reach the provider through the namespace's model gateway. |
| `status.observedGeneration` | integer |  |
| `status.usedBy` | integer | UsedBy is the number of Agents in the namespace that use the provider. |
