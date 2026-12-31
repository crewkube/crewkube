<!-- Generated from the ToolProvider CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | ToolProviderSpec is one connection to a server that offers tools. |
| `spec.access` | list of object | Access limits which Agents of the namespace may use the server; an Agent matching any entry may. Default: every Agent in the namespace. At most 16. |
| `spec.access[].agentSelector` | object | A label selector is a label query over a set of resources. The result of matchLabels and matchExpressions are ANDed. An empty label selector matches all objects. A null label selector matches no objects. Required. |
| `spec.access[].agentSelector.matchExpressions` | list of object | matchExpressions is a list of label selector requirements. The requirements are ANDed. |
| `spec.access[].agentSelector.matchExpressions[].key` | string | key is the label key that the selector applies to. Required. |
| `spec.access[].agentSelector.matchExpressions[].operator` | string | operator represents a key's relationship to a set of values. Valid operators are In, NotIn, Exists and DoesNotExist. Required. |
| `spec.access[].agentSelector.matchExpressions[].values` | list of string | values is an array of string values. If the operator is In or NotIn, the values array must be non-empty. If the operator is Exists or DoesNotExist, the values array must be empty. This array is replaced during a strategic merge patch. |
| `spec.access[].agentSelector.matchLabels` | map of string | matchLabels is a map of {key,value} pairs. A single {key,value} in the matchLabels map is equivalent to an element of matchExpressions, whose key field is "key", the operator is "In", and the values array contains only "value". The requirements are ANDed. |
| `spec.agentToken` | object | AgentToken changes how the gate sends the agent's token without credentialRef: in another header, or not at all, for servers that pass the Authorization header on, such as an MCP server that uses it for the Kubernetes API. Default: in Authorization, as "Bearer &lt;token&gt;". Not for a server outside the cluster, which the egress gateway calls with its own credential. |
| `spec.agentToken.header` | string | Header carries the token unchanged instead of Authorization; the server can still verify it there. |
| `spec.agentToken.omit` | boolean | Omit sends no token: the server cannot tell which agent calls it, so only the ToolProvider's access and the namespace's NetworkPolicies limit who reaches it. |
| `spec.credentialRef` | object | CredentialRef is a credential sent instead of the agent's token, for servers that cannot verify Kubernetes tokens: by the gate, or by the egress gateway for a server outside the cluster. The Secret must list toolprovider/&lt;name&gt; in its crewkube.com/usable-by annotation. |
| `spec.credentialRef.header` | string | Header carries the credential unchanged. Default: Authorization, as "Bearer &lt;credential&gt;". |
| `spec.credentialRef.key` | string | Required. At most 253. |
| `spec.credentialRef.name` | string | Required. At most 253. |
| `spec.path` | string | Path of the MCP or A2A endpoint with serviceRef. Default /mcp. At most 1024. |
| `spec.protocol` | string | Protocol of the server: mcp or a2a. Required. One of `mcp`, `a2a`. |
| `spec.serviceRef` | object | ServiceRef names a Service of the namespace and its port, by number or name. |
| `spec.serviceRef.name` | string | Required. At most 63. |
| `spec.serviceRef.port` | integer or string | Port is the Service port's number or name. Required. |
| `spec.url` | string | URL is the server's endpoint in another namespace, such as http://x.tools.svc/mcp, or an https URL outside the cluster, which agents reach through the namespace's egress gateway. At most 2048. |
| `status` | object | ToolProviderStatus is the observed state of a ToolProvider. |
| `status.address` | string | Address is the server's endpoint as the gates call it. |
| `status.conditions` | list of object | Conditions: Ready, and Degraded while an Agent using the server reports it failing. |
| `status.conditions[].lastTransitionTime` | string | lastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. Required. |
| `status.conditions[].message` | string | message is a human readable message indicating details about the transition. This may be an empty string. Required. At most 32768. |
| `status.conditions[].observedGeneration` | integer | observedGeneration represents the .metadata.generation that the condition was set based upon. For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. Minimum 0. |
| `status.conditions[].reason` | string | reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. Required. At most 1024. |
| `status.conditions[].status` | string | status of the condition, one of True, False, Unknown. Required. One of `True`, `False`, `Unknown`. |
| `status.conditions[].type` | string | type of condition in CamelCase or in foo.example.com/CamelCase. Required. At most 316. |
| `status.observedGeneration` | integer |  |
| `status.usedBy` | integer | UsedBy is the number of Agents in the namespace with a tool on this server that its access admits. |
