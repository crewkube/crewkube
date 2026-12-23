# SOC alert triage

**Use case.** Sort security alerts from a SIEM or an intrusion detection system into benign, suspicious, or incident, and send unsure ones to an analyst instead of guessing.

**Shows.**

- A decision interface with options `benign`, `suspicious`, `incident`
- `minConfidence` with `whenUnsure: suspicious`: below the threshold the answer is `suspicious` with `unsure: true`, so the model never guesses an incident away. Confidence is the model's token probability for the option, never a number the model writes
- An input guardrail that redacts credentials in alerts before the model sees them
- Alerts posted as asynchronous calls with an idempotency key (the alert ID), so a resent alert is triaged once
- The decision metric `crewkube_decisions_total{decision,unsure}` for the SOC dashboard

**Needs.** CrewKube v0.2, the `kubectl crewkube` plugin, and a model with token probabilities: OpenAI (`blueprints/models/openai-provider.yaml`) or an OpenAI-compatible server such as vLLM with `capabilities: [tokenProbabilities]` on its ModelProvider. Ollama does not return them; the Agent then reports `ConfidenceUnsupported`.

## Run it

```sh
kubectl apply -k blueprints/soc-alert-triage
kubectl apply -n soc -f blueprints/models/openai-provider.yaml   # see ../models for the key
kubectl -n soc wait agent/alert-triage --for=condition=Ready --timeout=2m

kubectl crewkube call alert-triage triage/v1 --caller siem -n soc \
  -f blueprints/soc-alert-triage/sample-alerts/leaked-key.json
```

```json
{"decision":"incident","reason":"An AWS access key was sent to an unknown paste site.","unsure":false,"confidence":0.97}
```

The gate's audit line records `guardrails: ["input/secrets:redact"]`; the model saw `[REDACTED:secret]` instead of the key.

## Adapt it

- Raise or lower `minConfidence`; watch `crewkube_decisions_total{unsure="true"}` to see how many alerts reach an analyst.
- Post alerts asynchronously from the forwarder with `Prefer: respond-async` and `Idempotency-Key: <alert ID>` (see [document-extraction](../document-extraction/) for the calls).
- Add a threat-intel lookup service as a tool, as in [customer-support](../customer-support/).
- Clean up: `kubectl delete -k blueprints/soc-alert-triage`.
