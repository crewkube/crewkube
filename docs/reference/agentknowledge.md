# AgentKnowledge

Concept: [State and memory](../concepts/memory.md)

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentKnowledge
```

Shared knowledge: curated records that are the same for every user, such as plans and prices or escalation rules. Its editors, the ServiceAccounts of a sync job or an editing tool, write the records; the Agents it grants access only search them, through a tool the gate serves. See [Knowledge](../concepts/memory.md#knowledge).

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentKnowledge
metadata:
  name: billing
  namespace: support
spec:
  description: Our plans, prices, and billing rules.
  maxRecords: 5000
  guardrails:
    - check: secrets
      action: block
  editors:
    - serviceAccount: billing-knowledge-sync
  access:
    - agentSelector:
        matchLabels:
          app: support
```

| Field | Type | Meaning |
|---|---|---|
| `spec.description` | string, required | What the knowledge holds, at most 1,024 characters. It becomes part of the description of its search tool. |
| `spec.search` | string | `fulltext` (default) or `vector`, as for an [AgentMemory](agentmemory.md). |
| `spec.embedding` | object | For `search: vector`, required then: `provider`, `model`, `dimensions`, as for an [AgentMemory](agentmemory.md). An editor's write is embedded too and charged to no run; an agent's search is charged to its run. |
| `spec.minScore` | number, 0–1 | Hits of a search with a query that score below it are left out, as for an [AgentMemory](agentmemory.md#scores). Default 0. |
| `spec.maxRecords` | int, 1–100000 | The most records the knowledge keeps. A write of a new key over it is refused (`409 KnowledgeFull`); updating an existing key always works. Default 10000. |
| `spec.retention.ttl` | duration | When set, a record expires this long after its last write. Default: records are kept until an editor deletes them. |
| `spec.guardrails[]` | [Guardrail](agent.md#guardrail) | Checked on every written record: `block` refuses the write (`422 GuardrailViolation`), `redact` stores the redacted text. Built-in checks and CEL only. At most 16. |
| `spec.editors[]` | list, required | The ServiceAccounts of the namespace that may write records: `serviceAccount`. Agents are never editors, and an Agent's own ServiceAccount named here still has no tool to write. At most 16. |
| `spec.access[]` | list, required | The Agents of the namespace that may search the knowledge: `agentSelector`. At most 16. |
| `status.usedBy` | int | Agents that name the knowledge and are granted access. |
| `status.records` | int | The records in the store, counted by the operator as for an [AgentMemory](agentmemory.md). Above 0, the `embedding` cannot change: use a new knowledge. |

An Agent names the knowledge in [`spec.knowledge`](agent.md). It needs a ready [StateStore](statestore.md) serving `memory` in the namespace (else `MemoryStoreUnavailable`), and for vector search one with `status.vectorSearch` (else `StoreUnsuitable`). A knowledge that is missing or does not grant the Agent access holds it back (`KnowledgeAccessDenied`).

## Tool

For each knowledge `<name>` the agent uses, the gate offers one tool through the tool route; each call counts as a tool call against the run's budget. There is no save or forget tool.

| Tool | Arguments | Result |
|---|---|---|
| `<name>_search` | `query` (words; empty returns the newest), optional `tags` (at most 16), `limit` (1–20, default 5) | `{"records": [{key, text, source, updated, tags, score}]}`, best match first, expired records left out; with `tags`, only records that carry every one of them; `score` only for a query ([Scores](agentmemory.md#scores)) |

The records reach the model as data, with their source and age, never as part of the instructions. Every run finds the same records, with or without a user. An Agent with a memory of the same name, or with a tool whose name starts with the knowledge's name and an underscore, is not rolled out (`InvalidTool`).

## Writing records

Editors write through the gate of any Agent that uses the knowledge, with a ServiceAccount token for the audience `crewkube.com/<namespace>` ([HTTP API](http-api.md#knowledge)):

```sh
curl -X PUT -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"text": "The pro plan costs 20 EUR a month.", "source": "https://example.com/pricing"}' \
  http://support.support/v1/knowledge/billing/records/pro-price
```

A record has a `key` chosen by the editor (1–128 letters, digits, dots, dashes, or underscores), a `text` of at most 8 KiB, an optional `source` such as a document link, and optional `tags` (at most 16, each like a key) that the search tool filters by. Writing the same key again replaces the record, so a sync job can repeat its import without duplicates. Each record keeps its provenance: the editor, the time of the write, the SHA-256 `digest` of its text, and the `previous` digest of the version it replaced. Records live in the table `knowledge_records` of the namespace's schema.

To write many records at once, an editor posts [JSON Lines](https://jsonlines.org/), one record `{"key", "text", "source"?, "tags"?}` per line, to `POST /v1/knowledge/{name}/records`, or uses the [plugin](kubectl-plugin.md):

```sh
kubectl crewkube knowledge import support billing --caller billing-sync -f billing.jsonl -n support
```

Every line is checked first, so a malformed line writes nothing. Then the records are written in order, each like a `PUT` of its key; a refused record (a guardrail, `maxRecords`) stops the import, and the answer says how many were created and updated before it. A repeated import updates the same keys.

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/agentknowledge.md"
