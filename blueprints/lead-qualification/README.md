# Lead qualification

<!-- --8<-- [start:usecase] -->
**Use case.** Rate every lead from the website's contact form or a trade fair list as hot, warm, or cold, using what the CRM already knows about the company, so sales calls the best leads first.

**Shows.**

- A CRM reached through a `ToolProvider`: an MCP server, discovered by the gate, with one tool the Agent names. The model sees the Agent's description of the tool, never the server's
- A decision interface (`hot`, `warm`, `cold`) with a reason the CRM can store with the lead
- `maxToolCalls: 2`: one lead cannot make the agent search the whole CRM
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
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/lead-qualification/namespace.yaml) | Namespace `sales` |
| [`crm-mcp.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/lead-qualification/crm-mcp.yaml) | ConfigMap `crm-mcp`, Deployment `crm-mcp`, Service `crm-mcp`, ToolProvider `crm` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/lead-qualification/agent.yaml) | ServiceAccount `web-forms`, Agent `lead-qualifier` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/lead-qualification
kubectl apply -n sales -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n sales wait agent/lead-qualifier --for=condition=Ready --timeout=2m

echo '{"company":"Example Freight Inc.","role":"Head of Operations","message":"We plan to replace our routing software by Q2. Can we get a demo?"}' \
  | kubectl crewkube call lead-qualifier qualify/v1 --caller web-forms -n sales -f -
```

```json
{"decision":"hot","reason":"1,200 employees, not yet a customer, replacing their software by Q2.","unsure":false}
```

`kubectl get toolprovider crm -n sales` shows whether the gate reached the server.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=lead-qualification
```

## Adapt it

- Replace `crm-mcp.yaml` with your CRM's MCP server and change the ToolProvider's `serviceRef` and `path`; if it needs a key, add `credentialRef` (see the [ToolProvider reference](https://crewkube.com/reference/toolprovider/)).
- Pin the tool's `inputSchema` on the Agent to refuse calls when the CRM changes its tool.
- Post leads asynchronously with the form submission ID as the idempotency key, as in [document-extraction](https://crewkube.com/blueprints/document-extraction/).
- Clean up: `kubectl delete -k blueprints/lead-qualification`.
<!-- --8<-- [end:run] -->
