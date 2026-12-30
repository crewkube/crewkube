<!-- Generated from the AgentMemory CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | AgentMemorySpec is long-term memory that agents share, kept per user or per caller. |
| `spec.access` | list of object | Access lists the Agents of the namespace that may use the memory, and how. An Agent matching several entries gets the highest mode; an Agent matching none cannot use it. Required. At most 16. At least 1. |
| `spec.access[].agentSelector` | object | A label selector is a label query over a set of resources. The result of matchLabels and matchExpressions are ANDed. An empty label selector matches all objects. A null label selector matches no objects. Required. |
| `spec.access[].agentSelector.matchExpressions` | list of object | matchExpressions is a list of label selector requirements. The requirements are ANDed. |
| `spec.access[].agentSelector.matchExpressions[].key` | string | key is the label key that the selector applies to. Required. |
| `spec.access[].agentSelector.matchExpressions[].operator` | string | operator represents a key's relationship to a set of values. Valid operators are In, NotIn, Exists and DoesNotExist. Required. |
| `spec.access[].agentSelector.matchExpressions[].values` | list of string | values is an array of string values. If the operator is In or NotIn, the values array must be non-empty. If the operator is Exists or DoesNotExist, the values array must be empty. This array is replaced during a strategic merge patch. |
| `spec.access[].agentSelector.matchLabels` | map of string | matchLabels is a map of {key,value} pairs. A single {key,value} in the matchLabels map is equivalent to an element of matchExpressions, whose key field is "key", the operator is "In", and the values array contains only "value". The requirements are ANDed. |
| `spec.access[].mode` | string | Mode is read (search only) or readWrite (also save and forget). Required. One of `read`, `readWrite`. |
| `spec.description` | string | Description tells the model what the memory holds; it becomes the description of its tools. Required. At most 1024. |
| `spec.embedding` | object | Embedding is the model that turns records and queries into vectors, for search: vector. It cannot change once the memory holds records (status.records). |
| `spec.embedding.dimensions` | integer | Dimensions is the length of the model's vectors; it is sent with every request, and a change needs a new memory, because stored vectors keep their length. Required. Maximum 4096. Minimum 1. |
| `spec.embedding.model` | string | Model is the embedding model's name at the provider. Required. At most 256. |
| `spec.embedding.provider` | string | Provider names the ModelProvider; it must admit every Agent that uses the memory, and speak the OpenAI embeddings API (type openai or openai-compatible). Required. At most 253. |
| `spec.guardrails` | list of object | Guardrails apply to every saved record: a block refuses the save, a redact saves the redacted text. At most 16. |
| `spec.guardrails[].action` | string | Action on a match: block (default), redact (replace each match with [REDACTED:&lt;type&gt;]; built-in checks but size), or flag (only record it). One of `block`, `redact`, `flag`. |
| `spec.guardrails[].agent` | string | Agent is a guard: an Agent of the namespace whose interface answers {"allow": bool, "reason": string} for the JSON value it gets as input. It must allow this agent as a caller. A guard that does not answer counts as a block. Its calls are not charged to the run's budget. At most 253. |
| `spec.guardrails[].cel` | string | CEL is a rule on the JSON value, named self, that must be true, such as "self.refund.amount &lt;= 500". A rule that cannot be evaluated, for example on a missing field, fails. At most 2048. |
| `spec.guardrails[].check` | string | Check is a built-in check of every string in the JSON: secrets (private keys, cloud, Git host, and model provider tokens, JWTs), pii (see types), size, or denylist. One of `secrets`, `pii`, `size`, `denylist`. |
| `spec.guardrails[].interface` | string | Interface of the guard agent. Default: check. |
| `spec.guardrails[].maxBytes` | integer | MaxBytes bounds the whole JSON value (size check). Minimum 1. |
| `spec.guardrails[].maxLength` | integer | MaxLength bounds every string, in characters (size check). Minimum 1. |
| `spec.guardrails[].patterns` | list of string | Patterns the denylist check matches, as RE2 regular expressions. At most 64. |
| `spec.guardrails[].types` | list of string | Types limits the pii check: email, phone, iban, card, ip. Default: all. |
| `spec.guardrails[].version` | string | Version of the guard agent's interface. Default: v1. |
| `spec.guardrails[].words` | list of string | Words the denylist check matches as whole words, ignoring case. At most 256. |
| `spec.maxRecords` | integer | MaxRecords is the most records the memory keeps in all partitions together; a save over it is refused (MemoryFull), never dropping a record. An AgentPolicy memory rule may cap it. Default: no limit. Maximum 1e+07. Minimum 1. |
| `spec.minScore` | number | MinScore drops search results scoring below it: 0 to 1, the share of the query's words a record contains for fulltext, the cosine similarity mapped to 0 to 1 for vector. Default: none dropped. Maximum 1. Minimum 0. |
| `spec.partition` | string | Partition decides whose records a run sees: user (default) keys them by the trusted user context, caller by the calling identity. The gate sets it; no tool takes a user. One of `user`, `caller`. Default `user`. |
| `spec.retention` | object | Retention bounds how long and how many records are kept. |
| `spec.retention.maxRecordsPerPartition` | integer | MaxRecordsPerPartition is the most records one user or caller keeps; a save over it drops the oldest. Default 1000. Maximum 100000. Minimum 1. |
| `spec.retention.ttl` | string | TTL is how long a record is kept from when it was written. Default 2160h (90 days). |
| `spec.search` | string | Search is how records are found: fulltext, full-text search without stemming, or vector, by meaning with the embedding model. One of `fulltext`, `vector`. Default `fulltext`. |
| `status` | object | AgentMemoryStatus is the observed state of an AgentMemory. |
| `status.observedGeneration` | integer |  |
| `status.records` | integer | Records is how many records the memory held when the operator last counted them, every 10 minutes and on every change; while it is above 0, the embedding cannot change. |
| `status.usedBy` | integer | UsedBy is the number of Agents in the namespace that use the memory with access granted. |
