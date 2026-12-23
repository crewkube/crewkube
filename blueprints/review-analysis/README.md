# Customer review analysis

**Use case.** Read every new product review, rate its sentiment, and name what it is about, so product and support teams see trends and can answer unhappy customers quickly.

**Shows.**

- A decision interface (`positive`, `mixed`, `negative`) with a reason that names the main topic, and examples for small models
- The metric `crewkube_decisions_total{interface,decision}`: the sentiment trend on a Grafana dashboard, with no extra code
- An input guardrail that redacts personal data in reviews before the model sees them
- A small local model and `concurrency: 8` for many short calls

**Needs.** CrewKube v0.1 or later and the `kubectl crewkube` plugin; the decision metric needs v0.2.

## Run it

```sh
kubectl apply -k blueprints/review-analysis
kubectl apply -n feedback -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n feedback wait agent/review-analyzer --for=condition=Ready --timeout=2m

echo '{"product":"Trail Runner 2","stars":2,"review":"Comfortable, but the sole came off after a month. Mail me at jane@example.com."}' \
  | kubectl crewkube call review-analyzer analyze/v1 --caller reviews -n feedback -f -
```

```json
{"decision":"negative","reason":"Quality: the sole came off after a month.","unsure":false}
```

## Adapt it

- Chart `sum by (decision) (increase(crewkube_decisions_total{namespace="feedback"}[1d]))` next to the shop's sales.
- Send `negative` reviews to the support queue, or to the [customer-support](../customer-support/) agent for a draft reply.
- Need topics as fields? Use an `outputSchema` with a `topics` enum instead of `decision`; you lose the decision metric.
- Clean up: `kubectl delete -k blueprints/review-analysis`.
