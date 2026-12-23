# Telemetry

## Metrics

On port 9090 at `/metrics`, admitted only from the namespaces in the chart value `agents.metricsNamespaces` (default `monitoring`). The chart value `agents.podMonitor.enabled` adds a PodMonitor that labels them with `agent`; `dashboards.enabled` adds a Grafana dashboard as a ConfigMap for the Grafana sidecar.

| Metric | Meaning |
|---|---|
| `crewkube_gate_calls_total`, `crewkube_gate_call_duration_seconds` | Calls by interface, version, and result. |
| `crewkube_gate_calls_in_flight`, `crewkube_gate_concurrency_limit` | Calls running now and the replica's limit. `blueprints/hello-agent/autoscaling.yaml` scales on calls in flight (needs a custom metrics adapter). |
| `crewkube_gate_async_runs_queued` | Asynchronous runs waiting for a replica. |
| `crewkube_gate_model_retries_total`, `crewkube_gate_model_breaker_open` | Retries after a provider `429`, and whether the circuit breaker is open. |
| `crewkube_gate_model_answers_total` | Model answers by requested and served model. |
| `crewkube_decisions_total` | Decisions by interface, version, option, and `unsure`. |
| `crewkube_guardrail_decisions_total` | Guardrail matches by point, check, and action. |
| `crewkube_model_gateway_requests_total`, `crewkube_model_gateway_request_duration_seconds` | Requests through the model gateway. |

## Traces

With OpenTelemetry (GenAI semantic conventions) when the chart value `agents.otlpEndpoint` names an OTLP/HTTP collector. Model calls record the requested and the served model.

## Audit log

One line per call from the gate (`"msg":"audit"`): agent, revision, interface, version, caller, run ID, status, error code, duration, model calls, tool calls, skills loaded, the digest of the tool definitions per ToolProvider (`toolDefinitions`), requested and served model, and guardrail decisions. Never the input, output, or user context; never sampled.
