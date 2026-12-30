# Supervisor with specialist agents

<!-- --8<-- [start:usecase] -->
**Use case.** One agent answers broad questions by asking specialist agents, chosen by the model at run time: billing and shipping specialists behind one front agent.

**Shows.**

- Peer agents as tools; each specialist allows only the supervisor as caller
- A budget shared across the whole call tree: `budgetShare` gives each specialist call half of what is left
- `CallCycle`: a specialist cannot call back into the supervisor, and `maxDelegationDepth: 1` stops deeper trees
- One trace across all agents in the answer (with tracing enabled in the chart)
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
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/supervisor/namespace.yaml) | Namespace `supervisor` |
| [`specialists.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/supervisor/specialists.yaml) | Agent `billing`, Agent `shipping` |
| [`supervisor.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/supervisor/supervisor.yaml) | ServiceAccount `app`, Agent `supervisor` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/supervisor
kubectl apply -n supervisor -f blueprints/models/ollama-provider.yaml   # or OpenAI: see ../models
kubectl -n supervisor wait agent --all --for=condition=Ready --timeout=3m

echo '{"prompt":"I returned my order last week. When do I get my money back?"}' | \
  kubectl crewkube call supervisor ask/v1 --caller app -n supervisor -f -
```

The gate's audit lines show the tree: `kubectl -n supervisor logs deployment/supervisor -c crewkube-gate` lists the tool calls, and each specialist's audit line carries the same trace ID and the call chain `supervisor`.

## Supervisor or Flow?

Use a supervisor when the model should decide which specialists to ask and how often. Use a `Flow` or an external engine ([external-engines](https://crewkube.com/blueprints/external-engines/)) when the order is fixed and must be auditable step by step.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=supervisor
```

## Adapt it

- Add a specialist: one more Agent with `callers: [{agent: supervisor}]` and one more tool on the supervisor.
- Tighten the budget with `maxModelCalls`; a tree that needs more fails with `BudgetExceeded` instead of running on.
- Clean up: `kubectl delete -k blueprints/supervisor`.
<!-- --8<-- [end:run] -->
