# Runs and events

Built in · needs nothing more than the chart. Events need an event system such as Knative Eventing or Argo Events.
{ .ck-tier }

Every call is a **run** with an ID, returned in the `Crewkube-Run-Id` header and visible in traces.

<figure markdown="span" id="figure-11-1">
  ![Synchronous and asynchronous invocation through the gate](../assets/diagrams/invocation.svg)
  <figcaption>Figure 11.1 · Synchronous and asynchronous runs</figcaption>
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

If a Pod dies during a synchronous run, the caller can receive a connection error with an unknown outcome. An asynchronous run that had started is marked `Interrupted` and retains its recorded tool calls; with a PostgreSQL run store and a runner that saves checkpoints, its caller can resume it from the last one.

## Timeline and run events

Every run has a **timeline**: what happened, in order and with times. It lists status changes, each tool call with its target, status, and duration, [approvals](tools.md#approval), and the run IDs of calls to peer agents. Payloads never appear in it. An asynchronous run keeps its timeline in the run store; a synchronous run's timeline is its trace.

To follow a long run as it happens, stream its timeline:

```http
GET /v1/runs/{id}/events
Accept: text/event-stream
```

Each entry arrives as a `timeline` event whose `id` is its position, and a final `result` event carries the status and the output or error. After a dropped connection, `Last-Event-ID` continues where the stream stopped, from any replica. A progress view in a UI or a waiting Flow step needs no polling.

## Events

<figure markdown="span" id="figure-11-2">
  ![Event sources reach agents through existing event systems as CloudEvents over HTTP](../assets/diagrams/event-driven-agents.svg)
  <figcaption>Figure 11.2 · Events start asynchronous runs</figcaption>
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

## Schedules

An `AgentTrigger` calls an interface on a schedule, as its own caller:

```yaml
apiVersion: crewkube.com/v1beta1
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

Reference: [AgentRun](../reference/agentrun.md), [AgentTrigger](../reference/agenttrigger.md), [HTTP API: runs](../reference/http-api.md).

[Next: State and memory](memory.md){ .md-button .md-button--primary }
