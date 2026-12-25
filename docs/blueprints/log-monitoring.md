# Log monitoring with Loki and Grafana

!!! info "Runs on v0.3"
    Ready to run: the YAML, an alert relay, and stand-ins for the log query service and the notifier are in the repository folder `blueprints/log-monitoring`.

An alert tells you *that* something is wrong, rarely *why*. The on-call engineer opens Grafana, searches the logs in Loki, and pieces together what happened. An agent can do that first pass for every alert: read the logs around it, explain the likely cause, decide how urgent it is, and post a summary to the team channel, before anyone has opened a dashboard.

<figure markdown="span" id="figure-15-1">
  ![Log monitoring: an application writes logs to Loki; Alertmanager fires an alert, and the event system delivers it as a CloudEvent to the log-monitor agent; the agent queries the logs through a tool, rates the severity, and posts a summary through a notifier service; its model is reached through the model gateway; Grafana shows the logs and the agent metrics](../assets/diagrams/blueprint-log-monitoring.svg)
  <figcaption>Figure 15.1 Â· Alerts start the agent; it reads the logs and reports</figcaption>
</figure>

## What you build

- An **Agent** `log-monitor` with a [decision interface](../concepts/interfaces.md#decisions) `investigate`: an Alertmanager notification in, one of `page`, `ticket`, or `ignore` and a reason out.
- Two **tools**: `queryLogs`, a small `log-query` service in front of Loki that runs a LogQL query, and `postSummary`, the team's notifier.
- An **event route**: Alertmanager posts its webhook to `alert-relay`, a dozen lines of shell in the agent's namespace that forwards it as a CloudEvent with its own ServiceAccount token. Argo Events or Knative Eventing can take its place. CrewKube has no broker of its own.
- A **ModelProvider** for the model; a hosted provider's key stays in the generated model gateway.

## The agent

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: log-monitor
  namespace: observability
spec:
  instructions: |
    You are on call for the platform team. You get an Alertmanager notification. For each alert,
    query the logs of the affected app around the alert's start time with queryLogs, using LogQL
    such as {app="checkout"} |= "error". Find the first error and its likely cause.
    Then post a summary for the on-call channel with postSummary: what happened, since when,
    the likely cause, and the next step, in four sentences at most.
    Decide page only when users are affected now.
  model:
    provider: model
    name: qwen3:4b
  interfaces:
    - name: investigate
      version: v1
      description: Explain an Alertmanager notification from the logs and rate its urgency.
      inputSchema:
        type: object
        required: [status, alerts]
        properties:
          status:
            type: string
          alerts:
            type: array
            maxItems: 50
            items:
              type: object
              properties:
                labels:
                  type: object
                annotations:
                  type: object
                startsAt:
                  type: string
      decision:
        options:
          page: Users are affected now; wake the on-call engineer
          ticket: Needs a fix in working hours
          ignore: Noise, or already resolved
        reason: true
      allowedCallers:
        - serviceAccount: alert-relay
  tools:
    - name: queryLogs
      description: Run a LogQL query over the last minutes and get the matching log lines, oldest first.
      target:
        service:
          serviceRef:
            name: log-query
            port: 80
          path: /cgi-bin/query
          inputSchema:
            type: object
            required: [query]
            properties:
              query:
                type: string
                description: A LogQL query, such as {app="checkout"} |= "error"
              since:
                type: string
                description: How far back, such as 30m. Default 30m.
          outputSchema:
            type: object
            required: [lines]
    - name: postSummary
      description: Post the summary to the on-call channel.
      target:
        service:
          serviceRef:
            name: notifier
            port: 80
          path: /cgi-bin/post
          inputSchema:
            type: object
            required: [text]
            properties:
              text:
                type: string
                maxLength: 2000
  limits:
    budget:
      maxDuration: 2m
      maxToolCalls: 6
```

A CloudEvent is an asynchronous run without a `Prefer` header. The relay sets the event ID from the notification's content, so a redelivered notification returns the existing run instead of starting a second one.

## What happens

1. An error rate rises in your app; Alertmanager fires `HighErrorRate` for `checkout` and posts the notification to the relay.
2. The relay forwards it as a CloudEvent. The gate checks the caller, validates the input, answers `202 Accepted`, and starts an asynchronous run.
3. The agent queries the logs, for example `{app="checkout"} |= "error"`, and finds the first error: checkout cannot reach its database since it shut down.
4. It posts a summary for the on-call channel and decides `page`, with the reason.
5. The run's [timeline](../concepts/interfaces.md#timeline-and-run-events) shows every query and the post. The chart's Grafana dashboard shows the agent's runs, decisions, and latency next to your logs.

The tool limit keeps a confused model from querying forever, and the gate counts every query against it.

## Concepts used

[Events](../concepts/interfaces.md#runs) · [Decisions](../concepts/interfaces.md#decisions) · [Tools](../concepts/tools.md) · [Gate](../concepts/gate.md) · [Models](../concepts/models.md) · [Telemetry](../reference/telemetry.md)
