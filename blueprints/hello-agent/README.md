# Hello agent

**Use case.** The first agent: answer a question with one model call.

**Shows.** The smallest `Agent` (instructions, model, callers) with the default interface `ask/v1`, a `ModelProvider`, and a call from your machine and from a Pod.

**Needs.** CrewKube v0.1 ([install](https://crewkube.com/getting-started/install/)) and the `kubectl crewkube` plugin.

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

## Adapt it

- Change `instructions` to give the agent its task.
- Give it a typed contract: replace `callers` with `interfaces` (see [ticket-triage](../ticket-triage/) and [pr-review](../pr-review/)).
- Scale on load: `autoscaling.yaml` is a HorizontalPodAutoscaler on the gate's active runs (needs a custom metrics adapter; see the file).
- Clean up: `kubectl delete -k blueprints/hello-agent`.
