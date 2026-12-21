# Log monitoring with Loki and Grafana

> Placeholder: the code follows once v0.3 is implemented.

**Use case.** When an alert fires, an agent reads the related logs in Loki, explains what happened, rates the severity, and posts a summary.

**Shows.**

- Events: Alertmanager sends the alert, delivered as a CloudEvent to an asynchronous interface (through Argo Events or Knative Eventing)
- A small `log-query` service in front of Loki as a `service` tool (a LogQL query over a time range); an MCP server for Loki would work the same way as an `mcp` tool
- A decision interface for severity, and the timeline of each run
- Grafana dashboards for the agent's own metrics

**Planned files.** `loki-stack.yaml` (Loki, Grafana, Alertmanager for kind), `log-query/` (the small query service), `event-source.yaml`, `agent.yaml`, `demo-app.yaml` (an app that produces failing logs), `README.md`.

**Needs.** v0.3.
