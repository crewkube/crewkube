# Memory

!!! info "Long-term memory and knowledge from v0.4"

Agents remember on four layers: within one run, within one conversation, about one user across conversations, and what every user shares. The runner keeps none of them from one request to the next. The CrewKube gate loads the other three and decides whose memory a run may see, so the model can never reach another user's memory, even when a prompt injection asks it to.

<figure markdown="span" id="figure-12-1">
  ![Memory: the runner holds working memory for one run only; the gate checks the caller and the user, loads session memory for this conversation from the session store, reaches long-term memory in an AgentMemory, scoped to that user, and reads shared knowledge in an AgentKnowledge, the same for everyone](../assets/diagrams/memory-overview.svg)
  <figcaption>Figure 12.1 · The runner keeps nothing; the gate loads and scopes memory</figcaption>
</figure>

## Four layers

| Layer | Scope | Who writes | Lasts | Where it lives | From |
|---|---|---|---|---|---|
| **Working memory** | One run | The runner | The run | The runner, only while the run lasts | v0.1 |
| **Session** | One conversation | The gate, after each turn | Until its TTL or `maxTurns` | `session` on the interface; the session store | v0.3 |
| **Memory** | One user, or one calling service | The agent, through tools | Until its retention ends | An `AgentMemory`; the memory store | v0.4 |
| **Knowledge** | Everyone | People or a sync job; agents only read | Until its editors change it | An `AgentKnowledge`; the memory store | v0.4 |

In one line each: **knowledge** is what every agent should know, **memory** is what an agent learned about this user, and a **session** is what was said in this conversation.

What fits where:

