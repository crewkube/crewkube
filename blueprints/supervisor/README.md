# Supervisor with specialist agents

**Use case.** One agent answers broad questions by asking specialist agents, chosen by the model at run time: billing and shipping specialists behind one front agent.

**Shows.**

- Peer agents as tools; each specialist allows only the supervisor as caller
- A budget shared across the whole call tree: `budgetShare` gives each specialist call half of what is left
- `CallCycle`: a specialist cannot call back into the supervisor, and `maxDelegationDepth: 1` stops deeper trees
- One trace across all agents in the answer (with tracing enabled in the chart)

**Needs.** CrewKube v0.2 and the `kubectl crewkube` plugin.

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

Use a supervisor when the model should decide which specialists to ask and how often. Use a `Flow` (v0.3) or an external engine ([external-engines](../external-engines/)) when the order is fixed and must be auditable step by step.

## Adapt it

- Add a specialist: one more Agent with `callers: [{agent: supervisor}]` and one more tool on the supervisor.
- Tighten the budget with `maxModelCalls`; a tree that needs more fails with `BudgetExceeded` instead of running on.
- Clean up: `kubectl delete -k blueprints/supervisor`.
