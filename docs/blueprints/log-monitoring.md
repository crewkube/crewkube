# Log monitoring with Loki and Grafana

!!! info "Planned for v0.3"
    Events arrive in v0.3; asynchronous runs and service tools exist since v0.2. The YAML is illustrative.

An alert tells you *that* something is wrong, rarely *why*. The on-call engineer opens Grafana, searches the logs in Loki, and pieces together what happened. An agent can do that first pass for every alert: read the logs around it, explain the likely cause, rate the severity, and post a summary to the team channel, before anyone has opened a dashboard.

<figure markdown="span" id="figure-15-1">
  ![Log monitoring: an application writes logs to Loki; Alertmanager fires an alert, and the event system delivers it as a CloudEvent to the log-monitor agent; the agent queries the logs through a tool, rates the severity, and posts a summary through a notifier service; its model is reached through the model gateway; Grafana shows the logs and the agent metrics](../assets/diagrams/blueprint-log-monitoring.svg)
  <figcaption>Figure 15.1 · Alerts start the agent; it reads the logs and reports</figcaption>
</figure>

## What you build

- An **Agent** `log-monitor` with one asynchronous interface, `investigate`, that takes an alert and returns a summary and a severity.
- Two **tools**: `queryLogs`, a small `log-query` service in front of Loki that runs a LogQL query for a time range, and `postSummary`, the team's existing notifier service.
- An **event route**: Alertmanager sends its webhook to Argo Events or Knative Eventing, which posts each alert as a CloudEvent to the agent. CrewKube has no broker of its own.
- A **ModelProvider** for a hosted model; its key stays in the generated model gateway.

## The agent

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: log-monitor
  namespace: observability
spec:
  instructions: |
    You investigate alerts. Query the logs of the affected service around the
    time the alert started, find the first error and its likely cause, and
    post a short summary for the on-call engineer. Never guess beyond the logs.
  model:
    provider: anthropic
    name: claude-sonnet-5-5
  interfaces:
    - name: investigate
      version: v1
      inputSchema:
        type: object
        required: [alertname, service, startsAt]
        properties:
          alertname:
            type: string
          service:
            type: string
          startsAt:
            type: string
            format: date-time
      outputSchema:
        type: object
        required: [severity, summary]
        properties:
          severity:
            enum: [low, high, critical]
          summary:
            type: string
          firstError:
            type: string
      allowedCallers:
        - serviceAccount: alert-events      # the event system's sensor
  tools:
    - name: queryLogs
      description: Run a LogQL query against Loki for a time range.
      target:
        service:
          serviceRef:
            name: log-query
            port: http
          method: POST
          path: /query
          inputSchema:
            type: object
            required: [query, start, end]
            properties:
              query:
                type: string
              start:
                type: string
              end:
                type: string
    - name: postSummary
      description: Post a summary to the on-call channel.
      target:
        service:
          serviceRef:
            name: notifier
            port: http
          method: POST
          path: /v1/messages
          inputSchema:
            type: object
            required: [text]
            properties:
              text:
                type: string
  limits:
    budget:
      maxToolCalls: 10
```

The event system calls `POST /v1/interfaces/investigate/v1` with `Prefer: respond-async`. A redelivered alert returns the existing run instead of starting a second one.

## What happens

1. An error rate rises in your app; Alertmanager fires `HighErrorRate` for the `checkout` service.
2. The event system posts the alert as a CloudEvent. The gate checks the caller, validates the input, and starts an asynchronous run.
3. The agent queries the logs, for example `{app="checkout"} |= "error"` for the ten minutes before the alert, and narrows the query until it finds the first error.
4. It posts a summary such as *"checkout: database connection pool exhausted since 14:02, after the 14:00 deploy; 38 % of requests fail. Severity: critical."*
5. The run's [timeline](../concepts/interfaces.md#timeline-and-run-events) shows every query and the post. Grafana shows the alert next to the agent's own metrics: runs, duration, tool calls, and tokens.

The tool limit keeps a confused model from querying forever, and the gate counts every query against it.

## Concepts used

[Events](../concepts/interfaces.md#runs) · [Tools](../concepts/tools.md) · [Gate](../concepts/gate.md) · [Models](../concepts/models.md) · [Security](../concepts/security.md)
