# Kubernetes troubleshooting

**Use case.** Ask why a workload is failing and get a typed diagnosis: the likely cause, the evidence, and a suggested fix. The agent can look, never change.

**Shows.**

- MCP tools through a `ToolProvider`: an open-source Kubernetes MCP server, read-only, with the `view` role in one namespace
- The agent picks three of the server's tools by name; descriptions come from the Agent, not the server
- A typed output: `cause`, `evidence`, `suggestedFix`
- A budget (`maxModelCalls`), so one question cannot scan everything

**Needs.** CrewKube v0.2 and the `kubectl crewkube` plugin.

## Run it

```sh
kubectl apply -k blueprints/k8s-troubleshooting
kubectl apply -n troubleshooting -f blueprints/models/ollama-provider.yaml   # or OpenAI: see ../models
kubectl -n troubleshooting wait agent/troubleshooter --for=condition=Ready --timeout=3m

echo '{"question":"Why does checkout not start?"}' | \
  kubectl crewkube call troubleshooter diagnose/v1 --caller oncall -n troubleshooting -f -
```

```json
{"cause":"The checkout container exits at start because DATABASE_URL is not set.","evidence":["Pod checkout-… is in CrashLoopBackOff","Log: fatal: DATABASE_URL is not set"],"suggestedFix":"Set DATABASE_URL in the Deployment, for example from a Secret."}
```

`kubectl -n troubleshooting get toolprovider kubernetes` shows the server's address and how many Agents use it; a tool the server stops offering shows up as `Degraded` on the Agent.

## Adapt it

- More namespaces: bind `view` there as well (a RoleBinding per namespace), or a ClusterRoleBinding for the whole cluster, and drop "the namespace troubleshooting" from the instructions.
- Add a metrics query service as a tool (see [customer-support](../customer-support/) for a service tool).
- Pin the MCP server's image to a released tag or digest.
- Clean up: `kubectl delete -k blueprints/k8s-troubleshooting`.
