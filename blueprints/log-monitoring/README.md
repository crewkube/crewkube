# Log monitoring with Loki and Grafana

**Use case.** When an alert fires, an agent reads the related logs, explains what happened, decides how urgent it is, and posts a summary for the on-call team, before anyone has opened a dashboard.

**Shows.**

- Events: Alertmanager's webhook arrives as a CloudEvent and starts an asynchronous run; a redelivered notification is the same run
- A caller in the agent's namespace: `alert-relay` forwards Alertmanager's webhook with its own ServiceAccount token, so Alertmanager needs no Kubernetes identity
- Two `service` tools: `queryLogs` (a LogQL query, in front of Loki) and `postSummary` (the team's notifier)
- A decision interface for the urgency (`page`, `ticket`, `ignore`) with a reason, and the timeline of each run
- The agent's own metrics in the chart's Grafana dashboard

**Needs.** CrewKube v0.3. In the folder, `stand-ins.yaml` replaces Loki's query service and the notifier, so the blueprint runs without them.

## Run it

```sh
kubectl apply -k blueprints/log-monitoring
kubectl apply -n observability -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n observability wait agent/log-monitor --for=condition=Ready --timeout=2m
```

Send a notification as Alertmanager would. The relay accepts posts only from the `monitoring` namespace, so this posts from inside the relay's Pod:

```sh
kubectl -n observability exec deploy/alert-relay -- wget -qO- --header "Content-Type: application/json" \
  --post-data '{"status":"firing","alerts":[{"labels":{"alertname":"HighErrorRate","app":"checkout"},"annotations":{"summary":"5xx above 20 %"},"startsAt":"2026-12-25T09:14:00Z"}]}' \
  http://127.0.0.1:8080/cgi-bin/alert
```

```text
forwarded 9b0d6c1e...
```

The relay's notification is an asynchronous run of the agent. Its result and its timeline are in the run:

```sh
kubectl -n observability get agentruns
kubectl -n observability get agentrun <name> -o jsonpath='{.status.output}{"\n"}{.status.timeline[*].tool}{"\n"}'
```

```text
{"decision":"page","reason":"checkout cannot reach orders-db since 09:14 because the database shut down; checkout requests fail."}
queryLogs postSummary
```

The stand-ins log what reached them: `kubectl -n observability logs deploy/stand-ins`.

## Connect Alertmanager and Loki

- **Alertmanager.** Add a receiver that posts to the relay, and route the alerts the agent should see to it:

    ```yaml
    receivers:
      - name: log-monitor
        webhook_configs:
          - url: http://alert-relay.observability/cgi-bin/alert
            send_resolved: false
    ```

    If Alertmanager runs in another namespace than `monitoring`, change the relay's NetworkPolicy: whoever can post to the relay can start runs.

- **Loki.** Replace the `log-query` stand-in with a small service in front of Loki that takes `{query, since}`, calls Loki's `/loki/api/v1/query_range`, and answers `{lines}`. An MCP server for Loki works as well, as a `ToolProvider` and an `mcp` tool.
- **Notifier.** Point `postSummary` at your chat webhook service, or a service that opens an incident.
- **Grafana.** Install the chart with `dashboards.enabled=true` and `agents.podMonitor.enabled=true`: the "CrewKube agents" dashboard shows the agent's calls, decisions, and latency next to your logs.

## Adapt it

- **Knative Eventing or Argo Events** in place of the relay: they post CloudEvents with their own ServiceAccount, which you list in `allowedCallers` (see [Events](https://crewkube.com/concepts/interfaces/#runs)).
- **More urgency levels.** Add an option to `decision.options`; that is a new interface version, as callers may act on the decision.
- **A person decides.** Make the agent a step of a `Flow` with an approval, as in the incident-flow blueprint, when a page needs a second opinion.
- **Limits.** `maxToolCalls: 6` stops a model that keeps narrowing its query; raise it for harder investigations.
