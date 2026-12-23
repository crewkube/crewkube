# External workflow engines

**Use case.** Your company already runs Argo Workflows or Temporal. Its workflows call agents like any other service: no CrewKube component in between, no plugin in the engine.

**Shows.**

- An Argo Workflows step that calls an agent interface with a projected ServiceAccount token (`argo/`)
- A Temporal worker whose activity calls the same interface, with Temporal's retries and the activity ID as idempotency key (`temporal/`)
- Which errors to retry: `429` and `503` (with `Retry-After`) and other `5xx` yes; problems such as `InvalidInput` or `Forbidden` no

**Needs.** CrewKube v0.2; Argo Workflows (tested with v4.1) or a Temporal server.

## Run it with Argo Workflows

```sh
kubectl apply -k blueprints/external-engines
kubectl apply -n engines -f blueprints/models/ollama-provider.yaml   # or OpenAI: see ../models
kubectl apply -f blueprints/external-engines/argo/rbac.yaml
kubectl -n engines wait agent/summarizer --for=condition=Ready --timeout=2m

kubectl create -f blueprints/external-engines/argo/workflow.yaml
kubectl -n engines wait workflow --all --for=jsonpath='{.status.phase}'=Succeeded --timeout=3m
kubectl -n engines logs -l workflows.argoproj.io/workflow -c main
```

```json
{"text":"Order 1001 shipped two days late because a carrier truck broke down."}
```

## Run it with Temporal

`temporal/main.go` is a worker with one workflow (`Report`) and one activity (`Summarize`). Build it into an image (`go mod tidy && go build`), run it in the namespace `engines` as the ServiceAccount `workflow` with the projected token shown in `argo/workflow.yaml` mounted at `/var/run/crewkube`, and set `TEMPORAL_ADDRESS` to your Temporal frontend. Then start `Report` on the task queue `reports` with the text to summarize. The worker is an example and is not run by CrewKube's tests; the Argo workflow is.

## Adapt it

- Typed interfaces: send the interface's input schema and read its output schema; `GET /v1/openapi.json` on the agent gives both for client generation.
- Long calls: send `Prefer: respond-async`, store the run ID, and poll `GET /v1/runs/{id}` from a later step (see [document-extraction](../document-extraction/)).
- Clean up: `kubectl delete -f blueprints/external-engines/argo/rbac.yaml; kubectl delete -k blueprints/external-engines`.
