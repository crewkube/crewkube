# Telemetry

- **Metrics** on port 9090 at `/metrics`, admitted only from the namespaces in the chart value `agents.metricsNamespaces` (default `monitoring`): `crewkube_gate_calls_total`, `crewkube_gate_call_duration_seconds`, `crewkube_gate_calls_in_flight`; the model gateway adds `crewkube_model_gateway_requests_total` and `crewkube_model_gateway_request_duration_seconds`.
- **Traces** with OpenTelemetry (GenAI semantic conventions) when the chart value `agents.otlpEndpoint` names an OTLP/HTTP collector.
- **Audit log**: one line per call from the gate (agent, revision, interface, caller, run ID, status, error code, duration, model calls, skills loaded), never the input or output, never sampled.
