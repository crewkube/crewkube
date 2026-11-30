# Interfaces and tools

An **interface** is an operation an agent offers to callers. A **tool** is an operation the agent may use. Together they define everything an agent can receive and do.

## Interfaces

Each interface has a name, a version, input and output schemas, and a list of allowed callers. All interfaces are served through one route of the [runtime contract](runner.md#runtime-contract):

```http
POST /v1/interfaces/{name}
Content-Type: application/json
```

Any software that can send HTTP can call an agent: microservices, CronJobs, CI pipelines, and workflow engines. When an interface changes incompatibly, publish both versions, migrate callers, then remove the old one.

## Tools

Each tool has a description and exactly one target:

| Target | Resolves to |
|---|---|
| `agent` | A peer agent's interface, at its stable Service address. |
| `service` | An ordinary Kubernetes Service operation: port, method, path, and contract. |
| `mcp` | One named tool on an existing MCP server. |
| `local` | A trusted handler packaged in the runner image (Python functions for the built-in runner). |

Each `mcp` target maps one agent tool to one MCP tool. The agent sees only the tools it was granted, not everything a server offers.

!!! note "A tool gives an address, not access"
    Declaring a tool tells the agent where to call. Whether the call is allowed is decided by the destination's `allowedCallers`. See [Security](security.md).

## Workflows

Tools describe what an agent *may* call; the agent decides at runtime. When steps *must* run in a fixed order, in parallel, or with approval, use a [Flow](flows.md), or have any workflow engine call agent interfaces like any other service.
