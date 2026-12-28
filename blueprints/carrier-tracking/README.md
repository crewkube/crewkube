# Carrier tracking outside the cluster

**Use case.** The [shipment-exceptions](../shipment-exceptions/) agent decides from the carrier's event alone. Here it first reads the parcel's full tracking history from the carrier's API, an MCP server on the internet, so "delayed" after three earlier delays is escalated instead of waited out.

**Shows.**

- A `ToolProvider` with an `https` URL outside the cluster: CrewKube routes the agent's calls through the namespace's egress gateway, the only Pod that may reach the internet for tools
- The carrier's key in a Secret only the ToolProvider may use (`crewkube.com/usable-by`); the egress gateway adds it to each request, and the agent Pod never holds it
- A blueprint built on another with Kustomize: the agent, its interface, and its callers come from shipment-exceptions; this one adds the tool and a tool-call budget
- `crewkube_egress_gateway_requests_total{toolprovider="carrier"}` and the dashboard's **Egress gateway requests** panel show the carrier's answers by status

**Needs.** CrewKube v0.5 or later, the `kubectl crewkube` plugin, and a carrier (or a stand-in) that serves its tracking API over MCP.

## Run it

Set the carrier's URL in `carrier.yaml` and its key in the `carrier-key` Secret, then:

```sh
kubectl apply -k blueprints/carrier-tracking
kubectl apply -n logistics -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n logistics wait agent/shipment-exceptions --for=condition=Ready --timeout=2m

kubectl crewkube call shipment-exceptions handle/v1 --caller carrier-events -n logistics \
  -f blueprints/shipment-exceptions/samples/address.json
```

```json
{"decision":"contact-customer","reason":"Two delivery attempts failed at this address; the customer must correct it.","unsure":false}
```

The run's timeline (`kubectl crewkube dashboard`) shows the `trackParcel` call; the egress gateway's log shows the request to the carrier's host.

## Adapt it

- Allow only the carrier's host with an [AgentPolicy](../../docs/reference/agentpolicy.md) egress rule (`allowedHosts: [mcp.carrier.example]`), so a changed URL cannot reach another host.
- A carrier with a REST API instead of MCP: put a small MCP server in front of it in your cluster and point `serviceRef` at it; then no egress gateway is involved.
- Clean up: `kubectl delete -k blueprints/carrier-tracking`.
