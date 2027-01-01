# Security

Core · applies to every agent; needs only the chart. Callers outside the cluster and verified end users need an OIDC issuer.
{ .ck-tier }

CrewKube is secure by default: every agent has its own identity, every call is checked at the destination, every request is isolated, and nothing is open unless declared.

<figure markdown="span" id="figure-9-1">
  ![Enforcement outside the runner: callers reach only the gate, which holds the credentials; the runner has none](../assets/diagrams/enforcement.svg)
  <figcaption>Figure 9.1 · Enforcement outside the runner</figcaption>
</figure>

## Enforcement outside the agent

The **CrewKube gate**, a sidecar in every agent Pod, enforces caller authorization and limits on calls it handles. Runner-local limits depend on the runner implementation and its trust tier.

| Boundary | How |
|---|---|
| Inbound | The gate owns the Service port and the runner listens on loopback only, so every call passes authorization, schema validation, deadlines, and budgets. An ingress NetworkPolicy admits only the gate's ports. |
| Credentials | Model keys live only in the namespace's [model gateway](models.md#model-providers); the agent's tokens are mounted into the gate only. A runner that tries to call a model, tool, or peer around the gate has no credentials, and the destination refuses. |
| Network | A default-deny egress NetworkPolicy that admits only the Agent's declared destinations: the Pods behind its model or the namespace's model gateway, its tools, its OCI skill registries, and the trace collector, besides the cluster DNS and the API server. A destination Service without a selector, whose endpoints are set by hand, cannot be named by a NetworkPolicy and is not reachable. Agent Pods never reach the internet: hosted models are called through the namespace's model gateway, and tool servers outside the cluster through its [egress gateway](../reference/toolprovider.md#servers-outside-the-cluster), which sends each call only to the ToolProvider's own address and refuses addresses in the cluster or private networks. These two gateways are the only workloads with HTTPS to the internet. |

## Controls

