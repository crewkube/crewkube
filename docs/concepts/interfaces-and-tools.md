# Interfaces and tools

An **interface** is an operation an agent offers to callers. A **tool** is an operation the agent may use. Together they define everything an agent can receive and do.

## Interfaces

Each interface has a name, a version, input and output schemas, optional instructions for this operation, and a list of allowed callers. Callers address the name and the version:

```http
POST /v1/interfaces/{name}/{version}
Content-Type: application/json
```

`/v1` is the version of the Crewkube runtime API; `{name}/{version}` is your business contract. Any software that can send HTTP can call an agent: microservices, CronJobs, CI pipelines, event systems, and workflow engines.

```yaml
interfaces:
  - name: classify
    version: v1
    inputSchema:
      type: object
      required: [title]
      properties:
        title: { type: string }
    outputSchema:
      type: object
      required: [severity]
      properties:
        severity: { enum: [low, high, critical] }
```

- **Schemas** are JSON Schema 2020-12. Input is validated before the agent sees it, output before the caller does.
- **Versions are promises.** An incompatible change to an existing version is refused, and the agent's status says why. Publish a new version, migrate callers, then remove the old one.
- **Discovery.** Every agent serves `GET /v1/interfaces`, `GET /v1/interfaces/{name}/{version}`, and a generated OpenAPI document at `GET /v1/openapi.json`, so you can generate clients.
- **Other protocols.** Adapters for MCP and A2A (planned) expose the same interfaces with the same authorization.

    ![HTTP, MCP, and A2A clients share one canonical contract through the proxy](../assets/diagrams/protocol-adapters.svg)

- **Errors** use one envelope with stable codes such as `InvalidInput`, `Forbidden`, `DeadlineExceeded`, `BudgetExceeded`, and `Interrupted`, each saying whether a retry can help. When an agent is busy it answers `503` or `429` with `Retry-After` at once, instead of timing out.

!!! note "Structure, not truth"
    A schema guarantees that a response has the expected structure. It does not guarantee that the content is correct. Measure correctness with evaluation datasets.

## Runs

Every call is a **run** with an ID, returned in the `Crewkube-Run-Id` header and visible in traces.

![Synchronous versus asynchronous invocation through the Crewkube proxy](../assets/diagrams/invocation.svg)

=== "Synchronous"

    The response carries the output. Fits short tasks such as classifying a document.

=== "Asynchronous (v0.2)"

    For tasks that take minutes, ask for an asynchronous run:

    ```http
    POST /v1/interfaces/analyze/v1
    Prefer: respond-async
    Idempotency-Key: incident-4711
    ```

    The agent answers `202 Accepted` with a run ID. Only the caller that started a run can read it. Read status and output with `GET /v1/runs/{id}` from any replica, and cancel with `POST /v1/runs/{id}:cancel`. Sending the same idempotency key again returns the same run.

=== "Events (v0.3)"

    ![Event sources reach agents through existing event systems as CloudEvents over HTTP](../assets/diagrams/event-driven-agents.svg)

    Event systems such as Knative Eventing, Argo Events, or a KEDA-scaled consumer post CloudEvents to an interface as asynchronous runs. The event ID is the idempotency key, so a redelivered event does not start a second run. Crewkube has no message broker of its own.

If a Pod dies during a run, the run ends as `Interrupted` with a record of the tool calls made so far, so the caller can decide what to do instead of retrying blindly.

## Sessions

!!! info "Planned for v0.3"

Many agents are talked to, not just called. With a **session**, each turn sees the earlier turns. The Crewkube proxy keeps the conversation in a session store, so the runner stays stateless and any replica can answer any turn.

![Sessions: the proxy loads and appends history in a session store; the runner stays stateless](../assets/diagrams/sessions.svg)

![One session turn: load and lock, run, validate, append](../assets/diagrams/session-sequence.svg)

Enable sessions per interface:

```yaml
interfaces:
  - name: chat
    version: v1
    requireUserContext: true
    session:
      ttl: 24h
      maxTurns: 50
```

Leave out the session ID on the first turn; the response returns one. Send it on later turns:

```http
POST /v1/interfaces/chat/v1
Crewkube-Session-Id: s-7f3a9c
If-Match: "4"
```

- **Your sessions only.** A session belongs to the user in the user context (or to the calling service when there is no user). Another user with the same session ID gets `SessionNotFound`.
- **One turn at a time.** A concurrent turn gets `SessionBusy`. `If-Match` with the expected turn count makes retries safe: a turn is never added twice.
- **Only successful turns count.** A failed, cancelled, or interrupted turn leaves the history unchanged.
- **Inputs and outputs only.** Tool results are not kept, so a prompt injection in one tool result cannot steer later turns.
- **Streaming.** With `Accept: text/event-stream`, text arrives as it is written, followed by the validated output.
- **Retention.** Sessions expire after their TTL and can be read or deleted through `/v1/sessions`.

Sessions need a session store (Redis or PostgreSQL). Without one, an agent that enables sessions is not deployed, and a caller can still hold a conversation by sending earlier turns in its own input.

## Tools

Each tool has a description and exactly one target:

| Target | Resolves to |
|---|---|
| `agent` | A peer agent's interface and version, at its stable Service address. |
| `service` | An ordinary Kubernetes Service operation: port, method, path, and contract. |
| `mcp` | One named tool on an existing MCP server. |
| `local` | A trusted handler packaged in the runner image (Python functions for the built-in runner). |

Each `mcp` target maps one agent tool to one MCP tool. The agent sees only the tools it was granted, not everything a server offers. Large data moves between agents as references to object storage, not inside the JSON.

!!! note "A tool gives an address, not access"
    Declaring a tool tells the agent where to call. Whether the call is allowed is decided by the destination's `allowedCallers`. See [Security](security.md).

## Workflows

Tools describe what an agent *may* call; the agent decides at runtime. When steps *must* run in a fixed order, in parallel, or with approval, use a [Flow](flows.md), or have any workflow engine call agent interfaces like any other service.
