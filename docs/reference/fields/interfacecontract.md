<!-- Generated from the InterfaceContract CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | InterfaceContractSpec is one operation's description and its schemas per version, shared by every Agent interface that implements it. |
| `spec.description` | string | Description says what the operation does; discovery and OpenAPI show it for every implementation. At most 1024. |
| `spec.versions` | list of object | Versions of the contract. An incompatible edit of a version is applied by no implementation; publish a new version instead. Required. At most 32. At least 1. |
| `spec.versions[].decision` | object | Decision makes every implementation answer with one of its options. Not with outputSchema. |
| `spec.versions[].decision.options` | map of string | Options maps each option's name to its description. Adding or renaming an option needs a new version. Required. |
| `spec.versions[].decision.reason` | boolean | Reason adds a short reason to the output. |
| `spec.versions[].inputSchema` | object | InputSchema is the JSON Schema 2020-12 of the request body. Required. |
| `spec.versions[].outputSchema` | object | OutputSchema is the JSON Schema 2020-12 of the response body. Not with decision. |
| `spec.versions[].version` | string | Version, such as v1: an interface implements the contract version named like its own version. Required. |
| `status` | object | InterfaceContractStatus is the observed state of an InterfaceContract. |
| `status.conditions` | list of object | Conditions: Ready once every version's schemas compile. |
| `status.conditions[].lastTransitionTime` | string | lastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. Required. |
| `status.conditions[].message` | string | message is a human readable message indicating details about the transition. This may be an empty string. Required. At most 32768. |
| `status.conditions[].observedGeneration` | integer | observedGeneration represents the .metadata.generation that the condition was set based upon. For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. Minimum 0. |
| `status.conditions[].reason` | string | reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. Required. At most 1024. |
| `status.conditions[].status` | string | status of the condition, one of True, False, Unknown. Required. One of `True`, `False`, `Unknown`. |
| `status.conditions[].type` | string | type of condition in CamelCase or in foo.example.com/CamelCase. Required. At most 316. |
| `status.implementations` | list of object | Implementations lists, per version, the Agents of the namespace whose interfaces implement it. |
| `status.implementations[].agents` | list of string | Agents implementing the version. |
| `status.implementations[].incompatible` | list of string | Incompatible lists the Agents that refuse the version's current schemas (IncompatibleInterfaceChange) and keep serving the ones they applied last. |
| `status.implementations[].version` | string | Required. |
| `status.observedGeneration` | integer |  |
