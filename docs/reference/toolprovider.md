# ToolProvider

Concept: [Tools](../concepts/tools.md#tool-providers)

```yaml
apiVersion: crewkube.com/v1beta1
kind: ToolProvider
```

One connection to an existing MCP server. Agents use its tools by name with the [`toolProvider` tool target](agent.md#tool); the operator never connects to the server, each agent's gate does.

| Field | Type | Meaning |
|---|---|---|
| `spec.protocol` | string, required | `mcp`: MCP over Streamable HTTP, version 2026-07-28 with a fallback to 2025-11-25. `a2a`: an [A2A agent](#a2a-agents) that CrewKube does not run, A2A 1.0 over JSON-RPC. |
| `spec.serviceRef` | `{name, port}` | A Service of the namespace and its port, by number or name. One of `serviceRef` and `url`. |
| `spec.path` | string | Path of the MCP or A2A endpoint with `serviceRef`. Default `/mcp`. |
| `spec.url` | string | The server's endpoint in another namespace, such as `http://x.tools.svc/mcp`, or outside the cluster, such as `https://mcp.example.com/mcp`. Outside the cluster only `https` is allowed (else `InvalidURL`), and agents reach it through the namespace's [egress gateway](#servers-outside-the-cluster). |
| `spec.credentialRef` | `{name, key, header}` | A credential sent instead of the agent's token, for servers that cannot verify Kubernetes tokens: by the gate, or for a server outside the cluster by the egress gateway, so it never enters an agent Pod. Sent in `header` unchanged, default `Authorization: Bearer <credential>`. The Secret must list `toolprovider/<name>` in its `crewkube.com/usable-by` annotation; the admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.agentToken` | `{header}` or `{omit: true}` | Without `credentialRef`: the agent's token in another header, unchanged, or no token at all. For servers that pass the `Authorization` header on, such as a Kubernetes MCP server that sends it to the API server as its own credential. With `omit` the server cannot tell which agent calls; `access` and NetworkPolicies still limit who reaches it. Not with `credentialRef`, and not for a server outside the cluster (`InvalidURL`). |
| `spec.access[].agentSelector` | LabelSelector | Which Agents of the namespace may use the server. Default: every Agent. |
| `status.address` | string | The endpoint as the gates call it. |
| `status.usedBy` | int | Agents with a tool on this server that `access` admits. |
| `status.conditions` | list | `Ready`, and `Degraded` while Agents report the server failing ("n of m Agents ..."). |

Without a credential, the gate sends a ServiceAccount token of the agent with the audience `crewkube.com/<namespace>/<toolprovider>`, which the server can verify with a TokenReview. Gates discover the granted tools at startup and every 30 seconds; a missing tool or an unreachable server makes the Agent `Degraded`.

## A2A agents

A ToolProvider with `protocol: a2a` names an A2A agent's JSON-RPC endpoint; each tool on it is one of the agent's skills (`tool` is the skill ID) and needs an `inputSchema` (else `InputSchemaRequired`), because an agent card describes skills in words only. The gate reads the agent card at `/.well-known/agent-card.json` of the endpoint's origin at startup and every 30 seconds; an unreachable agent or a skill missing from the card makes the Agent `Degraded`. It never follows the URLs inside the card: calls go to the ToolProvider's address.

A call sends the arguments as one data part with `SendMessage` (header `A2A-Version: 1.0`), then follows the task until it ends. A completed task answers its first data part, else its text as `{"text": …}`, validated against an `outputSchema` when the tool has one. A failed, rejected, or cancelled task, or one asking for input, is a tool error (`ToolFailed`) the model can adapt to. When the run's deadline passes first, the gate cancels the task. The agent gets the same token, credential, user context, and call chain headers as an MCP server.

## Servers outside the cluster

A namespace with a ToolProvider whose `url` is outside the cluster gets an **egress gateway**: the Deployment `crewkube-egress-gateway` (two replicas, the gate image in egress mode), its Service, ServiceAccount, NetworkPolicies, and a PodDisruptionBudget that lets a node drain take one replica at a time. The operator generates it and removes it with the last such ToolProvider. It is the only way from the namespace's agents to the internet for tools:

- **No open proxy.** The gate calls `http://crewkube-egress-gateway/toolproviders/<name>` with a token for the gateway (audience `crewkube.com/<namespace>/egress-gateway`). The gateway checks that the calling Agent has a tool on that ToolProvider and that its `access` admits it, then sends the call to the ToolProvider's own `url` (for an A2A agent, `.../agent-card` reads its card from the origin of that `url`). No caller ever names an address. A `Hard` [egress rule](agentpolicy.md) of an AgentPolicy covering the Agent that does not allow the host refuses the call (`403`).
- **The credential stays in the gateway.** It mounts the Secret of `credentialRef`; agent Pods never hold it, and the gate's token never leaves the cluster.
- **No way back into the cluster.** The gateway checks every address it connects to, after DNS resolution: loopback, link-local (cloud metadata such as `169.254.169.254`), private, shared, and reserved addresses are refused (`502 ToolFailed`), so a name that resolves into the cluster or a private network fails. Its NetworkPolicy allows only the DNS, the API server, and the ToolProviders' ports on public addresses.
- **HTTPS only**, with the system's CA certificates.

The ToolProvider is `Ready` once the gateway has an available replica (`EgressGatewayUnavailable` until then); its `status.address` names the gateway. Helm values:

| Value | Default | Meaning |
|---|---|---|
| `egressGateway.privateNetworks` | `[]` | CIDRs outside the cluster that the gateway may reach although they are private, such as a company network: `[10.20.0.0/16]`. Loopback and link-local addresses stay refused. |
| `egressGateway.caBundle` | `""` | Extra CA certificates (PEM) the gateway trusts, for servers with a company CA. |
| `clusterDomain` | `cluster.local` | The cluster's DNS domain: names under `.svc.<domain>` are in the cluster, others outside. |

Metrics on port 9090: `crewkube_egress_gateway_requests_total{agent, toolprovider, status}` and `crewkube_egress_gateway_request_duration_seconds{toolprovider}`.

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/toolprovider.md"
