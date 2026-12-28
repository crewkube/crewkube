# Interfaces

An **interface** is an operation an agent offers to callers: what the agent can be asked to do. It is the inbound side of an agent. The outbound side, what the agent may call, is its [tools](tools.md).

<figure markdown="span" id="figure-3-1">
  ![Callers such as microservices, flows, and peer agents reach an agent only through its named, versioned interfaces](../assets/diagrams/interface-overview.svg)
  <figcaption>Figure 3.1 · Callers reach an agent only through its interfaces</figcaption>
</figure>

## Interfaces and tools

Interfaces and tools mirror each other, but they are different things with different owners:

| | Interface | Tool |
|---|---|---|
| Direction | Inbound: what callers may ask this agent | Outbound: what this agent may call |
| Declared in | `spec.interfaces` | `spec.tools` |
| Who decides to use it | The caller | The agent's model, at run time |
| Contract | Name, version, input schema, output schema | Name, description, and exactly one target |
| Access is granted by | This agent's `allowedCallers` | The destination; declaring a tool gives an address, not access |

A call from one agent to another is both: a tool of the caller that targets an interface of the callee.

## Define an interface

Each interface has a name, a version, input and output schemas, optional instructions for this operation, and a list of allowed callers. Callers address the name and the version:

```http
POST /v1/interfaces/{name}/{version}
Content-Type: application/json
```

`/v1` is the version of the CrewKube runtime API; `{name}/{version}` is your business contract. The body is the input as your schema describes it, and the response is the output, nothing wrapped around it. The caller's token, the [user context](security.md#user-context), and the budget travel in headers. Any software that can send HTTP can call an agent: microservices, CronJobs, CI pipelines, event systems, and workflow engines.

```yaml
interfaces:
  - name: classify
    version: v1
    inputSchema:
      type: object
      required: [title]
      properties:
        title:
          type: string
    outputSchema:
      type: object
      required: [severity]
      properties:
        severity:
          enum: [low, high, critical]
    allowedCallers:
      - serviceAccount: support-api
```

- **Schemas** are JSON Schema 2020-12. Input is validated before the agent sees it, output before the caller does.
- **Shared contracts (v0.3).** When several agents, or a service, implement the same operation, put its schemas in an `InterfaceContract` and write `contract: <name>` on the interface instead of the schemas. Every implementation then has the same schemas, and a Flow that routes between them knows the output it gets. A contract version is a promise like an interface version: an incompatible edit is applied by no agent.
- **Versions are promises.** An incompatible change to an existing version is refused, and the agent's status says why. Publish a new version, migrate callers, then remove the old one.
- **Callers.** Only callers listed in `allowedCallers` get through. See [Security](security.md).
- **Discovery.** Every agent serves `GET /v1/interfaces`, `GET /v1/interfaces/{name}/{version}`, and a generated OpenAPI document at `GET /v1/openapi.json`, so you can generate clients. Authenticate discovery requests as you would an invocation. Discovery exposes only the interfaces the caller may invoke. To see every interface in a namespace, `kubectl crewkube catalog` prints the **interface catalog** (v0.2): one OpenAPI document for all agents and flows, ready to import into a developer portal such as Backstage.
- **Errors** use RFC 9457 problem details with stable codes such as `InvalidInput`, `Forbidden`, `DeadlineExceeded`, and `BudgetExceeded`. `Interrupted` and `Cancelled` are states of stored asynchronous runs. When an agent is busy it answers `503` or `429` with `Retry-After` at once, instead of timing out.

!!! note "Structure, not truth"
    A schema guarantees that a response has the expected structure. It does not guarantee that the content is correct. Measure correctness with an [AgentEvaluation](../reference/agentevaluation.md): a dataset of cases with mocked tools and thresholds, run again on every new revision.

## Decisions

Many agents only decide: route a ticket, check whether an expensive step should run, approve or flag, pick a severity. A **decision interface** says so directly: list the options, and CrewKube builds the output schema, the prompt, and the metrics.

```yaml
interfaces:
  - name: decide
    version: v1
    inputSchema:
      type: object
      required: [title]
      properties:
        title:
          type: string
        errorRate:
          type: number
    decision:                       # instead of outputSchema
      options:
        escalate: A person must look at it now
        auto-resolve: A known issue with an automatic fix
        ignore: Noise; no action needed
      reason: true                  # add a short reason; default false
      examples:                     # optional; at most 20
        - input:
            title: Disk full on db-1
            errorRate: 0.4
          decision: escalate
      minConfidence: 0.8            # optional
      whenUnsure: escalate          # required with minConfidence
```

