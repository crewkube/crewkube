# AgentMemory

Concept: [State and memory](../concepts/memory.md)

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentMemory
```

Long-term memory that agents write and search, kept per user or per calling service. The gate serves it to each Agent that uses it as tools, and sets the partition from the run, so a run reaches only the records of the user it acts for. See [Long-term memory](../concepts/memory.md#long-term-memory).

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentMemory
metadata:
  name: customer
  namespace: support
spec:
  description: What we know about a customer across conversations.
  partition: user
  retention:
    ttl: 4320h                 # 180 days
    maxRecordsPerPartition: 500
  guardrails:
    - check: secrets
      action: block
    - check: pii
      action: redact
  access:
    - agentSelector:
        matchLabels:
          app: support
      mode: readWrite
```

| Field | Type | Meaning |
|---|---|---|
| `spec.description` | string, required | What the memory holds, at most 1,024 characters. It becomes part of the description of its tools. |
| `spec.partition` | string | `user` (default): one partition per trusted user context (issuer and username); in a run without one, the tools fail with `MemoryAccessDenied`. `caller`: one partition per calling identity (agent, flow, or ServiceAccount), only in runs without a user context. |
| `spec.search` | string | `fulltext` (default): full-text search without stemming or stop words, so it works the same in every language. A record matches when it contains any word of the query or a word starting with it. `vector`: by meaning, nearest by cosine distance to the query's embedding; needs `embedding` and a store that can hold vectors (`status.vectorSearch` of the [StateStore](statestore.md)). |
| `spec.embedding.provider` | string | For `search: vector`, required then: a [ModelProvider](modelprovider.md) of the namespace of type `openai` or `openai-compatible` (the OpenAI embeddings API) that admits every Agent using the memory. The gate calls it like the agent's own model: directly, or through the namespace's model gateway. |
| `spec.embedding.model` | string | The embedding model's name at the provider, such as `text-embedding-3-small`. |
| `spec.embedding.dimensions` | int, 1–4096 | The length of the vectors, sent with every request. Stored vectors keep their length: once `status.records` is above 0, the API server refuses any change, addition, or removal of `embedding`; use a new memory. |
| `spec.minScore` | number, 0–1 | Hits of a search with a query that score below it are left out. Default 0: every match. See [Scores](#scores). |
| `spec.retention.ttl` | duration | How long a record is kept from when it was written. Default `2160h` (90 days). An [AgentPolicy](agentpolicy.md) `memory.maxRetention` caps it. |
| `spec.retention.maxRecordsPerPartition` | int, 1–100000 | The most records one user or caller keeps; a save over it drops the oldest. Default 1000. |
| `spec.maxRecords` | int, 1–10000000 | The most records of the memory, all partitions together. A save over it is refused with a `MemoryFull` tool error and drops nothing. Default: no limit. An [AgentPolicy](agentpolicy.md) `memory.maxRecords` caps it. |
| `spec.guardrails[]` | [Guardrail](agent.md#guardrail) | Checked on every saved record: `block` refuses the save (a `GuardrailViolation` tool error), `redact` saves the redacted text. Built-in checks and CEL only; guard agents are not supported here. At most 16. |
| `spec.access[]` | list, required | The Agents of the namespace that may use the memory: `agentSelector` and `mode`, `read` (search only) or `readWrite`. An Agent matching several entries gets the highest mode; an Agent matching none cannot use the memory. At most 16. |
| `status.usedBy` | int | Agents that name the memory and are granted access. |
| `status.records` | int | The records in the store, all partitions, counted by the operator every 10 minutes (every minute while it is 0 and an Agent uses the memory). |

An Agent names the memory in [`spec.memory`](agent.md); its effective mode is the lower of its own and the memory's. It needs a ready [StateStore](statestore.md) serving `memory` in the namespace, and for a vector memory one with `status.vectorSearch` (else `StoreUnsuitable`).

## Tools

For each memory `<name>` the agent uses, the gate offers these tools through the same tool route as every other tool, so every runner supports them. Each call counts as a tool call against the run's budget.

| Tool | Arguments | Result |
|---|---|---|
| `<name>_search` | `query` (words; empty returns the newest), optional `kind`, `limit` (1–20, default 5) | `{"records": [{id, kind, text, created, score}]}` of the run's partition, best match first, expired records left out; `created` is an RFC 3339 time, `score` is present only for a query |
| `<name>_save` | `text` (at most 2 KiB), `kind`: `fact`, `preference`, or `episode` | `{"id"}`, or a `MemoryFull` tool error at `maxRecords`; `readWrite` only |
| `<name>_forget` | `id` | `{"forgotten"}`, or a `NotFound` tool error for an id outside the partition; `readWrite` only |

In a vector memory, every save and every search with a query first asks the embedding model for the text's vector; its tokens and cost count against the run's budget, with the embedding model's [pricing](modelprovider.md). A failing embedding model is a `ToolFailed` tool error. Without a query, a search lists the newest records and calls no model.

### Scores

A search with a query scores each hit from 0 to 1. In a `fulltext` memory the score is the share of the query's words the record contains (a word counts when a record word starts with it); in a `vector` memory it is the cosine similarity mapped to 0–1, `(1 + cos) / 2`. Hits are ordered by score, best first, and `spec.minScore` drops the rest. Scores of the two search kinds are not comparable.

No tool takes a user, owner, or namespace. An Agent with a tool whose name starts with a memory's name and an underscore is not rolled out (`InvalidTool`).

## Records

Each record keeps its text and kind, in a vector memory its embedding, when it was saved and expires, and its provenance: the agent, its revision (the `status.configDigest` of the Agent), the run ID, and the session ID for a session turn. Records live in the table `memory_records` of the namespace's schema; a platform team can find and delete what one revision wrote there. Expired records are left out of every search and deleted within 10 minutes.

The owner of the records reads and deletes them through any agent that uses the memory: `GET /v1/memory/{name}` lists them (newest first, at most 1,000) and `DELETE /v1/memory/{name}` deletes them all, scoped exactly like the tools ([HTTP API](http-api.md#memory)).

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/agentmemory.md"
