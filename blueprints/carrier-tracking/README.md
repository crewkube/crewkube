# Carrier tracking outside the cluster

<!-- --8<-- [start:usecase] -->
**Use case.** The [shipment-exceptions](https://crewkube.com/blueprints/shipment-exceptions/) agent decides from the carrier's event alone. Here it first reads the parcel's full tracking history from the carrier's API, an MCP server on the internet, so "delayed" after three earlier delays is escalated instead of waited out.

**Shows.**

- A `ToolProvider` with an `https` URL outside the cluster: CrewKube routes the agent's calls through the namespace's egress gateway, the only Pod that may reach the internet for tools
- The carrier's key in a Secret only the ToolProvider may use (`crewkube.com/usable-by`); the egress gateway adds it to each request, and the agent Pod never holds it
- A blueprint built on another with Kustomize: the agent, its interface, and its callers come from shipment-exceptions; this one adds the tool and a tool-call budget
- `crewkube_egress_gateway_requests_total{toolprovider="carrier"}` and the dashboard's **Egress gateway requests** panel show the carrier's answers by status
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
- A carrier (or a stand-in) that serves its tracking API over MCP.
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`carrier.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/carrier-tracking/carrier.yaml) | Secret `carrier-key`, ToolProvider `carrier` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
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

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=carrier-tracking
```

## Adapt it

- Allow only the carrier's host with an [AgentPolicy](https://crewkube.com/reference/agentpolicy/) egress rule (`allowedHosts: [mcp.carrier.example]`), so a changed URL cannot reach another host.
- A carrier with a REST API instead of MCP: put a small MCP server in front of it in your cluster and point `serviceRef` at it; then no egress gateway is involved.
- Clean up: `kubectl delete -k blueprints/carrier-tracking`.
<!-- --8<-- [end:run] -->
