# Tools

Built in · needs nothing more than the chart. Tools outside the cluster go through the generated egress gateway.
{ .ck-tier }

A **tool** is an operation an agent may call: a peer agent, an HTTP service, a tool of an MCP server, or a local handler. It is the outbound side of an agent. The inbound side, what callers may ask the agent, is its [interfaces](interfaces.md#interfaces-and-tools).

<figure markdown="span" id="figure-5-1">
  ![An agent declares tools, each bound to one target; agent and service targets are called through the gate, tools on an MCP server or A2A agent name a ToolProvider, which sets the server address, credential, and access once for all of them; local tools run inside the runner](../assets/diagrams/tool-overview.svg)
  <figcaption>Figure 5.1 · An agent reaches other systems only through its declared tools</figcaption>
</figure>

## Define a tool

Each tool has a name, a description for the model, and exactly one target:

```yaml
tools:
  - name: summarizeLogs
    description: Summarize incident log evidence.
    target:
      agent:
        name: log-summary
        interface: summarize
        version: v1
  - name: normalizeSeverity
    description: Map a severity label to the application's severity scale.
    target:
      toolProvider:
        name: incident-tools      # a ToolProvider, see below
        tool: normalize-severity
  - name: lookupOrder
    description: Look up an order by its ID.
    target:
      service:
        serviceRef:
          name: orders
          port: http
        method: POST
        path: /v1/orders/lookup
        inputSchema:
          type: object
          required: [orderId]
          properties:
            orderId:
              type: string
```

| Target | Resolves to |
|---|---|
| `agent` | A peer agent's interface and version, at its stable Service address. |
| `service` | One HTTP operation of an ordinary Kubernetes Service: `serviceRef` (name, port), `method`, `path`, an `inputSchema` for the arguments (sent as the JSON body, or as query parameters for `method: GET`, so query APIs such as Prometheus's and Loki's need no adapter), and an optional `outputSchema`. |
| `toolProvider` | One named tool of a [ToolProvider](#tool-providers): an existing MCP server, or an A2A agent that CrewKube does not run, whose skill is the tool and which needs an `inputSchema`. |
| `local` | A trusted handler packaged in a custom runner's image. The built-in runner has none. |

- **One server tool per tool.** Each `toolProvider` target maps one agent tool to one tool of the server. The agent sees only the tools it was granted, not everything a server offers.
- **Your description, not the server's.** The model sees the description from the Agent, so an MCP server cannot inject instructions through its tool descriptions. A tool may also declare its `inputSchema`; calls are then refused while the server's schema differs.
- **Checked during reconciliation.** An invalid target or unresolved peer interface version blocks rollout, and the Agent's status explains why.
- **Large data** moves between agents as [artifacts](interfaces.md#artifacts), references to object storage, not inside the JSON.

!!! note "A tool gives an address, not access"
    Declaring a tool tells the agent where to call. Whether the call is allowed is decided by the destination, for a peer agent by its `allowedCallers`. See [Security](security.md).

## Tool providers

An MCP server is used by many agents, so its connection is written once, in a `ToolProvider`, and agents name it:

```yaml
apiVersion: crewkube.com/v1beta1
kind: ToolProvider
metadata:
  name: incident-tools
spec:
  protocol: mcp                 # mcp or a2a
  serviceRef:                   # a Service of this namespace, or a url
    name: incident-tools
    port: http
  path: /mcp
  access:                       # optional; default: every agent of the namespace
    - agentSelector:
        matchLabels:
          app: incidents
```

- **One place to change.** Moving the server or changing its key touches no agent; changing the ToolProvider rolls out exactly the agents that use it.
- **Who may use it.** `access` limits which agents may name it. The server still decides what each agent may do.
- **How the server knows the agent.** By default it receives a token of the calling agent, issued for this ToolProvider, which it can verify. A server that cannot verify Kubernetes tokens gets a credential instead, from a Secret named in `credentialRef` whose annotation `crewkube.com/usable-by` names the ToolProvider. A server that passes the `Authorization` header on to another system gets the token in another header, or none, with `agentToken`.
- **Status.** `kubectl get toolproviders` shows each server's agents, and whether any of them reports it unreachable or missing a tool.
- **Servers outside the cluster** are reached only through the namespace's [egress gateway](../reference/toolprovider.md#servers-outside-the-cluster), which CrewKube generates. It sends each call only to the ToolProvider's own HTTPS address, holds the credential, and never connects into the cluster or a private network.

## How a tool call works

**The agent decides which tool to call; the CrewKube gate decides whether it may.** The runner reaches every target except `local` through one route on the gate. The gate validates the arguments, adds the agent's identity (a token scoped to the peer's namespace for agent calls, to the target Service for HTTP calls, or to the ToolProvider for MCP and A2A calls, which may use the ToolProvider's credential instead) and the user context, counts the call against the budget, records it in the run, and forwards it. A service that verifies the token knows which agent is calling. It accepts user context only from agents it explicitly trusts to assert users and authorizes the operation for that user. The runner never holds a credential and needs no MCP client.

<figure markdown="span" id="figure-5-2">
  ![One tool route for remote targets: a generic tool adapter in the runner; argument validation, authorization, and the ToolProvider credential in the gate](../assets/diagrams/tool-adapter.svg)
  <figcaption>Figure 5.2 · One tool route for remote targets</figcaption>
</figure>

The **tool adapter** is the part of the runner that offers the agent's tools to the model. It reads the tool definitions (name, description, input schema) from the gate, and sends each call the model makes to the gate's one tool route with the run's execution token. It is the same for every target type, so a runner needs no code per target, and new target types need no runner change. A runner whose harness takes tools only from MCP servers needs no tool adapter: the gate offers the same tools, with the same checks, as an MCP server on its loopback port (`/internal/mcp`, tools only, the run's execution token on every request).

`local` tools run inside the runner, outside the gate's checks and budget, so keep them deterministic and free of credentials. Tools that need their own credentials run as a separate Service.

## Approval

Some calls should not happen without a person: a refund, a deletion, a message to a customer. Mark the tool:

```yaml
tools:
  - name: refundOrder
    description: Refund an order.
    approval:
      approvers:
        - serviceAccount: support-console
      timeout: 15m
    target:
      service: …
```

When the agent calls it, the gate holds the call and the run shows `AwaitingApproval` with the tool and its arguments. An approver, for example a support console acting for a user, reads them with `GET /v1/runs/{id}` and answers with `POST /v1/runs/{id}:approve` or `:reject`, optionally with `{"reason": "..."}`. The run's own caller can read the waiting call but approve it only if it is listed as an approver. Approved, the call goes out unchanged. Rejected or timed out, the agent gets a tool result that says so and why, and can continue another way. Every decision goes into the run's [timeline](runs.md#timeline-and-run-events) and the audit log.

The agent waits while the call is held, so approval works in asynchronous runs and within the run's deadline; `timeout` defaults to the rest of the deadline and cannot go past it. In a synchronous call the agent gets the rejection `approval needs an asynchronous run` at once. A Pod that ends during the wait interrupts the run like any other. For approvals that take hours or days, use an approval step in a [Flow](flows.md). An [agent policy](policies.md) can require approval for matching tools.

## Many tools

Every declared tool costs prompt tokens, and a model with dozens of tools to choose from chooses worse, small models most of all. With `toolSearch`, the model sees only the tools you pin and finds the rest when it needs them:

```yaml
spec:
  toolSearch:
    threshold: 20          # applies when more than 20 tools are declared
    pinned: [lookupOrder]  # always shown
```

The gate adds two tools: `tools_search` returns up to five matching tools with their descriptions and input schemas, and `tools_call` calls one of them. Search matches the words of the query against the tools' names and the descriptions from the Agent. It covers only the agent's declared tools, and every call is checked and counted like a direct call, so nothing new becomes reachable. It works with every runner, because the runner's tool list stays fixed. The names `tools_search` and `tools_call` are reserved; a pinned tool must be declared. Pin the tools the agent uses most: each found tool costs the model one extra step, and models fill nested arguments less reliably through `tools_call`.

## Tools or flows

Tools describe what an agent *may* call; the agent decides at runtime. When steps *must* run in a fixed order, in parallel, or with approval, use a [Flow](flows.md), or have any workflow engine call agent interfaces like any other service.

Reference: [Agent: tools](../reference/agent.md#tool), [ToolProvider](../reference/toolprovider.md).

[Next: Skills](skills.md){ .md-button .md-button--primary }