| Area | Design |
|---|---|
| Workload identity | Each agent gets its own ServiceAccount. The default token is not automounted. The gate gets short-lived tokens for its calls and, for asynchronous runs, access to its own namespace's run records only, never to Secrets. |
| Caller authorization | Callers send a ServiceAccount token issued for the agent's namespace (audience `crewkube.com/<namespace>`), one token for every agent there. The destination verifies it and checks the caller against the interface's `allowedCallers`. Unlisted callers are rejected. The allowlist supports ServiceAccounts, peer Agents and, as governance and Flows ship, Agent selectors and Flows. |
| Revocation | Removing a caller from `allowedCallers` revokes access once the destination replicas serving the old configuration stop accepting calls. |
| End-user identity | A call can carry a user context with the end user's username (`Crewkube-User` header). It is accepted only from callers allowed to assert users, passed unchanged to tools and peer agents, and kept out of the prompt. A caller can also send the user's OIDC token, which the gate verifies ([verified users](#user-context)). |
| Budgets | Limits on duration, delegation depth, agent calls, tool calls, model calls, and tokens apply to the whole call tree: each child call gets a share (by default an equal share of what is left) carved out of its caller's remaining budget, so cascading calls cannot multiply it. If child usage is unknown, the parent keeps the reservation charged. |
| Request isolation | Requests are independent: no memory, files, or caches with user data carry over, and concurrent requests cannot see each other's data. |
| Native tools | The built-in runner has no file or shell tools. For custom runners that have them, they are denied unless listed in `limits.nativeTools`. |
| Provider-run tools | Tools a model provider runs itself (web search, web fetch, code execution, an MCP connector in the request) reach the internet for the agent, past its network boundary and the gate's tool checks. The gate refuses every model request that carries one, or a tool type it does not know, unless the Agent lists it in [`model.serverTools`](../reference/agent.md); an [AgentPolicy](policies.md) can cap that list. |
| Pod hardening | Non-root, read-only root filesystem, no privilege escalation, dropped capabilities, read-only skill mounts. Untrusted code can run under a sandbox runtime class such as gVisor or Kata. |
| Prompt injection | Tool and peer outputs are treated as untrusted input. Destination authorization and budgets limit what an injected instruction can reach. |
| Guardrails | Input and output checks in the gate: built-in patterns, rules on typed data, and guard agents. See [Guardrails](interfaces.md#guardrails). |
| Audit | Every run records its caller, a hash of the user, the agent revision, and its tool calls. |
| Secret references | An agent can use a Secret only if the Secret's annotation `crewkube.com/usable-by` names its ModelProvider, ToolProvider, StateStore, or, for a skill from a private registry, its Skill (a comma-separated list such as `modelprovider/openai,toolprovider/github`, or `*`). Whoever controls the Secret decides, the same with `kubectl` and GitOps, so creating any of them is never a way around Secret permissions. |
| SSRF | The gate forwards only to declared targets, the model and egress gateways, and in-cluster model providers, and refuses cloud metadata and link-local addresses. The egress gateway takes no address from its callers and checks each address it connects to after DNS resolution, so DNS rebinding cannot point it into the cluster. |
| Sessions | A session belongs to one user (or one calling service). Every turn is checked against the owner, history keeps no tool results, and sessions expire and can be deleted. |
| Memory | Long-term memory is kept per user or per calling service; memory per calling service is not available in runs on behalf of a user. The gate picks the partition, never the model, so an agent cannot read another user's records. Every save is checked by guardrails; records expire and can be deleted. |
| Delegation | Each call carries the call chain, so a destination can tell the immediate caller, the user, and the original caller apart. The immediate caller is authenticated. Destinations must separately authorize operations on behalf of the asserted user. |
| Tenants | One namespace per tenant, no references across namespaces, quotas per namespace. Session, memory, and run stores are partitioned per namespace. Each gate using the Kubernetes run store has namespace-wide RBAC for AgentRun records and payloads. HTTP owner checks apply to callers using the gate API. |
| Secrets and telemetry | Secret values stay out of resources, status, and logs. Prompts, tool payloads, and usernames stay out of default telemetry. |

## How it is tested

Each guarantee has an end-to-end test that runs on a real cluster ([kind](https://kind.sigs.k8s.io/)) before every release, with an attacker's request where there is one: a caller not on the list, a runner calling the model around the gate, a forged user token. The network specs run on two NetworkPolicy engines, kindnet and [Calico](https://docs.tigera.io/calico/latest/about/) (`make e2e-calico`), so the result does not depend on one implementation.

| Guarantee | Enforced by | Proved by |
|---|---|---|
| Callers reach only the gate | The gate owns the Service port; the runner and the gate's internal port listen on loopback; an ingress NetworkPolicy | [Internal demo: keeps the runner and the gate's internal port inside the Pod](https://github.com/crewkube/crewkube/blob/main/test/e2e/agent_test.go) |
| Only listed callers get in | The gate checks the token's audience and the interface's `allowedCallers` | [Internal demo: refuses callers that are not allowed](https://github.com/crewkube/crewkube/blob/main/test/e2e/agent_test.go) |
| Removing a caller revokes its access | The operator rolls out the new configuration; the old replicas stop | [Lifecycle: Authorization: removing a caller revokes its access, with no change to the caller](https://github.com/crewkube/crewkube/blob/main/test/e2e/acceptance_test.go) |
| A runner holds no model key | The key is only in the model gateway, which admits only gate tokens of Agents its provider allows | [Model gateway: refuses a call without a gate token of an Agent its provider admits](https://github.com/crewkube/crewkube/blob/main/test/e2e/gateway_test.go) |
| A Secret is used only where its owner allows | The `crewkube.com/usable-by` annotation; the admission webhook checks that the author can read the Secret | [Model gateway: uses a Secret only if its usable-by annotation allows the provider; refuses a direct apply by a user who cannot read the referenced Secret](https://github.com/crewkube/crewkube/blob/main/test/e2e/gateway_test.go) |
| Agent Pods reach only their declared destinations | Default-deny egress NetworkPolicies, generated per Agent | [Test cluster: enforces NetworkPolicies](https://github.com/crewkube/crewkube/blob/main/test/e2e/networkpolicy_test.go) |
| Outside the cluster only through the egress gateway | The egress gateway, the only workload with HTTPS to the internet besides the model gateway; it holds the tool's credential | [Egress: reaches a tool server outside the cluster only through the egress gateway, with a credential the agent Pod never holds](https://github.com/crewkube/crewkube/blob/main/test/e2e/egress_test.go) |
| Provider-run tools only when the Agent lists them | The gate refuses model requests that carry a tool the Agent did not list in `model.serverTools` | [Provider-run tools](https://github.com/crewkube/crewkube/blob/main/test/e2e/servertools_test.go) |
| Only trusted callers assert a user | The gate takes `Crewkube-User` only from callers with `assertsUser`, and passes it on unchanged | [ToolProvider: User context: only trusted callers assert a user, a required one is enforced, and it reaches peers and MCP tools](https://github.com/crewkube/crewkube/blob/main/test/e2e/toolprovider_test.go) |
| A verified user cannot be forged | The gate verifies the user's OIDC token against the issuer's keys | [Verified user: the gate takes the user from a token it verified; forged, expired, or missing tokens are refused](https://github.com/crewkube/crewkube/blob/main/test/e2e/verified_test.go) |
| Callers outside the cluster need the right audience and group | The gate verifies the issuer's token, its audience, and the caller's group | [MCP adapter: Outside callers: a token of another audience is refused, another group sees no tools](https://github.com/crewkube/crewkube/blob/main/test/e2e/mcpadapter_test.go) |
| A namespace's store reaches no other namespace | Store credentials limited to the namespace's key prefix; the operator checks it | [StateStore: Store partitioning: the namespace's store credential reaches no other namespace's sessions](https://github.com/crewkube/crewkube/blob/main/test/e2e/statestore_test.go) |
| Guardrails apply whatever the runner does | The gate checks input before and output after the runner | [Guardrails: the gate redacts and blocks input, and blocks output, for any runner](https://github.com/crewkube/crewkube/blob/main/test/e2e/guardrails_test.go) |
| Every workload runs under the `restricted` Pod Security level | Pod hardening in every generated Pod template | [After every spec, each Pod template CrewKube generated is dry-run created in a namespace that enforces `restricted`](https://github.com/crewkube/crewkube/blob/main/test/e2e/podsecurity_test.go) |

Run them yourself with `make e2e` ([Contributing](../community/contributing.md)); `make e2e E2E_FOCUS='Internal demo|Test cluster'` runs one group.

## Runner trust

| Runner | Isolation |
|---|---|
| Built-in runner | Restricted Pod |
| Approved custom runner from an allowed, verified registry | Restricted Pod, gate enforcement |
| Runner that executes generated code | Sandbox runtime class (gVisor, Kata) required |
| Unknown third-party runner | Not supported without a sandbox and an egress gateway |

Ordinary Pods are not sufficient isolation for arbitrary untrusted code. A NetworkPolicy applies to the whole Pod, not to one container, so it cannot stop a malicious runner from calling directly what the gate may call. Missing credentials stop it at authenticated destinations; elsewhere only an egress gateway or a sandbox does.

### Sandbox runtimes

A sandbox runtime runs a Pod behind a stronger boundary than the host kernel's namespaces: [gVisor](https://gvisor.dev/) intercepts its system calls, [Kata Containers](https://katacontainers.io/) gives it a lightweight virtual machine. CrewKube installs none; the cluster administrator installs one on the nodes and creates its RuntimeClass, for gVisor:

```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: gvisor
handler: runsc
```

An Agent names it in `workload.runtimeClassName`, and its Pods, in `Job` mode each run's Pod too, run under it. An Agent naming a RuntimeClass that does not exist is not rolled out (`RuntimeClassNotFound`); the previous revision keeps serving. To require a sandbox, an [AgentPolicy](policies.md) lists the allowed RuntimeClasses:

```yaml
spec:
  runtime:
    enforcement: Hard
    runtimeClassNames: [gvisor]
```

<figure markdown="span" id="figure-9-2">
  ![What stops a runner that bypasses the gate: missing credentials, then egress policy or gateway](../assets/diagrams/runner-bypass.svg)
  <figcaption>Figure 9.2 · What stops a runner that bypasses the gate</figcaption>
</figure>

## Budgets across call chains

Limits per agent are not enough: if each agent may call three peers, one request already becomes 13 agent executions two levels down. CrewKube's budget covers the whole chain. Each child call receives a share of its caller's remaining budget, so the total can never exceed what the first caller allowed. When the child answers, its gate reports what it used, and the caller gets the unused part back for its next calls. A call that would come back to an agent already in the chain is refused with `CallCycle`, so agents cannot call each other in a circle.

<figure markdown="span" id="figure-9-3">
  ![One request fans out into 13 agent executions](../assets/diagrams/cascading-agent-calls.svg)
  <figcaption>Figure 9.3 · Cascading agent calls</figcaption>
</figure>

## Example

```yaml
interfaces:
  - name: summarize
    version: v1
    allowedCallers:
      - agent: triage            # a peer agent
      - serviceAccount: ops-cron # an ordinary workload
      - flow: incident-report    # a flow
```

Only `triage`, workloads running as `ops-cron`, and the `incident-report` flow can call `summarize`. Every other caller is rejected.

## User context

Applications often call an agent on behalf of many users. The caller passes the user along, so the agent's tools can return only that user's data:

```http
POST /v1/interfaces/answer/v1
Authorization: Bearer <shop-api token>
Crewkube-User: alice
Content-Type: application/json

{"orderId": "ORD-2031"}
```

A username alone could be claimed by anyone, so the agent accepts it only from callers you mark with `assertsUser`:

```yaml
interfaces:
  - name: answer
    version: v1
    requireUserContext: true       # calls without a user are rejected
    allowedCallers:
      - serviceAccount: shop-api
        assertsUser: true          # has logged the user in; may name them
```

The agent passes the user context unchanged to every tool and peer agent, and each tool decides what that user may see. The username never enters the model prompt, so a prompt injection cannot change it.

**Verified users.** A stricter level needs no trusted caller: the caller sends the user's OIDC token in `Crewkube-User-Token`, and the gate takes the username from the token after checking its signature, issuer, audience, and expiry. The platform team sets the trusted login systems once per cluster in the Helm chart's values:

```yaml
userIssuers:
  - issuer: https://login.example.com
    audience: crewkube                 # the token's aud
    usernameClaim: preferred_username  # default sub
```

The operator reads each issuer's signing keys (again every 10 minutes) and gives them to the gates, so agent Pods never reach the login system and rotated keys apply without restarts. An interface with `requireVerifiedUser: true` refuses calls without such a token. The token goes on only to peer agents, whose gates check it again; services and MCP servers get the username, never the token.

### Callers outside the cluster

There are two ways in from outside, and both end in the same `allowedCallers`. CrewKube creates no Ingress: the platform exposes the agent's Service as it exposes any other.

- **Through an API gateway** or a front end that logs users in: it is an ordinary caller with its own ServiceAccount token and `assertsUser`, and names the user in `Crewkube-User`.
- **Directly, with the user's own token**, as an MCP client or any OAuth 2.1 client does. Give the issuer a `name` in the chart's values, and admit its users on an interface:

```yaml
userIssuers:
  - name: login                        # for allowedCallers[].issuer
    issuer: https://login.example.com
    audience: crewkube                 # for Crewkube-User-Token
    usernameClaim: preferred_username  # default sub
    groupsClaim: groups                # default groups
```

```yaml
allowedCallers:
  - issuer: {name: login, groups: [support]}   # without groups: every user of the issuer
```

The client sends `Authorization: Bearer <token>`, a token of that issuer for the audience `crewkube.com/<namespace>/<agent>`, so a token for one agent opens no other. The gate checks signature, expiry, audience, and group; the token's user is then both the caller (`issuer:<name>:<username>` in runs and audit) and a verified user context, and the token itself goes no further. The agent serves the OAuth protected resource metadata at `/.well-known/oauth-protected-resource` (the audience as `resource`, the issuers as `authorization_servers`), and its MCP adapter answers `401` with a `WWW-Authenticate` header that points there, so MCP clients find where to log in.

Reference: [Agent: callers](../reference/agent.md#caller), [HTTP API: headers](../reference/http-api.md).

[Next: Policies and profiles](policies.md){ .md-button .md-button--primary }
