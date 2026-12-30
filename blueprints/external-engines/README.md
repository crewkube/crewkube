# External workflow engines

<!-- --8<-- [start:usecase] -->
**Use case.** Your company already runs Argo Workflows or Temporal. Its workflows call agents like any other service: no CrewKube component in between, no plugin in the engine.

**Shows.**

- An Argo Workflows step that calls an agent interface with a projected ServiceAccount token (`argo/`)
- A Temporal worker whose activity calls the same interface, with Temporal's retries and the activity ID as idempotency key (`temporal/`)
- Which errors to retry: `429` and `503` (with `Retry-After`) and other `5xx` yes; problems such as `InvalidInput` or `Forbidden` no
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
- Argo Workflows (tested with v4.1) or a Temporal server.
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/external-engines/namespace.yaml) | Namespace `engines` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/external-engines/agent.yaml) | ServiceAccount `workflow`, Agent `summarizer` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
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

## Test it

The repository's end-to-end test runs the Argo variant as written, with a fake model; the Temporal variant has no automated test:

```sh
make e2e E2E_FOCUS="External engine"
```

## Adapt it

- Typed interfaces: send the interface's input schema and read its output schema; `GET /v1/openapi.json` on the agent gives both for client generation.
- Long calls: send `Prefer: respond-async`, store the run ID, and poll `GET /v1/runs/{id}` from a later step (see [document-extraction](https://crewkube.com/blueprints/document-extraction/)).
- Clean up: `kubectl delete -f blueprints/external-engines/argo/rbac.yaml; kubectl delete -k blueprints/external-engines`.
<!-- --8<-- [end:run] -->
