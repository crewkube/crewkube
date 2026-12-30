# Shipment exception handling

<!-- --8<-- [start:usecase] -->
**Use case.** Carriers report thousands of tracking events a day; a few are exceptions: a wrong address, a damaged parcel, a customs hold. Decide the next step for each so the order system reships, asks the customer, waits, or hands it to the logistics team.

**Shows.**

- A decision interface with four actions and examples, so a small local model is enough
- The order system acts on a fixed set of options: a new action means a new interface version, never a surprise answer
- `crewkube_decisions_total{decision}` shows how many exceptions each action gets, a daily health signal for the carriers
- Events posted asynchronously with the carrier's event ID as the idempotency key, so a resent event is handled once
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/shipment-exceptions/namespace.yaml) | Namespace `logistics` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/shipment-exceptions/agent.yaml) | ServiceAccount `carrier-events`, Agent `shipment-exceptions` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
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

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=shipment-exceptions
```

## Adapt it

- Replace the instructions with your service levels, such as how long to wait before a reship.
- With a model that returns token probabilities, add `minConfidence: 0.8` and `whenUnsure: escalate`, as in [soc-alert-triage](https://crewkube.com/blueprints/soc-alert-triage/).
- Post events asynchronously (`Prefer: respond-async`, `Idempotency-Key: <event ID>`); see [document-extraction](https://crewkube.com/blueprints/document-extraction/) for the calls.
- Let it read the carrier's tracking history first, from an API outside the cluster: see [carrier-tracking](https://crewkube.com/blueprints/carrier-tracking/).
- Clean up: `kubectl delete -k blueprints/shipment-exceptions`.
<!-- --8<-- [end:run] -->
