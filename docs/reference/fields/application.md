<!-- Generated from the Application CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | ApplicationSpec holds no members on purpose: members name the Application in their applicationRef, so adding or removing an Agent touches one file. |
| `spec.description` | string | Description of the application, for people and catalogs. At most 1024. |
| `status` | object | ApplicationStatus reports on the member Agents. The Application owns and changes nothing. |
| `status.agents` | list of string | Agents are the members' names, sorted. |
| `status.conditions` | list of object | Conditions: Ready when there are members and all of them are Ready. |
| `status.conditions[].lastTransitionTime` | string | lastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. Required. |
| `status.conditions[].message` | string | message is a human readable message indicating details about the transition. This may be an empty string. Required. At most 32768. |
| `status.conditions[].observedGeneration` | integer | observedGeneration represents the .metadata.generation that the condition was set based upon. For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. Minimum 0. |
| `status.conditions[].reason` | string | reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. Required. At most 1024. |
| `status.conditions[].status` | string | status of the condition, one of True, False, Unknown. Required. One of `True`, `False`, `Unknown`. |
| `status.conditions[].type` | string | type of condition in CamelCase or in foo.example.com/CamelCase. Required. At most 316. |
| `status.observedGeneration` | integer |  |
| `status.readyAgents` | integer | ReadyAgents is the number of members that are Ready. |
| `status.unresolved` | list of string | Unresolved lists the members whose references do not resolve, such as a tool target that does not exist, as "&lt;agent&gt;: &lt;reason&gt;". |
