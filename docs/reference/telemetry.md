# Telemetry

Concept: [Gate](../concepts/gate.md)

## Metrics

On port 9090 at `/metrics`, admitted only from the namespaces in the chart value `agents.metricsNamespaces` (default `monitoring`). The chart value `agents.podMonitor.enabled` adds a PodMonitor that labels them with `agent`, and one for the generated model and egress gateways, whose requests name the calling agent themselves; `dashboards.enabled` adds a Grafana dashboard as a ConfigMap for the Grafana sidecar.

| Metric | Meaning |
|---|---|
| `crewkube_gate_calls_total`, `crewkube_gate_call_duration_seconds` | Calls by interface, version, and result. |
| `crewkube_gate_calls_in_flight`, `crewkube_gate_concurrency_limit` | Calls running now and the replica's limit. `blueprints/hello-agent/autoscaling.yaml` scales on calls in flight (needs a custom metrics adapter). |
| `crewkube_gate_async_runs_queued` | Asynchronous runs waiting for a replica. |
| `crewkube_gate_model_retries_total`, `crewkube_gate_model_breaker_open` | Retries after a provider `429`, and whether the circuit breaker is open. |
| `crewkube_gate_model_answers_total` | Model answers by requested and served model. |
| `crewkube_gate_memory_calls_total` | Memory tool calls by memory and operation (`search`, `save`, `forget`). |
| `crewkube_gate_adapter_calls_total` | Calls that arrived over the MCP or A2A adapter, by `adapter` (`mcp`, `a2a`) and the HTTP `status` of the interface route they map to. |
| `crewkube_gate_approvals_total` | Answered [tool approvals](../concepts/tools.md#approval) by tool and decision (`approved`, `rejected`, `timedOut`). |
| `crewkube_gate_cost_total` | Cost of the agent's own model answers in the cluster's currency: estimated from the model's pricing, or as a model gateway reports it. Peer agents count their own. |
| `crewkube_decisions_total` | Decisions by interface, version, option, and `unsure`. |
| `crewkube_guardrail_decisions_total` | Guardrail matches by point, check, and action. |
| `crewkube_gate_session_turns_total` | Session turns appended, by interface, version, and `turn`: `first` starts a session, `later` continues one. |
| `crewkube_gate_policy_applied`, `crewkube_gate_policy_reload_errors_total` | The digest of the AgentPolicy settings the replica applies, and policy files it refused as invalid. |
| `crewkube_model_gateway_requests_total`, `crewkube_model_gateway_request_duration_seconds` | Requests through the model gateway. |

The operator serves its own metrics on port 8443 at `/metrics` over HTTPS; each scrape must be authorized, so bind the ClusterRole `crewkube-metrics-reader` to Prometheus' ServiceAccount. The chart value `operator.metrics.serviceMonitor.enabled` adds a ServiceMonitor for them.

| Metric | Meaning |
|---|---|
| `crewkube_evaluation_passed`, `crewkube_evaluation_pass_rate` | The last finished run of each [AgentEvaluation](agentevaluation.md), by `namespace`, `evaluation`, and the evaluated `agent`: `1` if it met its thresholds, and the share of cases that passed. Only the leader replica reports them. |
| `crewkube_agent_policy_compliant` | Each Agent covered by an [AgentPolicy](agentpolicy.md), by `namespace` and `agent`: `1` if it complies, `0` if it violates a rule. Agents without a policy have no series. |

The dashboard shows calls, latency, concurrency, queued runs, models, cost, decisions, guardrails, sessions, tool approvals, memory calls, egress gateway requests, MCP and A2A adapter calls, policies, and evaluations, filtered by namespace and agent. For the agent graph and single run timelines, use the plugin's read-only [`kubectl crewkube dashboard`](kubectl-plugin.md).

## Traces

With OpenTelemetry (GenAI semantic conventions) when the chart value `agents.otlpEndpoint` names an OTLP/HTTP collector. Model calls record the requested and the served model.

## Audit log

One line per call from the gate (`"msg":"audit"`): agent, revision, interface, version, caller, run ID, status, error code, duration, model calls, tool calls, skills loaded, the digest of the tool definitions per ToolProvider (`toolDefinitions`), requested and served model, guardrail decisions, and the cost of the agent's own model answers with the chart's currency (`cost`, `currency`). Never the input, output, or user context; never sampled.
