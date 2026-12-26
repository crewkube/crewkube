# ToolProvider

```yaml
apiVersion: crewkube.com/v1alpha1
kind: ToolProvider
```

One connection to an existing MCP server. Agents use its tools by name with the [`toolProvider` tool target](agent.md#tool); the operator never connects to the server, each agent's gate does.

| Field | Type | Meaning |
|---|---|---|
| `spec.protocol` | string, required | `mcp`: MCP over Streamable HTTP, version 2026-07-28 with a fallback to 2025-11-25. (`a2a` is refused with `UnsupportedProtocol` until v0.5.) |
| `spec.serviceRef` | `{name, port}` | A Service of the namespace and its port, by number or name. One of `serviceRef` and `url`. |
| `spec.path` | string | Path of the MCP endpoint with `serviceRef`. Default `/mcp`. |
| `spec.url` | string | The server's endpoint in another namespace, such as `http://x.tools.svc/mcp`. An address outside the cluster reports `EgressGatewayRequired`. |
| `spec.credentialRef` | `{name, key, header}` | A credential the gate sends instead of the agent's token, for servers that cannot verify Kubernetes tokens. Sent in `header` unchanged, default `Authorization: Bearer <credential>`. The Secret must list `toolprovider/<name>` in its `crewkube.com/usable-by` annotation; the admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.access[].agentSelector` | LabelSelector | Which Agents of the namespace may use the server. Default: every Agent. |
| `status.address` | string | The endpoint as the gates call it. |
| `status.usedBy` | int | Agents with a tool on this server that `access` admits. |
| `status.conditions` | list | `Ready`, and `Degraded` while Agents report the server failing ("n of m Agents ..."). |

Without a credential, the gate sends a ServiceAccount token of the agent with the audience `crewkube.com/<namespace>/<toolprovider>`, which the server can verify with a TokenReview. Gates discover the granted tools at startup and every 30 seconds; a missing tool or an unreachable server makes the Agent `Degraded`.
