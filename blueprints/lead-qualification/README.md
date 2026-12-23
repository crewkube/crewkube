# Lead qualification

**Use case.** Rate every lead from the website's contact form or a trade fair list as hot, warm, or cold, using what the CRM already knows about the company, so sales calls the best leads first.

**Shows.**

- A CRM reached through a `ToolProvider`: an MCP server, discovered by the gate, with one tool the Agent names. The model sees the Agent's description of the tool, never the server's
- A decision interface (`hot`, `warm`, `cold`) with a reason the CRM can store with the lead
- `maxToolCalls: 2`: one lead cannot make the agent search the whole CRM

**Needs.** CrewKube v0.2 and the `kubectl crewkube` plugin.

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

## Adapt it

- Replace `crm-mcp.yaml` with your CRM's MCP server and change the ToolProvider's `serviceRef` and `path`; if it needs a key, add `credentialRef` (see the [ToolProvider reference](https://crewkube.com/reference/toolprovider/)).
- Pin the tool's `inputSchema` on the Agent to refuse calls when the CRM changes its tool.
- Post leads asynchronously with the form submission ID as the idempotency key, as in [document-extraction](../document-extraction/).
- Clean up: `kubectl delete -k blueprints/lead-qualification`.
