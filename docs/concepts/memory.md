# Memory

!!! info "Planned: sessions in v0.3, long-term memory in v0.4"

Agents remember on three levels: within one run, within one conversation, and across conversations. The runner keeps none of them from one request to the next. The CrewKube gate loads session and long-term memory and decides whose memory a run may see, so the model can never reach another user's memory, even when a prompt injection asks it to.

<figure markdown="span" id="figure-10-1">
  ![Memory: the runner holds working memory for one run only; the gate checks the caller and the user, loads session memory for this conversation from the session store, and reaches long-term memory in an AgentMemory, scoped to that user, in the memory store](../assets/diagrams/memory-overview.svg)
  <figcaption>Figure 10.1 · The runner keeps nothing; the gate loads and scopes memory</figcaption>
</figure>

## Three kinds of memory

| Memory | Lasts | Holds | Where it lives | From |
|---|---|---|---|---|
| **Working memory** (short-term) | One run | Prompt, model messages, tool calls and results | The runner, only while the run lasts | v0.1 |
| **Session memory** | One conversation, until its TTL | Each turn's input and output, and an optional session state | The session store, managed by the gate | v0.3 |
| **Long-term memory** | Across conversations, until its retention ends | Facts, preferences, and episodes about a user or a calling system | An `AgentMemory`, its records in the memory store | v0.4 |

Knowledge that is the same for every user is not memory: put it in [Skills](skills.md), or in a search service behind a [tool](tools.md).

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
  search: fulltext             # fulltext or vector
  retention:
    ttl: 180d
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
| `search` | `fulltext` needs no model. `vector` searches by meaning and needs an embedding model. |
| `retention` | Records expire after `ttl`; a full partition drops its oldest records. |
| `guardrails` | Checks on every saved record, in the same form as on an [interface](interfaces.md#guardrails). |
| `access` | The agents that may use the memory, and how. An agent gets the lower of this mode and its own. |

### How an agent uses it

The agent sees three tools per memory: `customer_search`, `customer_save`, and `customer_forget`. Its instructions or a skill say what is worth remembering. The tools take a query or a text, never a user: the gate picks the partition from the run. For a user-partitioned memory, an agent working for alice reads and writes only alice's records. An injection may still influence what it saves or deletes in that partition.

Each record keeps its text, its kind (`fact`, `preference`, or `episode`), when it was written and expires, and which agent, revision, and run wrote it. Users read and delete their own records at `/v1/memory/{name}`.

### What it does not do

- **No memory shared by all users.** Whatever one conversation wrote into it would reach everyone else, so it is the ideal place for a lasting prompt injection.
- **No automatic recall or extraction yet.** The agent searches and saves through tools. Recalling before every turn and extracting facts after a session each cost a model call, and come later.
- **No database of its own.** Long-term memory uses the PostgreSQL or Redis (version 8 or later, with search, persistence, and no eviction) set up at installation; each namespace can reach only its own records.

An [AgentPolicy](policies.md) can cap how long memories keep records.
