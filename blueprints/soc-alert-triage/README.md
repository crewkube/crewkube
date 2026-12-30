# SOC alert triage

<!-- --8<-- [start:usecase] -->
**Use case.** Sort security alerts from a SIEM or an intrusion detection system into benign, suspicious, or incident, and send unsure ones to an analyst instead of guessing.

**Shows.**

- A decision interface with options `benign`, `suspicious`, `incident`
- `minConfidence` with `whenUnsure: suspicious`: below the threshold the answer is `suspicious` with `unsure: true`, so the model never guesses an incident away. Confidence is the model's token probability for the option, never a number the model writes
- An input guardrail that redacts credentials in alerts before the model sees them
- Alerts posted as asynchronous calls with an idempotency key (the alert ID), so a resent alert is triaged once
- The decision metric `crewkube_decisions_total{decision,unsure}` for the SOC dashboard
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
- A model with token probabilities: OpenAI ([`openai-provider.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/models/openai-provider.yaml)) or an OpenAI-compatible server such as vLLM with `capabilities: [tokenProbabilities]` on its ModelProvider. Ollama does not return them; the Agent then reports `ConfidenceUnsupported`.
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/soc-alert-triage/namespace.yaml) | Namespace `soc` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/soc-alert-triage/agent.yaml) | ServiceAccount `siem`, Agent `alert-triage` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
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

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=soc-alert-triage
```

## Adapt it

- Raise or lower `minConfidence`; watch `crewkube_decisions_total{unsure="true"}` to see how many alerts reach an analyst.
- Post alerts asynchronously from the forwarder with `Prefer: respond-async` and `Idempotency-Key: <alert ID>` (see [document-extraction](https://crewkube.com/blueprints/document-extraction/) for the calls).
- Add a threat-intel lookup service as a tool, as in [customer-support](https://crewkube.com/blueprints/customer-support/).
- Clean up: `kubectl delete -k blueprints/soc-alert-triage`.
<!-- --8<-- [end:run] -->
