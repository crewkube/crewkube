<!-- Generated from the StateStore CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | StateStoreSpec is one database connection for the namespace's state. |
| `spec.credentialRef` | object | CredentialRef is the password (for s3 the secret access key). The Secret must list statestore/&lt;name&gt; in its crewkube.com/usable-by annotation, and the credential may reach only keys under crewkube:&lt;namespace&gt;: (Redis), the schema crewkube_&lt;namespace&gt; (PostgreSQL), or objects under &lt;namespace&gt;/ in the bucket (s3). Required. |
| `spec.credentialRef.key` | string | Required. At most 253. |
| `spec.credentialRef.name` | string | Required. At most 253. |
| `spec.presignedURLs` | boolean | PresignedURLs lets callers download artifacts straight from the store (s3 only): the gate checks the caller and answers with a redirect to a URL valid for 15 minutes. Only for stores the callers can reach. Default false: downloads go through the gate. |
| `spec.serves` | list of string | Serves lists the state this store holds. Each purpose is served by at most one StateStore in a namespace. Required. At most 4. At least 1. |
| `spec.type` | string | Type of the database. Required. One of `redis`, `postgresql`, `s3`. |
| `spec.url` | string | URL of the server, such as redis://redis.data.svc:6379 (rediss:// for TLS), postgresql://postgres.data.svc:5432/crewkube with the database name and optional parameters such as sslmode=require, or for s3 the endpoint and bucket, such as https://s3.eu-central-1.amazonaws.com/agents (with ?region=&lt;region&gt; when the store needs one; default us-east-1). It holds no user or password. Required. At most 2048. |
| `spec.username` | string | Username is the Redis ACL user (default: the user "default"), the PostgreSQL role (required), or the s3 access key ID (required). At most 253. |
| `status` | object | StateStoreStatus is the observed state of a StateStore. |
| `status.conditions` | list of object | Conditions: Ready once the store is reachable, isolated to its namespace, and in conflict with no other. |
| `status.conditions[].lastTransitionTime` | string | lastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. Required. |
| `status.conditions[].message` | string | message is a human readable message indicating details about the transition. This may be an empty string. Required. At most 32768. |
| `status.conditions[].observedGeneration` | integer | observedGeneration represents the .metadata.generation that the condition was set based upon. For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. Minimum 0. |
| `status.conditions[].reason` | string | reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. Required. At most 1024. |
| `status.conditions[].status` | string | status of the condition, one of True, False, Unknown. Required. One of `True`, `False`, `Unknown`. |
| `status.conditions[].type` | string | type of condition in CamelCase or in foo.example.com/CamelCase. Required. At most 316. |
| `status.lastChecked` | string | LastChecked is when the operator last connected and checked the store. |
| `status.observedGeneration` | integer |  |
| `status.serves` | list of string | Serves lists the purposes this store holds: those of spec.serves that no older StateStore claims. |
| `status.vectorSearch` | boolean | VectorSearch says whether the store can hold vectors: PostgreSQL with the pgvector extension (vector) installed in the database, in a schema the role may use; Redis with its Query Engine the credential may use. |