A successful response contains one of the options. This example includes the optional confidence:

```json
{ "decision": "escalate", "reason": "Error rate above 30 % on a database host", "confidence": 0.93, "unsure": false }
```

- **Options with descriptions.** The descriptions tell the model what each option means. Keep the list short; small models do best with fewer than 10.
- **Examples** show the model typical inputs and the right decision. They help small models most.
- **Confidence** comes from the model's token probabilities, not from asking the model, because models are bad at judging their own certainty. The gate omits `confidence` when the selected provider, model, and structured-output mode do not supply usable token probabilities. For an option of several tokens, it is the probability of the whole option. OpenAI and vLLM return token probabilities; Anthropic and Ollama do not. `openai` and `azure-openai` providers have them; declare them on an `openai-compatible` provider with `capabilities: [tokenProbabilities]`.
- **When unsure.** With `minConfidence`, a decision below the threshold becomes `whenUnsure`, marked `unsure: true`. On a model without token probabilities, `minConfidence` is refused when you apply the Agent, so a decision is never unsure on every call.
- **Versions.** Adding or renaming an option needs a new interface version, because callers and [flows](flows.md#patterns) may not handle it.
- **Metrics** count every decision per option, so a dashboard shows how often each outcome happens.
- **Accuracy.** An [AgentEvaluation](../reference/agentevaluation.md) with `decision` assertions reports the share of right decisions and a confusion matrix per option.

Small models served inside the cluster, such as Qwen3 4B on vLLM or Ollama, are candidates for bounded decisions; `examples` help them most. Verify accuracy and confidence support on your selected configuration. The model request is sent to the configured in-cluster endpoint. Data locality also depends on that endpoint and on tool and telemetry destinations. See [Small and local models](models.md#small-and-local-models).

### Artifacts

A report, an image, or a generated file does not belong in a JSON body, which is at most 1 MiB. From v0.5, an interface marks such a field with `"format": "crewkube-artifact"`; the runner writes the file through its gate, and the output carries a reference with its size and digest. The caller downloads the file through the agent, which checks it is the caller's run, and may pass the reference on to another agent unchanged. Files live in the namespace's S3-compatible [StateStore](../reference/statestore.md#artifacts) for 7 days. See [Artifacts](../reference/http-api.md#artifacts).

### Other protocols

Adapters for MCP and A2A expose the same interfaces with the same authorization, so MCP and A2A clients can call an agent without a second contract. From v0.5, every agent speaks [A2A](../reference/http-api.md#a2a) at `/a2a` (an interface version is a skill of its agent card, an async run is a task, a session is a context) and [MCP](../reference/http-api.md#mcp) at `/mcp` (an interface version is a tool).

<figure markdown="span" id="figure-3-2">
  ![HTTP, MCP, and A2A clients share one canonical contract through the gate](../assets/diagrams/protocol-adapters.svg)
  <figcaption>Figure 3.2 · One contract, several protocols</figcaption>
</figure>

## Guardrails

!!! info "In v0.3"
    Built-in checks, CEL rules, and guard agents, on input, output, and tool results. Guardrails required by an AgentPolicy follow with policies.

Schemas check structure. **Guardrails** check content: personal data in an input, a leaked secret in an output, a business rule on a typed result. The CrewKube gate enforces them, whichever runner the agent uses.

```yaml
interfaces:
  - name: answer
    version: v1
    guardrails:
      input:
        - check: pii                 # built in
          action: redact
        - agent: prompt-guard        # a guard agent; interface check/v1 by default
      toolResults:
        - agent: prompt-guard        # where prompt injection enters
      output:
        - check: secrets
          action: block
        - cel: "self.refund.amount <= 500"
```

- **Built-in checks** (`check`) need no model call: `secrets` (private keys, tokens, API keys), `pii` (email addresses, phone numbers, IBANs, card numbers, IP addresses), `size`, and `denylist`. `redact` replaces a match with `[REDACTED:<type>]`.
- **CEL rules** (`cel`) state business rules on typed input or output, which free-text guardrails cannot do exactly.
- **Guard agents** (`agent`) handle model-based checks such as prompt injection: any agent whose interface returns `{allow, reason}`. The gate posts the checked value to it as the agent, so the guard admits it in `allowedCallers`. A guard blocks or flags, never redacts; one that does not answer blocks. Its calls are counted apart from the call's budget.
- **Tool results** (`toolResults`) are checked before the runner sees them. A blocked result reaches the runner as a `GuardrailViolation` tool error, so the model can go on without it.
- **Actions.** `block` (the default) stops the call with `GuardrailViolation` for an input or `OutputBlocked` for an output. `redact` replaces matches for built-in checks. The gate revalidates the transformed payload before passing it on. `flag` only records it. Every decision is recorded with the run.

!!! warning "Guardrails lower risk; they are not a security boundary"
    A classifier can miss an attack. What an agent can reach is limited by [authorization, credentials, and budgets](security.md).

A namespace admin can require guardrails for many agents at once with an [AgentPolicy](policies.md).

An interface with a `block` or `redact` output guardrail sends only the checked final output. Otherwise, streamed deltas are provisional.

## Runs

Every call is a **run** with an ID, returned in the `Crewkube-Run-Id` header and visible in traces.

<figure markdown="span" id="figure-3-3">
  ![Synchronous and asynchronous invocation through the gate](../assets/diagrams/invocation.svg)
  <figcaption>Figure 3.3 · Synchronous and asynchronous runs</figcaption>
</figure>

=== "Synchronous"

    The response carries the output. Fits short tasks such as classifying a document.

=== "Asynchronous"

    For tasks that take minutes, ask for an asynchronous run:

    ```http
    POST /v1/interfaces/analyze/v1
    Prefer: respond-async
    Idempotency-Key: incident-4711
    ```

    The agent answers `202 Accepted` with a run ID. Only the caller that started a run can read it. Read status and output with `GET /v1/runs/{id}` from any replica, and cancel with `POST /v1/runs/{id}:cancel`. Sending the same idempotency key again returns the same run.

=== "Events (v0.3)"

    <figure markdown="span" id="figure-3-4">
      ![Event sources reach agents through existing event systems as CloudEvents over HTTP](../assets/diagrams/event-driven-agents.svg)
      <figcaption>Figure 3.4 · Events start asynchronous runs</figcaption>
    </figure>

    Event systems such as Knative Eventing, Argo Events, or a KEDA-scaled consumer post CloudEvents to an interface as asynchronous runs. They call like any other caller: with a Kubernetes ServiceAccount token, admitted by `allowedCallers`. A CloudEvent in binary mode is acknowledged with `202 Accepted` and needs no `Prefer` header; its data is the input. The gate deduplicates by event source and ID within the authenticated caller and interface version, so a redelivered event returns its run. CrewKube has no message broker of its own, and none of these systems is required: without one, call the interface over HTTP.

    **Knative Eventing.** Turn on its OIDC sender identity (`authentication-oidc: enabled` in the ConfigMap `config-features` of `knative-eventing`), and give the sink the namespace audience. Each source, trigger, or subscription then gets a ServiceAccount of its own, named in its `status.auth.serviceAccountName`; admit that one:

    ```yaml
    apiVersion: sources.knative.dev/v1
    kind: PingSource
    metadata:
      name: alerts
      namespace: support
    spec:
      schedule: "*/5 * * * *"
      contentType: application/json
      data: '{"prompt":"Check the queue"}'
      sink:
        uri: http://checker.support.svc/v1/interfaces/ask/v1
        audience: crewkube.com/support
    ```

    The agent then lists `serviceAccount: <status.auth.serviceAccountName>` in `allowedCallers`. For a schedule alone, an `AgentTrigger` needs no event system.

    **Argo Events, Alertmanager, and other senders** must send a ServiceAccount token of the agent's namespace with the audience `crewkube.com/<namespace>`. A sender that cannot mount a projected token, such as an Argo Events HTTP trigger (it reads headers from Secrets) or Alertmanager in another namespace, posts through a small relay in the agent's namespace that adds its own token and forwards the body as a CloudEvent. The [log monitoring](../blueprints/log-monitoring.md) blueprint has one, a shell script of a dozen lines; restrict who may post to it with a NetworkPolicy, since whoever reaches it starts runs.

=== "Schedules (v0.3)"

    An `AgentTrigger` calls an interface on a schedule, as its own caller:

    ```yaml
    apiVersion: crewkube.com/v1alpha1
    kind: AgentTrigger
    metadata:
      name: nightly-report
    spec:
      schedule: "0 6 * * *"
      target:
        agent: report-writer
        interface: daily-report
        version: v1
      input:
        day: "${trigger.scheduledTime}"
    ```

    CrewKube runs it as a CronJob. Each scheduled time starts one asynchronous run, also when the Job is retried, and the next time is skipped while a run is still going. The agent admits the trigger like any caller, with `trigger: nightly-report` in `allowedCallers`.

If a Pod dies during a synchronous run, the caller can receive a connection error with an unknown outcome. An asynchronous run that had started is marked `Interrupted` and retains its recorded tool calls; with a PostgreSQL run store and a runner that saves checkpoints, its caller can resume it from the last one.

### Timeline and run events

Every run has a **timeline**: what happened, in order and with times. It lists status changes, each tool call with its target, status, and duration, [approvals](tools.md#approval), and the run IDs of calls to peer agents. Payloads never appear in it. An asynchronous run keeps its timeline in the run store; a synchronous run's timeline is its trace.

To follow a long run as it happens, stream its timeline:

```http
GET /v1/runs/{id}/events
Accept: text/event-stream
```

Each entry arrives as a `timeline` event whose `id` is its position, and a final `result` event carries the status and the output or error. After a dropped connection, `Last-Event-ID` continues where the stream stopped, from any replica. A progress view in a UI or a waiting Flow step needs no polling.

## Sessions

Many agents are talked to, not just called. With a **session**, each turn sees the earlier turns. The CrewKube gate keeps the conversation in a session store, so the runner stays stateless and any replica can answer any turn.

<figure markdown="span" id="figure-3-5">
  ![Sessions: the gate loads and appends history in a session store; the runner stays stateless](../assets/diagrams/sessions.svg)
  <figcaption>Figure 3.5 · The gate keeps the conversation</figcaption>
</figure>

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
Crewkube-Session-Id: 3f9c0a6e1b7d4c25a8e2f0b9d6c1e473
If-Match: "4"
```

<figure markdown="span" id="figure-3-6">
  ![One session turn: check the owner, lock, load the history, run, validate, append, unlock](../assets/diagrams/session-sequence.svg)
  <figcaption>Figure 3.6 · One session turn</figcaption>
</figure>

- **Your sessions only.** A session belongs to the user in the user context (or to the calling service when there is no user). Another user with the same session ID gets `SessionNotFound`. For group conversations, a session can belong to the calling service instead ([Memory](memory.md#session-memory)).
- **One turn at a time.** A concurrent turn gets `SessionBusy`. `If-Match` with the expected turn count makes retries safe: a turn is never added twice.
- **Only successful turns count.** A failed, cancelled, or interrupted turn leaves the history unchanged.
- **Inputs and outputs only.** Raw tool results are omitted. An injection can still influence stored input, output, or session state and affect later turns.
- **Streaming.** With `Accept: text/event-stream`, text arrives as it is written, followed by the validated output ([below](#streaming)).
- **Retention.** Sessions expire after their TTL and can be read or deleted through `/v1/sessions`.
- **Session state.** An optional `stateSchema` lets the agent carry a small, validated state from turn to turn ([Memory](memory.md#session-memory)).

Sessions need a [StateStore](../reference/statestore.md) serving `sessions` (Redis or PostgreSQL) in the agent's namespace. Without a ready one, an agent that enables sessions is not deployed (`SessionStoreUnavailable`), and a caller can still hold a conversation by sending earlier turns in its own input. Session turns are synchronous. Headers, routes, and errors: [HTTP API](../reference/http-api.md#sessions).

### Streaming

A caller that sends `Accept: text/event-stream` gets the answer as a stream, on any synchronous interface:

```text
event: delta
data: {"text":"Your VPN client "}

event: delta
data: {"text":"needs a restart."}

event: output
id: 5
data: {"text":"Your VPN client needs a restart."}
```

Deltas are for display only: the `output` event carries the output, checked against the schema and the guardrails, and only it counts. On a session, its `id` is the turn count, like the `ETag`. A failure after the first delta ends the stream with an `error` event (a problem), and a session turn is then not added. A failure before it is a plain error response. Deltas need a runner with the `streaming` capability (the built-in runner streams over Chat Completions); a decision interface, an interface with a `block` or `redact` output guardrail, and a runner without the capability send only the `output` event.