| Need | Use |
|---|---|
| A few stable facts that belong to a task, such as a glossary or rules | Reference files in a [Skill](skills.md), versioned with the agent |
| Curated domain facts that change without a redeploy | An [AgentKnowledge](#knowledge) |
| Large document collections, such as manuals or a wiki | A search or retrieval service behind a [tool](tools.md); CrewKube parses and indexes no documents |

## Session memory

A session is a conversation with an agent; how to enable one is described under [Sessions](interfaces.md#sessions). Two settings make it fit more cases:

```yaml
session:
  ttl: 24h
  owner: user          # user (default) or caller
  stateSchema:         # optional, at most 8 KiB
    type: object
    properties:
      ticketId:
        type: string
      step:
        type: integer
```

- **Group conversations.** With `owner: user`, each session belongs to one user. With `owner: caller`, it belongs to the calling service, such as a chat bot in an incident channel; several people talk in one session, and each turn still carries the user who is speaking, for tools, memory, and audit.
- **Session state.** With `stateSchema`, the agent carries a small JSON object from turn to turn, such as the ticket under discussion or the step of a procedure. The gate validates it and stores it with the turn; it is omitted from invocation responses and available to the owner through the session API.

Nothing is extracted from a session automatically. What should outlast the conversation, the agent saves to long-term memory.

## Long-term memory

An **AgentMemory** is long-term memory that one or more agents share:

```yaml
apiVersion: crewkube.com/v1alpha1
kind: AgentMemory
metadata:
  name: customer
  namespace: support
spec:
  description: What we know about a customer across conversations.
  partition: user              # user or caller
  search: fulltext             # fulltext, or vector with an embedding model
  retention:
    ttl: 4320h                 # 180 days
    maxRecordsPerPartition: 500
  guardrails:                  # checked on every save
    - check: secrets
      action: block
    - check: pii
      action: redact
  access:                      # who may use this memory
    - agentSelector:
        matchLabels:
          app: support
      mode: readWrite          # read or readWrite
```

The agent names the memories it uses:

```yaml
spec:
  memory:
    - name: customer
      mode: readWrite
```

| Field | Effect |
|---|---|
| `partition` | `user`: one partition per user, from the trusted [user context](security.md#user-context). `caller`: one partition per calling service, for memory about systems, not people; in a run on behalf of a user its tools fail, so a shared front end such as a group chat bot cannot turn it into memory shared by its users. |
| `search` | `fulltext` needs no model and works the same in every language: a record matches when it contains a word of the query. `vector` searches by meaning: an `embedding` model of a [ModelProvider](models.md) turns records and queries into vectors, which PostgreSQL keeps with pgvector and Redis in its Query Engine. Once the memory holds records its embedding is fixed: a new model needs a new memory. |
| `retention` | Records expire after `ttl`; a full partition drops its oldest records. The optional `maxRecords` bounds the whole memory: once full, saves are refused and nothing is dropped. |
| `guardrails` | Checks on every saved record, in the same form as on an [interface](interfaces.md#guardrails); guard agents are not supported here. |
| `access` | The agents that may use the memory, and how. An agent gets the lower of this mode and its own. |

### How an agent uses it

The agent sees three tools per memory: `customer_search`, `customer_save`, and `customer_forget`; with `read` access only the first. Its instructions or a skill say what is worth remembering. The tools take a query or a text, never a user: the gate picks the partition from the run. Each hit comes with its age and, for a query, a score from 0 to 1; `minScore` leaves weak hits out. For a user-partitioned memory, an agent working for alice reads and writes only alice's records. An injection may still influence what it saves or deletes in that partition.

Each record keeps its text, its kind (`fact`, `preference`, or `episode`), when it was written and expires, and which agent, revision, and run wrote it. Users read and delete their own records at `/v1/memory/{name}` ([HTTP API](../reference/http-api.md#memory)). All fields: [AgentMemory reference](../reference/agentmemory.md).

### What it does not do

- **No memory shared by all users.** Whatever one conversation wrote into it would reach everyone else, so it is the ideal place for a lasting prompt injection. Facts for everyone go into [knowledge](#knowledge), which people write and agents only read.
- **No automatic recall or extraction yet.** The agent searches and saves through tools. Recalling before every turn and extracting facts after a session each cost a model call, and come later.
- **No database of its own.** Long-term memory uses the namespace's [state store](#state-stores): PostgreSQL (full-text search, and pgvector for vector search) or Redis 8 or later (its Query Engine, with persistence and no eviction); each namespace can reach only its own records.

An [AgentPolicy](policies.md) can cap how long memories keep records.

To answer a data protection request, `kubectl crewkube user export` prints everything a namespace keeps of one user (sessions, stored runs, memory records) and `kubectl crewkube user erase` deletes it ([kubectl plugin](../reference/kubectl-plugin.md)).

## Knowledge

An **AgentKnowledge** holds facts that are the same for every user, such as plans and prices, escalation rules, or a product glossary. People or a sync job write it; agents only read it, so no conversation can change what other users are told.

```yaml
apiVersion: crewkube.com/v1alpha1
kind: AgentKnowledge
metadata:
  name: billing
  namespace: support
spec:
  description: Our plans, prices, and billing rules.
  search: fulltext             # fulltext or vector (needs an embedding model)
  maxRecords: 10000
  guardrails:                  # applied to every written record
    - check: secrets
      action: block
  editors:                     # who may write records; agents never can
    - serviceAccount: billing-knowledge-sync
  access:                      # the Agents that may read it
    - agentSelector:
        matchLabels:
          app: support
---
# in the Agent
spec:
  knowledge:
    - name: billing
```

| Field | Effect |
|---|---|
| `editors` | The ServiceAccounts that may write records, such as a sync job from Git or an editing tool, one record at a time or as a JSON Lines import (`kubectl crewkube knowledge import`). Records may carry tags that the search tool filters by. Agents are never editors. |
| `access` | The agents that may read the knowledge. An agent also names it under `knowledge`. |
| `search` | `fulltext` or `vector`, as for [memory](#long-term-memory). |
| `maxRecords` | The most records it holds; it is meant for curated facts, up to thousands. |
| `guardrails` | Checks on every written record. |

The agent sees one tool, `billing_search`, and no tool to save or forget. Results come with their source and age, as data, never as instructions.

Editors write records at `/v1/knowledge/billing/records/{key}` on any agent that uses it. Each record has a key chosen by the editor, a text of at most 8 KiB, and an optional source such as a document link. Repeating an import with the same keys updates records instead of adding duplicates. Every write records who made it and when. All fields: [AgentKnowledge](../reference/agentknowledge.md).

## State stores

Sessions, long-term memory, and knowledge live in a database you already run: Redis or PostgreSQL for sessions, memory, and knowledge. A `StateStore` tells CrewKube where it is for one namespace, and what it holds:

```yaml
apiVersion: crewkube.com/v1alpha1
kind: StateStore
metadata:
  name: postgres
  namespace: support
spec:
  type: postgresql              # or redis
  url: postgresql://postgres.data.svc:5432/crewkube
  credentialRef:                # a Secret annotated crewkube.com/usable-by: statestore/postgres
    name: support-postgres
    key: password
  serves: [sessions, memory, runs]  # memory holds long-term memory and knowledge
```

- **One credential per namespace.** It may reach only this namespace's keys or schema. CrewKube checks that before any data lands, and a store whose credential reaches further is not ready.
- **Checked, not assumed.** For memory, CrewKube also checks that PostgreSQL has pgvector for vector memories, and that Redis has its Query Engine without the commands that see other namespaces' indexes. An agent that needs a store the namespace does not have, or one that is not ready, is not deployed.
- **Agents need no field.** An agent with sessions uses the store serving `sessions`; one with memory or knowledge uses the store serving `memory`.
- **Grant it carefully.** A state store decides where users' conversations are kept, so allow changing it as you would access to Secrets. Changing it does not move existing sessions or records.
