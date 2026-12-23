# Document extraction

**Use case.** Turn invoices into structured data: supplier, number, date, total, and line items.

**Shows.**

- A typed interface whose output schema the gate enforces, so callers always get valid JSON or an error
- Asynchronous runs with `Prefer: respond-async` and idempotency keys: submit many documents, collect the results later
- A batch script that does both

**Needs.** CrewKube v0.2 and the `kubectl crewkube` plugin; for `submit.sh` also `curl` and `jq`.

## Run it

```sh
kubectl apply -k blueprints/document-extraction
kubectl apply -n documents -f blueprints/models/ollama-provider.yaml   # or OpenAI: see ../models
kubectl -n documents wait agent/extractor --for=condition=Ready --timeout=2m

jq -Rs '{document: .}' < blueprints/document-extraction/samples/invoice-1001.txt | \
  kubectl crewkube call extractor extract/v1 --caller batch -n documents -f -
```

```json
{"supplier":"Example Supplies Ltd.","invoiceNumber":"1001","date":"2026-11-03","total":385.5,"currency":"EUR","lineItems":[{"description":"Office chair","amount":340},{"description":"Desk lamp","amount":45.5}]}
```

Many documents at once, as asynchronous runs:

```sh
blueprints/document-extraction/submit.sh
```

Each call answers `202 Accepted` with a run ID at once; the script then reads `GET /v1/runs/{id}` until the run is done. The run is stored as an `AgentRun` in the namespace (`kubectl -n documents get agentruns`), so any replica can answer, and a run whose Pod dies is marked `Interrupted`.

## Adapt it

- Change the output schema to your documents (contracts, delivery notes); the gate rejects any answer that does not match.
- Bigger documents: raise `maxLength` and `limits.budget.maxDuration`, and use a model with a larger context.
- Clean up: `kubectl delete -k blueprints/document-extraction`.
