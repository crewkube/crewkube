# Hello agent

<!-- --8<-- [start:usecase] -->
**Use case.** The first agent: answer a question with one model call.

**Shows.** The smallest `Agent` (instructions, model, callers) with the default interface `ask/v1`, a `ModelProvider`, and a call from your machine and from a Pod.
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
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/hello-agent/namespace.yaml) | Namespace `hello-agent` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/hello-agent/agent.yaml) | ServiceAccount `app`, Agent `hello` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/hello-agent
kubectl apply -n hello-agent -f blueprints/models/ollama-provider.yaml   # or OpenAI: see ../models
kubectl -n hello-agent wait agent/hello --for=condition=Ready --timeout=2m

echo '{"prompt":"What is Kubernetes in one sentence?"}' | \
  kubectl crewkube call hello ask/v1 --caller app -n hello-agent -f -
```

```json
{"text":"Kubernetes is an open-source system that runs and scales containerized applications across a cluster of machines."}
```

## Call it from your application

Your application runs as the ServiceAccount `app` and sends its token with the audience `crewkube.com/hello-agent`:

```yaml
spec:
  serviceAccountName: app
  containers:
    - name: app
      volumeMounts:
        - name: crewkube-token
          mountPath: /var/run/crewkube
  volumes:
    - name: crewkube-token
      projected:
        sources:
          - serviceAccountToken:
              audience: crewkube.com/hello-agent
              path: token
```

```sh
curl -sS http://hello.hello-agent/v1/interfaces/ask/v1 \
  -H "Authorization: Bearer $(cat /var/run/crewkube/token)" \
  -H "Content-Type: application/json" \
  -d '{"prompt":"What is Kubernetes in one sentence?"}'
```

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=hello-agent
```

## Adapt it

- Change `instructions` to give the agent its task.
- Give it a typed contract: replace `callers` with `interfaces` (see [ticket-triage](https://crewkube.com/blueprints/ticket-triage/) and [pr-review](https://crewkube.com/blueprints/pr-review/)).
- Scale on load: `autoscaling.yaml` is a HorizontalPodAutoscaler on the gate's active runs (needs a custom metrics adapter; see the file).
- Clean up: `kubectl delete -k blueprints/hello-agent`.
<!-- --8<-- [end:run] -->
