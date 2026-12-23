# Product catalog enrichment

**Use case.** Turn raw supplier data, often terse and inconsistent, into product listings for a web shop: a title, a description for buyers, structured attributes, and search keywords, for thousands of products at a time.

**Shows.**

- Asynchronous runs for batches: the importer submits every product with `Prefer: respond-async` and the SKU as the idempotency key, then collects the results; a rerun returns the same runs
- Backpressure: each replica works on `concurrency: 4` runs at once; when the agent's queue is full the gate answers `429 RateLimited` with `Retry-After`, and the script waits instead of failing. Scale the agent (`kubectl scale`, or a HorizontalPodAutoscaler) to go faster
- A budget per product, including `maxTokens`, so one odd supplier record cannot run up the bill
- A strict output schema with `additionalProperties: false`, so the shop imports exactly these fields

**Needs.** CrewKube v0.2, `kubectl`, `curl`, and `jq`.

## Run it

```sh
kubectl apply -k blueprints/catalog-enrichment
kubectl apply -n catalog -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n catalog wait agent/enricher --for=condition=Ready --timeout=2m

sh blueprints/catalog-enrichment/enrich.sh
```

```text
TB-1001: run 3f6c...
TB-1002: run 9a21...
TB-1003: run c0d4...
{"sku":"TB-1001","title":"Trailbase Insulated Bottle 750 ml, Stainless Steel","description":"Keeps drinks cold for 24 hours and hot for 12. ...","attributes":[{"name":"Capacity","value":"750 ml"}],"keywords":["insulated bottle","vacuum flask"]}
```

`kubectl get agentruns -n catalog` lists the runs; they are deleted seven days after acceptance.

## Adapt it

- Give the agent your shop's style guide as a [Skill](../translation/), and your category's attribute names in `instructions`.
- Translate the listings afterwards with the [translation](../translation/) blueprint.
- Scale out for a big import: `kubectl -n catalog scale deployment enricher --replicas=4`; the queue is shared, so every replica takes runs.
- Clean up: `kubectl delete -k blueprints/catalog-enrichment`.
