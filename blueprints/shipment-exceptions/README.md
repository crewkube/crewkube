# Shipment exception handling

**Use case.** Carriers report thousands of tracking events a day; a few are exceptions: a wrong address, a damaged parcel, a customs hold. Decide the next step for each so the order system reships, asks the customer, waits, or hands it to the logistics team.

**Shows.**

- A decision interface with four actions and examples, so a small local model is enough
- The order system acts on a fixed set of options: a new action means a new interface version, never a surprise answer
- `crewkube_decisions_total{decision}` shows how many exceptions each action gets, a daily health signal for the carriers
- Events posted asynchronously with the carrier's event ID as the idempotency key, so a resent event is handled once

**Needs.** CrewKube v0.1 or later and the `kubectl crewkube` plugin; asynchronous calls and the decision metric need v0.2. Events straight from a broker (CloudEvents) arrive in v0.3; until then the carrier integration posts each event.

## Run it

```sh
kubectl apply -k blueprints/shipment-exceptions
kubectl apply -n logistics -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n logistics wait agent/shipment-exceptions --for=condition=Ready --timeout=2m

kubectl crewkube call shipment-exceptions handle/v1 --caller carrier-events -n logistics \
  -f blueprints/shipment-exceptions/samples/address.json
```

```json
{"decision":"contact-customer","reason":"The street was not found; the customer must correct the address within 7 days.","unsure":false}
```

## Adapt it

- Replace the instructions with your service levels, such as how long to wait before a reship.
- With a model that returns token probabilities, add `minConfidence: 0.8` and `whenUnsure: escalate`, as in [soc-alert-triage](../soc-alert-triage/).
- Post events asynchronously (`Prefer: respond-async`, `Idempotency-Key: <event ID>`); see [document-extraction](../document-extraction/) for the calls.
- Let it read the carrier's tracking history first, from an API outside the cluster: see [carrier-tracking](../carrier-tracking/).
- Clean up: `kubectl delete -k blueprints/shipment-exceptions`.
