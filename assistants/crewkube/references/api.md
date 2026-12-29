# CrewKube v0.2 API

Generated from docs/reference/ by hack/assistant-reference.sh; do not edit.

## Agent

```yaml
apiVersion: crewkube.com/v1beta1
kind: Agent
```

| Field | Type | Meaning |
|---|---|---|
| `metadata.name` | string | A DNS label of at most 58 characters that starts with a letter: the agent's Services are named `<name>` and `<name>-pods`. |
| `spec.instructions` | string, required | The system prompt handed to the runner. |
| `spec.profile` | string | An [AgentProfile](#agentprofile) of the agent's namespace whose `model`, `runner`, `limits`, and `workload` are this agent's defaults; the agent's own values win, field by field. |
| `spec.model.provider` | string, required unless the profile sets a model | Name of a [ModelProvider](#modelprovider) in the agent's namespace. |
| `spec.model.name` | string, required with `model` | The model's name at the provider, for example `qwen3:0.6b` or `gpt-5`. |
| `spec.model.serverTools[]` | strings, at most 16, from v0.5 | Tools the provider runs itself that the agent's model requests may carry: the tool type without its version date (`web_search`, `web_fetch`, `code_execution`, Gemini's `google_search`), `mcp` for an MCP connector in the request, `web_search` for OpenAI's `web_search_options`. The gate refuses every other one, and every tool type it does not know, with `ServerToolNotAllowed` (`502` to the caller). Off by default: these tools reach the internet for the agent, past the egress boundary and the gate's tool checks. |
| `spec.runner.image` | string, required in `runner` | A runner image in place of the built-in runner nano: a [custom runner](#custom-runners) that implements the runtime contract, or another build of nano. |
| `spec.skills[].name` | string | A [Skill](#skill) in the agent's namespace. |
| `spec.skills[].ignoreScripts` | bool | Load only the instructions and files of a skill with scripts. Required for such skills on nano, which cannot run code. |
| `spec.interfaces[]` | list | The agent's operations; see [Interface](#interface). Without interfaces, the agent has the default interface `ask/v1`: input `{"prompt": string}`, output `{"text": string}`. |
| `spec.callers[]` | list of [Caller](#caller) | The allowed callers of the default interface. Refused together with `interfaces`. |
| `spec.tools[]` | list of [Tool](#tool) | Operations the agent's model may call, at most 64. The names `tools_search` and `tools_call` are reserved. |
| `spec.toolSearch.threshold` | int, 1–64 | With more declared tools than this, the model sees only the pinned tools plus `tools_search` and `tools_call`, served by the gate ([Many tools](https://crewkube.com/concepts/tools/#many-tools)). |
| `spec.toolSearch.pinned[]` | strings | Declared tools the model always sees, at most 16. |
| `spec.memory[]` | list | The [AgentMemories](#agentmemory) of the namespace the agent uses, at most 8: `name` and `mode`, `read` (default) or `readWrite`. The gate serves each as tools; the effective mode is the lower of this one and the memory's `access`. A memory that is missing or grants no access holds the Agent back (`MemoryAccessDenied`). From v0.4. |
| `spec.knowledge[]` | list | The [AgentKnowledges](#agentknowledge) of the namespace the agent searches, at most 8: `name`. The gate serves each as the tool `<name>_search`; agents never write knowledge. A knowledge that is missing or grants no access holds the Agent back (`KnowledgeAccessDenied`). From v0.4. |
| `spec.applicationRef.name` | string | Makes the agent a member of an [Application](#application) in its namespace. |
| `spec.limits.concurrency` | int | Calls one replica serves at once, synchronous and asynchronous together. Default 4. More synchronous calls get `503 Overloaded` with `Retry-After`. |
| `spec.limits.budget.maxDuration` | duration | Deadline of one call, at least `1s`. Default `60s`. |
| `spec.limits.budget.maxModelCalls` | int | Most model calls one call may make. |
| `spec.limits.budget.maxTokens` | int | Most tokens one call may use. |
| `spec.limits.budget.maxToolCalls` | int | Most tool calls one call may make. |
| `spec.limits.budget.maxCost` | string | Most one call may cost across its call tree, a decimal amount in the cluster's currency such as `"0.50"` (at most six places). The gate estimates each answer's cost from the model's [pricing](#modelprovider), or takes the cost a model gateway reports; a model without a price costs nothing. From v0.4. |
| `spec.limits.budget.maxDelegationDepth` | int, 0–32 | How many levels of peer agent calls may follow below this agent; `0` allows none. |
| `spec.limits.budget.maxAgentInvocations` | int | Most peer agent calls the whole call tree below this agent may make. |
| `spec.limits.maxArtifactBytes` | quantity | Largest [artifact](#artifacts) one run may write, such as `10Mi`. Default `100Mi`. From v0.5. |
| `spec.workload.mode` | string | `Deployment` (default); `OnDemand`: scaled to zero with KEDA and its HTTP add-on, see [OnDemand](https://crewkube.com/concepts/agent/#ondemand); or `Job`: each asynchronous run in a Job of its own, synchronous calls refused, see [Job](https://crewkube.com/concepts/agent/#job). An interface with a `session` is refused with `Job`. |
| `spec.workload.onDemand.maxReplicas` | int | For `OnDemand`: the most replicas KEDA starts. Default 10. |
| `spec.workload.onDemand.idleTimeout` | duration | For `OnDemand`: how long without calls or runs before the agent scales to zero. Default `5m`. |
| `spec.workload.replicas` | int | Replicas. Unset, the agent starts with one replica and the operator leaves the count to a HorizontalPodAutoscaler or `kubectl scale`. Set, the operator keeps it; above 1 it adds a PodDisruptionBudget. Not with `OnDemand`. With `Job`, the replicas that accept runs. |
| `spec.workload.resources.gate` | ResourceRequirements | Resources of the `crewkube-gate` container. Default requests 50m CPU, 64Mi memory. |
| `spec.workload.resources.runner` | ResourceRequirements | Resources of the runner container. Default requests 100m CPU, 128Mi memory. |
| `spec.workload.runtimeClassName` | string | A [RuntimeClass](https://kubernetes.io/docs/concepts/containers/runtime-class/) the agent's Pods run under, such as a gVisor or Kata sandbox, see [Sandbox runtimes](https://crewkube.com/concepts/security/#sandbox-runtimes). Not rolled out while it does not exist (`ResolvedRefs` `False`, reason `RuntimeClassNotFound`). |
| `status.endpoint` | string | The agent's in-cluster address, `http://<name>.<namespace>.svc`. |
| `status.configDigest` | string | Digest of the effective configuration the agent runs; recorded in every audit line. |
| `status.pendingDigest` | string | A new configuration an AgentPolicy holds back until its [evaluations](#gating-rollouts) passed on it. |
| `status.revision` | int | Number of the revision the agent runs: a ControllerRevision named `<agent>-<configDigest>`. The newest ten are kept. |
| `status.images[]` | `{container, imageID}` | The image digests the running Pods report, so a moved tag is visible. |
| `status.policies[]` | strings | The [AgentPolicies](#agentpolicy) that cover the agent. |
| `status.effectiveBudget` | Budget | The agent's budget under the policies' ceilings. |
| `status.evaluations[]` | `{name, revision, phase}` | The [AgentEvaluations](#agentevaluation) of the agent and the result of each one's last run. |
| `status.conditions` | list | `ResolvedRefs`, `WorkloadReady`, `Ready`, `Degraded`, and `PolicyCompliant` when a policy covers the agent; see [condition reasons](#condition-reasons). |

A budget arriving with a call from a peer (`Crewkube-Budget`, see [HTTP API](#headers)) lowers these limits for that call; it never raises them.

### Interface

| Field | Type | Meaning |
|---|---|---|
| `name` | string, required | Part of the route `/v1/interfaces/{name}/{version}`. |
| `version` | string, required | Such as `v1`. A deployed version cannot change incompatibly. |
| `description` | string | Shown in discovery and OpenAPI. |
| `instructions` | string | Added to the agent's instructions for this interface. |
| `contract` | string | An [InterfaceContract](#interfacecontract) of the namespace whose version named like this interface's gives `description`, `inputSchema`, and `outputSchema` or `decision`; those are then not set here. |
| `inputSchema` | JSON Schema 2020-12, required without `contract` | Schema of the request body. |
| `outputSchema` | JSON Schema 2020-12 | Schema of the response body. Not with `decision`. |
| `decision.options` | map of name to description | Makes this a decision interface: the answer is one option. Adding or renaming an option needs a new version. |
| `decision.reason` | bool | Adds a short `reason` to the answer. |
| `decision.examples[]` | `{input, decision}` | Example inputs and their decisions for the model. Each input must match `inputSchema`, each decision must be an option. |
| `decision.minConfidence` | number, 0 < x ≤ 1 | The lowest confidence a decision may have. Needs a provider with token probabilities, else `ConfidenceUnsupported`. |
| `decision.whenUnsure` | string | The option a decision below `minConfidence`, or without a confidence, becomes. Required with `minConfidence`. |
| `guardrails.input[]`, `guardrails.output[]`, `guardrails.toolResults[]` | list of [Guardrail](#guardrail) | Checks on the input before the runner sees it, on the output before the caller does, and on every tool and peer result before the runner sees it; at most 16 each. |
| `session.ttl` | duration | How long a session is kept after its last turn. Default `24h`. Needs a [StateStore](#statestore) serving `sessions`, else `SessionStoreUnavailable` ([Sessions](https://crewkube.com/concepts/interfaces/#sessions)). |
| `session.maxTurns` | int, 1–1000 | The newest turns kept and sent to the runner. Default 50. |
| `session.maxHistoryTokens` | int | Sends the runner only the newest turns that fit, estimated at four bytes a token. |
| `session.owner` | `user` \| `caller` | Whose session it is: the user in the user context (default; the caller without one), or the caller, for group conversations through a trusted front end. |
| `session.stateSchema` | JSON Schema 2020-12, ≤ 8 KiB | A small state the runner carries from turn to turn, validated by the gate and never returned to the caller. Needs a runner with `history`. |
| `allowedCallers[]` | list of [Caller](#caller) | Who may call this interface. Without callers, nobody can. |
| `requireUserContext` | bool | Refuses calls without `Crewkube-User` with `400 UserContextRequired`. |
| `requireVerifiedUser` | bool | Refuses calls without a `Crewkube-User-Token` that the gate verified against an issuer in the chart's `userIssuers`, with `400 UserContextRequired` ([Verified users](https://crewkube.com/concepts/security/)). Implies `requireUserContext`. |

A decision interface answers `{"decision": <option>, "unsure": false}`, plus `"reason"` when `decision.reason` is set and `"confidence"` when the model reports token probabilities. Confidence is the joint probability of the tokens that spell the chosen option. Below `minConfidence`, the answer is `whenUnsure` with `"unsure": true`. Its generated schema appears in OpenAPI.

### Guardrail

Each entry is a built-in `check`, a `cel` rule, or a guard `agent`. Guardrails run in order; input guardrails before an asynchronous run is stored.

| Field | Meaning |
|---|---|
| `check` | `secrets` (private keys, cloud, Git host, and model provider tokens, JWTs), `pii` (see `types`), `size`, or `denylist`. Applies to every string of the JSON value. |
| `cel` | A rule on the JSON value, named `self`, that must be true, such as `self.refund.amount <= 500`. A rule that cannot be evaluated fails. |
| `agent`, `interface` (default `check`), `version` (default `v1`) | A guard: an Agent of the namespace whose interface answers an object with a required boolean `allow` and a `reason`. The gate posts the JSON value to it with the agent's own token, so the guard must list this agent in `allowedCallers`. A guard that does not answer blocks. Guard calls are not charged to the call's budget; the audit line counts them as `guardCalls`. |
| `action` | `block` (default; input `422 GuardrailViolation`, output `502 OutputBlocked`, tool result: the runner gets a `GuardrailViolation` tool error), `redact` (not for a guard agent) (replaces each match with `[REDACTED:<type>]`, then checks the schema again; for `secrets`, `pii`, `denylist`), or `flag` (only records it). |
| `types` | For `pii`: any of `email`, `phone`, `iban`, `card`, `ip`. Default all. |
| `maxBytes`, `maxLength` | For `size`: the whole value in bytes, every string in characters. |
| `words`, `patterns` | For `denylist`: whole words ignoring case, and RE2 regular expressions. |

The decision of every guardrail that matched is in the audit line and the metric `crewkube_guardrail_decisions_total`, never the matched content.

### Caller

| Field | Meaning |
|---|---|
| `serviceAccount` | A ServiceAccount of the agent's namespace. |
| `agent` | An Agent of the agent's namespace; it calls with its own ServiceAccount. |
| `trigger` | An [AgentTrigger](#agenttrigger) of the agent's namespace; it calls with its ServiceAccount `trigger-<name>` and sends no user context. |
| `flow` | A [Flow](#flow) of the agent's namespace; its steps call with its ServiceAccount `flow-<name>`. With `assertsUser`, the run's user context reaches the agent. |
| `agentSelector` | Every other Agent of the namespace with these labels; `{}` allows them all. For a guard agent that serves every agent a policy covers. Not with `assertsUser`. |
| `issuer` | `{name, groups}`, from v0.5: callers outside the cluster with an OAuth bearer token of the trusted issuer `name` (the chart's `userIssuers`), issued for the audience `crewkube.com/<namespace>/<agent>`; with `groups`, only users in one of them (the issuer's `groupsClaim`). The token's user is the caller and a verified user context. An issuer the chart does not name: `IssuerNotFound`. Not with `assertsUser`, and not on a Flow. See [Callers outside the cluster](https://crewkube.com/concepts/security/#callers-outside-the-cluster). |
| `assertsUser` | Trusts the caller to send a user context (`Crewkube-User`). From any other caller, a call with one is refused with `403 Forbidden`. |

Removing a caller revokes its access as soon as the agent's gate has the new configuration; the caller needs no change.

### Tool

| Field | Type | Meaning |
|---|---|---|
| `name` | string, required | The name the model calls the tool by. |
| `description` | string, required | What the tool does and when to use it. The model sees this description, never a server's. |
| `target` | required | Exactly one of `agent`, `service`, or `toolProvider`. |
| `budgetShare` | int, 1–100 | For an `agent` target: the percent of the remaining budget a call gets. Default: an equal share of what remains among the calls in flight and the caller. |
| `approval.approvers[]` | list of [Caller](#caller), 1–16, required in `approval` | Who may approve or reject a held call ([Approval](https://crewkube.com/concepts/tools/#approval)). They see the call's arguments. |
| `approval.timeout` | duration | How long a call waits; unanswered, it is rejected. Default and maximum: the run's remaining deadline. |

| Target | Fields | Meaning |
|---|---|---|
| `agent` | `name`, `interface` (default `ask`), `version` (default `v1`) | An interface of another Agent of the namespace; its input schema is the tool's. The peer must list this agent in the interface's `allowedCallers`. |
| `service` | `serviceRef {name, port}` (port by number or name), `method` (`POST` default, `PUT`, `PATCH`), `path`, `inputSchema`, `outputSchema`, or `contract {name, version}` instead of the schemas | One HTTP operation of a Service of the namespace; the arguments are its JSON body. A response that does not match `outputSchema` is a failed call. With `contract`, an [InterfaceContract](#interfacecontract) version gives both schemas. |
| `toolProvider` | `name`, `tool`, `inputSchema`, `outputSchema` | One tool of a [ToolProvider](#toolprovider). A pinned `inputSchema` refuses calls while the server's differs. |

The gate makes every tool call with the agent's own token (audience `crewkube.com/<namespace>` for peers, `crewkube.com/<namespace>/<service>` for Services), the call chain, an idempotency key, and the user context. A call chain that comes back to an agent ends the call with `422 CallCycle`.

## ModelProvider

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
```

| Field | Type | Meaning |
|---|---|---|
| `spec.type` | string, required | `openai`, `anthropic`, `gemini`, `azure-openai`, or `openai-compatible`. |
| `spec.url` | string | Base URL of the provider's API. Defaults exist for `openai`, `anthropic`, and `gemini`; required for the others. |
| `spec.credentialRef` | `{name, key}` | The Secret key with the API key. The Secret must name this provider in its annotation `crewkube.com/usable-by: modelprovider/<name>` (comma-separated for several, or `*` for every provider). The admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.access[].agentSelector` | LabelSelector | Which Agents of the namespace may use the provider; an Agent matching any entry may. Default: every Agent. |
| `spec.capabilities[]` | strings | `tokenProbabilities`: an `openai-compatible` provider returns token probabilities (logprobs), which decision confidence needs. `openai` and `azure-openai` have them by type, except OpenAI's reasoning models: when a model refuses `logprobs`, the built-in runner calls again without them, and its decisions carry no confidence. |
| `spec.models[]` | list, map keyed by `name` | Settings for single model names, sent with every request for that model: `name` (required, as in an Agent's `model.name`), `temperature` (0 to 2), `maxOutputTokens` (at least 1; capped by the run's token limit), `pricing` (below). A model not listed gets the provider's defaults. At most 64. |
| `spec.models[].pricing.input`, `.output` | strings, required | The model's price per million input (prompt) and output (completion) tokens, decimal amounts in the cluster's currency such as `"3"` or `"0.15"`, for [cost budgets](#agent). Only the gate sees them, never the runner. From v0.4. |
| `status.gateway` | bool | `true` when Agents reach the provider through the namespace's model gateway. |
| `status.usedBy` | int | Number of Agents using the provider. |
| `status.conditions` | list | `Ready`. |

A provider with a key, or with a URL outside the cluster, is reached through a model gateway that CrewKube runs in the namespace. The gateway holds the key and is the only workload with internet access. A provider in the cluster without a key is called directly by each agent's gate.

OpenAI's reasoning models refuse tools in Chat Completions at their default reasoning effort. When a model answers that, the built-in runner sends tool calls with `reasoning_effort: none`, so these models call tools without reasoning.

The gateway runs two replicas, each requesting 50m CPU and 64Mi memory. The Helm value `modelGateway` (`replicas`, `resources`) sizes the gateways of all namespaces, for example `--set modelGateway.resources.limits.memory=128Mi` for many parallel streaming calls.

**Existing gateways.** A gateway such as LiteLLM is a provider of type `openai-compatible`. The gate sends it `Crewkube-Agent`, `Crewkube-Run-Id`, the remaining deadline as `Crewkube-Budget: duration=<ms>ms`, and `traceparent`, and records the model it answered with (`servedModel`), so a model switched behind an alias shows. The gate is the only one that retries a `429`: at most three times, after `Retry-After`, within the call's deadline; the gateway should not retry. `make gateway-contract URL=… MODEL=…` checks a gateway against this contract.

## ToolProvider

```yaml
apiVersion: crewkube.com/v1beta1
kind: ToolProvider
```

One connection to an existing MCP server. Agents use its tools by name with the [`toolProvider` tool target](#tool); the operator never connects to the server, each agent's gate does.

| Field | Type | Meaning |
|---|---|---|
| `spec.protocol` | string, required | `mcp`: MCP over Streamable HTTP, version 2026-07-28 with a fallback to 2025-11-25. `a2a` (from v0.5): an [A2A agent](#a2a-agents) that CrewKube does not run, A2A 1.0 over JSON-RPC. |
| `spec.serviceRef` | `{name, port}` | A Service of the namespace and its port, by number or name. One of `serviceRef` and `url`. |
| `spec.path` | string | Path of the MCP or A2A endpoint with `serviceRef`. Default `/mcp`. |
| `spec.url` | string | The server's endpoint in another namespace, such as `http://x.tools.svc/mcp`, or, from v0.5, outside the cluster, such as `https://mcp.example.com/mcp`. Outside the cluster only `https` is allowed (else `InvalidURL`), and agents reach it through the namespace's [egress gateway](#servers-outside-the-cluster). |
| `spec.credentialRef` | `{name, key, header}` | A credential sent instead of the agent's token, for servers that cannot verify Kubernetes tokens: by the gate, or for a server outside the cluster by the egress gateway, so it never enters an agent Pod. Sent in `header` unchanged, default `Authorization: Bearer <credential>`. The Secret must list `toolprovider/<name>` in its `crewkube.com/usable-by` annotation; the admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.access[].agentSelector` | LabelSelector | Which Agents of the namespace may use the server. Default: every Agent. |
| `status.address` | string | The endpoint as the gates call it. |
| `status.usedBy` | int | Agents with a tool on this server that `access` admits. |
| `status.conditions` | list | `Ready`, and `Degraded` while Agents report the server failing ("n of m Agents ..."). |

Without a credential, the gate sends a ServiceAccount token of the agent with the audience `crewkube.com/<namespace>/<toolprovider>`, which the server can verify with a TokenReview. Gates discover the granted tools at startup and every 30 seconds; a missing tool or an unreachable server makes the Agent `Degraded`.

### A2A agents

From v0.5, a ToolProvider with `protocol: a2a` names an A2A agent's JSON-RPC endpoint; each tool on it is one of the agent's skills (`tool` is the skill ID) and needs an `inputSchema` (else `InputSchemaRequired`), because an agent card describes skills in words only. The gate reads the agent card at `/.well-known/agent-card.json` of the endpoint's origin at startup and every 30 seconds; an unreachable agent or a skill missing from the card makes the Agent `Degraded`. It never follows the URLs inside the card: calls go to the ToolProvider's address.

A call sends the arguments as one data part with `SendMessage` (header `A2A-Version: 1.0`), then follows the task until it ends. A completed task answers its first data part, else its text as `{"text": …}`, validated against an `outputSchema` when the tool has one. A failed, rejected, or cancelled task, or one asking for input, is a tool error (`ToolFailed`) the model can adapt to. When the run's deadline passes first, the gate cancels the task. The agent gets the same token, credential, user context, and call chain headers as an MCP server.

### Servers outside the cluster

From v0.5, a namespace with a ToolProvider whose `url` is outside the cluster gets an **egress gateway**: the Deployment `crewkube-egress-gateway` (two replicas, the gate image in egress mode), its Service, ServiceAccount, NetworkPolicies, and a PodDisruptionBudget that lets a node drain take one replica at a time. The operator generates it and removes it with the last such ToolProvider. It is the only way from the namespace's agents to the internet for tools:

- **No open proxy.** The gate calls `http://crewkube-egress-gateway/toolproviders/<name>` with a token for the gateway (audience `crewkube.com/<namespace>/egress-gateway`). The gateway checks that the calling Agent has a tool on that ToolProvider and that its `access` admits it, then sends the call to the ToolProvider's own `url` (for an A2A agent, `.../agent-card` reads its card from the origin of that `url`). No caller ever names an address. A `Hard` [egress rule](#agentpolicy) of an AgentPolicy covering the Agent that does not allow the host refuses the call (`403`).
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

## StateStore

```yaml
apiVersion: crewkube.com/v1beta1
kind: StateStore
```

One connection to a Redis or PostgreSQL server, or an S3-compatible object store, that holds the state of its namespace's agents: sessions, long-term memory, and knowledge on either server, asynchronous runs on PostgreSQL, and [artifacts](#artifacts) on S3. Agents need no field: an Agent with a session-enabled interface uses the store serving `sessions`. Unlike a ToolProvider, the operator connects to the store itself, to check it before any data lands.

```yaml
apiVersion: crewkube.com/v1beta1
kind: StateStore
metadata:
  name: sessions
  namespace: support
spec:
  type: redis
  url: redis://redis.data.svc:6379
  username: crewkube-support
  credentialRef:
    name: support-redis        # annotated crewkube.com/usable-by: statestore/sessions
    key: password
  serves: [sessions]
```

| Field | Type | Meaning |
|---|---|---|
| `spec.type` | string, required | `redis`: Redis, or a server with the same commands. `postgresql`: PostgreSQL 16 or later. `s3`: an S3-compatible object store, from v0.5. |
| `spec.url` | string, required | `redis://host:port`, or `rediss://` for TLS; `postgresql://host:port/database`, with parameters such as `?sslmode=require`; `https://host/bucket` (or `http://`), with `?region=` when the store needs one (default `us-east-1`). No user or password in the URL. Use the Service's full name, such as `redis.data.svc`: the operator and the gates resolve it from their own namespaces. |
| `spec.username` | string | The Redis ACL user, default `default`; the PostgreSQL role, required; the S3 access key ID, required. |
| `spec.credentialRef` | `{name, key}`, required | The user's password; for S3 the secret access key. The Secret must list `statestore/<name>` in its `crewkube.com/usable-by` annotation; the admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.serves` | list, required | The state the store holds: `sessions`, `memory` (long-term memory and knowledge), `runs` (PostgreSQL only), `artifacts` (S3, and only it). |
| `spec.presignedURLs` | bool | S3: callers download artifacts from a presigned URL the gate redirects to, instead of through the gate. The store must be reachable from the callers. |
| `status.serves` | list | The purposes it holds: those of `spec.serves` that no older StateStore claims. |
| `status.vectorSearch` | bool | PostgreSQL: the [pgvector](https://github.com/pgvector/pgvector) extension (`vector`) is installed in the database, in a schema the role may use, so the store can hold [vector memories](#agentmemory). The database owner installs it once: `CREATE EXTENSION vector;`. Redis: the credential may use the Query Engine. |
| `status.lastChecked` | time | When the operator last checked the store. |
| `status.conditions` | list | `Ready`. |

### Checks

The operator checks a store when it or its Secret changes, and every 10 minutes, so a credential widened later is noticed. `Ready` is `False` with:

| Reason | Meaning |
|---|---|
| `StoreConflict` | An older StateStore of the namespace serves the same purpose. It keeps serving; nothing switches silently. |
| `StoreNotIsolated` | Redis: the credential can read or write keys outside `crewkube:<namespace>:`, run `KEYS` or `SCAN`, which list every namespace's keys, or run `FT._LIST`, `FT.DICT*`, or `FT.CONFIG`, which name every namespace's indexes or are shared by all. PostgreSQL: the role is a superuser, bypasses row security, may read or write all data, may create schemas, or can use another `crewkube_` schema. S3: the access key can read or write objects outside `<namespace>/`, or list the whole bucket. |
| `StoreAccessDenied` | The credential cannot write under `crewkube:<namespace>:` (S3: `<namespace>/`, or cannot list or delete there), or the password is wrong. PostgreSQL: the schema `crewkube_<namespace>` does not exist, or the role lacks `USAGE` and `CREATE` on it. |
| `StoreUnsuitable` | Redis serving `memory`: the server has no Query Engine (Redis 8 or later has it built in). |
| `StoreUnreachable` | The server does not answer. |
| `SecretNotFound`, `SecretNotUsable`, `SecretKeyMissing` | The credential cannot be used. |

Give each namespace its own Redis user, limited to its key prefix and without commands that see other keys:

```text
ACL SETUSER crewkube-support on >PASSWORD resetkeys ~crewkube:support:* resetchannels -@all +@connection +@read +@write +@transaction -@dangerous -scan
```

For `memory`, Redis 8 or later also lets the user search with its Query Engine, without the commands that see other namespaces' indexes or share data between them:

```text
ACL SETUSER crewkube-support on >PASSWORD resetkeys ~crewkube:support:* resetchannels -@all +@connection +@read +@write +@transaction -@dangerous -scan +@search -ft._list -ft.dictadd -ft.dictdel -ft.dictdump -ft.config
```

The gates keep each memory's and knowledge's records as hashes under `crewkube:<namespace>:memory:<name>:` and `crewkube:<namespace>:knowledge:<name>:`, with one index each; they create the indexes themselves under random names, kept in `crewkube:<namespace>:indexes`, because Redis tells anyone whether an index of a given name exists, and Redis deletes a record when it expires. Records are only as durable as the server: run it with persistence (AOF or RDB) and `maxmemory-policy noeviction`, which the operator cannot check without administrative commands. Valkey's search module differs, so a Valkey store serves sessions only.

#### PostgreSQL

The database owner creates one schema and one role per namespace; the schema is `crewkube_` and the namespace, with `-` written as `_`. The gates create and migrate their own tables in it (table `crewkube_migrations` records the version) and delete expired sessions every 10 minutes:

```sql
CREATE ROLE crewkube_support LOGIN PASSWORD 'PASSWORD';
CREATE SCHEMA crewkube_support;
GRANT USAGE, CREATE ON SCHEMA crewkube_support TO crewkube_support;
```

#### Runs

A PostgreSQL store serving `runs` holds the namespace's new asynchronous runs instead of [AgentRun](#agentrun) objects: `kubectl get agentruns` no longer shows them, and the gate's HTTP API (`GET /v1/runs`, `kubectl crewkube runs`) is the way to read them. The gates claim queued runs with a conditional update, as with AgentRuns; each gate marks its Pod alive every 30 seconds, and a running run whose Pod was last seen 2 minutes ago is `Interrupted`. Runs are deleted 7 days after they were accepted. Runs of a deleted Agent stay until then. The operator counts queued runs for [OnDemand](https://crewkube.com/concepts/agent/#ondemand) agents with the store's credential. Runs already stored as AgentRuns are not moved. Only this store keeps a runner's checkpoints, so only its `Interrupted` runs can be resumed (`POST /v1/runs/{id}:resume`).

There is no in-memory store for development; one Redis or PostgreSQL Pod is enough. Whoever may change a StateStore decides where users' conversations are kept: grant that like access to Secrets. Sessions are not moved when the store changes. `kubectl crewkube user erase` deletes one user's sessions, runs, and memory records from the namespace's stores ([kubectl plugin](#kubectl-crewkube)); on Redis it finds a user's sessions through a set per user under `crewkube:<namespace>:users:`, named by a digest of the user, since the credential may not `SCAN`.

#### Artifacts

An `s3` store serving `artifacts` keeps the files runs write ([HTTP API](#artifacts)), under `<namespace>/<agent>/<run ID>/<name>` in its bucket. Any S3-compatible store works: AWS S3, Ceph, Garage, SeaweedFS, and others. Give each namespace its own access key, allowed only its prefix, for example on AWS:

```json
{"Version": "2012-10-17", "Statement": [
  {"Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"],
   "Resource": "arn:aws:s3:::agents/support/*"},
  {"Effect": "Allow", "Action": "s3:ListBucket", "Resource": "arn:aws:s3:::agents",
   "Condition": {"StringLike": {"s3:prefix": "support/*"}}}]}
```

The operator deletes the namespace's artifacts 7 days after they were written, at its check every 10 minutes, so the bucket needs no lifecycle rule. The gates hold the access key; runners never see it.

## Skill

```yaml
apiVersion: crewkube.com/v1beta1
kind: Skill
```

A skill is inline (`description` and `instructions`) or comes from an OCI artifact (`source`), never both.

| Field | Type | Meaning |
|---|---|---|
| `spec.description` | string | What the skill is for and when to use it; all the model sees until it loads the skill. Required for an inline skill. |
| `spec.instructions` | string | The steps the agent follows once it loads the skill. Together with the description it becomes `SKILL.md`. Required for an inline skill. |
| `spec.files` | map of path to text | Other files by clean relative path, such as `references/api.md`. Files under `scripts/` are scripts. Inline only. |
| `spec.source.oci.reference` | string | An Agent Skills OCI artifact pinned by digest, `<registry>/<repository>@sha256:<digest>`. Tags are refused. |
| `spec.source.oci.pullSecretRef.name` | string | A Secret of type `kubernetes.io/dockerconfigjson` for a private registry. It must list `skill/<name>` in its `crewkube.com/usable-by` annotation; the admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.source.oci.plainHTTP` | bool | The registry speaks HTTP without TLS. |
| `spec.requires.tools[]` | strings | Tools an Agent must declare to use the skill (`SkillToolMissing`). |
| `status.source` | string | `inline` or `oci`. |
| `status.description`, `status.digest`, `status.files`, `status.scripts`, `status.usedBy` | | The description (from `SKILL.md` for OCI), the content or manifest digest, the files, whether it has scripts, and how many Agents use it. |

The skill name has lowercase letters, digits, and single hyphens, at most 64 characters. An inline skill has at most 256 KiB.

**OCI skills.** The artifact uses the Agent Skills OCI format (artifact type `application/vnd.agentskills.skill.v1`): one tar+gzip layer, at most 10 MiB, holding the skill folder or `SKILL.md` at its root. `SKILL.md` needs a `description` in its frontmatter; a `name` there must equal the Skill's. Agent Pods have no internet access, so the registry must run inside the cluster, such as a pull-through mirror at `registry.skills.svc:5000`; the egress gateway serves tool calls only. The operator checks the artifact once per digest; each agent Pod that uses it fetches it again in an init container, checks the digests, and gives the runner the files read-only. Only that init container sees the pull secret.

## Application

```yaml
apiVersion: crewkube.com/v1beta1
kind: Application
```

An optional group of Agents with aggregate status. Agents join with `spec.applicationRef.name`; the Application only reports and never creates or changes workloads. Agents and their Application can be applied in any order.

| Field | Type | Meaning |
|---|---|---|
| `spec.description` | string | What the application does, for people and the [catalog](#kubectl-crewkube). |
| `status.agents` | strings | The members' names, sorted. |
| `status.readyAgents` | int | Members that are `Ready`. |
| `status.unresolved` | strings | Members whose references do not resolve, as `<agent>: <reason>`, such as a tool target that does not exist. |
| `status.conditions` | list | `Ready`: `AllReady`, `MembersNotReady`, or `NoMembers`. |

## AgentRun

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentRun
```

An asynchronous run, stored by the agent's gate when a caller sends `Prefer: respond-async` (see [HTTP API](#asynchronous-runs)), unless a PostgreSQL [StateStore](#runs) serves the namespace's runs. Only gates write AgentRuns; callers read them through the HTTP API, which checks that they started the run. Payloads are user data: grant `agentruns` only to those who may read every input and output of the namespace (the chart's `crewkube-author` role does not include them).

| Field | Meaning |
|---|---|
| `spec.agent`, `spec.interface`, `spec.version` | What was called. |
| `spec.caller` | The caller's token subject; only it can read or cancel the run. |
| `spec.user`, `spec.userIssuer` | The trusted user context the run acts for. |
| `spec.callChain`, `spec.budget` | The incoming `Crewkube-Call-Chain` and `Crewkube-Budget`. |
| `spec.input` | The request body, at most 256 KiB. |
| `spec.cancelRequested` | Asks the gate that runs it to stop. |
| `status.phase` | `Accepted`, `Running`, `AwaitingApproval` (a tool call waits for an approver), `Succeeded`, `Failed`, `Cancelled`, or `Interrupted` (the Pod or runner was lost; AgentRuns are not resumed: checkpoints need a PostgreSQL [StateStore](#runs)). |
| `status.pod`, `status.revision` | The Pod and the agent revision that ran it. |
| `status.servedModel` | The model that answered the last model call, as the provider or gateway reported it. |
| `status.startTime`, `status.completionTime` | |
| `status.output` | Output of a succeeded run. |
| `status.error` | `{code, detail}` of a failed, cancelled, or interrupted run. |
| `status.timeline[]` | Phase changes and tool calls (tool, idempotency key, status, duration, peer run ID), and approval answers (`approval`: `approved`, `rejected`, or `timedOut`; `by`), never payloads. |
| `status.approvals` | The tool calls that needed an approval, by idempotency key: `tool`, `arguments`, `expires`, then `decision`, `by`, `reason`, `time`. The arguments are user data: approvers read them through the gate. |

Limits: 100 accepted or running runs per agent and 1,000 per namespace (more get `429 RateLimited`); runs are deleted seven days after acceptance or with their Agent.

## Condition reasons

Agent:

| Reason | Condition | Meaning |
|---|---|---|
| `Ready` | `Ready` | The agent accepts calls. |
| `LastConfiguration` | `Ready` (True) | The agent serves its last valid configuration; `ResolvedRefs` says what is wrong with the current spec. |
| `NoAllowedCallers` | `Ready` | Deployed, but no interface has an allowed caller. |
| `PolicyViolation` | `Ready` (False), `PolicyCompliant` (False) | The agent violates an [AgentPolicy](#agentpolicy) rule; the message names the policy, rule, and field. On `Ready`: a new agent is not deployed, or a running one is suspended under a `Hard` rule. |
| `Compliant` | `PolicyCompliant` (True) | The agent meets every policy that covers it. Without a covering policy the condition is absent. |
| `RollingOut`, `Available` | `WorkloadReady` | The Deployment is rolling out, or all replicas are available. |
| `ScaledToZero` | `WorkloadReady` | An `OnDemand` agent has no replica; the next call or queued run starts one. |
| `OnDemandUnavailable` | `ResolvedRefs` | `workload.mode: OnDemand`, but KEDA, its HTTP add-on, or the add-on's interceptor is missing. The Agent is not rolled out. |
| `DependencyFailing`, `Healthy` | `Degraded` | A gate reported its model, a tool, or a tool server failing within the last five minutes; the message names them (`model`, `tool/<name>`, `toolprovider/<name>`, or `runner` with `UnsupportedCapability` when the runner lacks a capability the Agent needs; such a gate stays not ready). `Degraded` never changes readiness or traffic. |
| `ModelProviderNotFound`, `ModelProviderNotReady`, `ModelProviderAccessDenied` | `ResolvedRefs` | The ModelProvider is missing, not ready, or does not admit this Agent. |
| `ProfileNotFound` | `ResolvedRefs` | The [AgentProfile](#agentprofile) the Agent names does not exist. |
| `ConfidenceUnsupported` | `ResolvedRefs` | `minConfidence` is set, but the provider has no token probabilities. |
| `SkillNotFound`, `SkillNotReady`, `SkillsTooLarge` | `ResolvedRefs` | A skill is missing, invalid, or not fetched yet, or the inline skills together are too large. |
| `SkillToolMissing` | `ResolvedRefs` | A skill requires a tool the Agent does not declare. |
| `ArtifactStoreUnavailable` | `ResolvedRefs` | A StateStore in the namespace serves `artifacts`, and it is not ready. |
| `RunStoreUnavailable` | `ResolvedRefs` | A StateStore in the namespace serves `runs`, and it is not ready. The Agent's async runs never move silently to another store; a running Agent keeps its last configuration. |
| `MemoryAccessDenied` | `ResolvedRefs` | An [AgentMemory](#agentmemory) the Agent names does not exist or grants it no access. |
| `KnowledgeAccessDenied` | `ResolvedRefs` | An [AgentKnowledge](#agentknowledge) the Agent names does not exist or grants it no access. |
| `MemoryStoreUnavailable` | `ResolvedRefs` | The Agent uses a memory or knowledge, but no ready StateStore in the namespace serves `memory`. |
| `StoreUnsuitable` | `ResolvedRefs` | The Agent uses a vector memory or knowledge, but the StateStore serving `memory` has no pgvector (`status.vectorSearch` is false). |
| `EmbeddingUnsupported` | `ResolvedRefs` | A vector memory's or knowledge's embedding provider is not of type `openai` or `openai-compatible`. A missing or not admitting provider is `ModelProviderNotFound` or `ModelProviderAccessDenied`. |
| `SessionStoreUnavailable` | `ResolvedRefs` | An interface has a `session`, but no ready StateStore in the namespace serves `sessions`. |
| `UnsupportedCapability` | `ResolvedRefs` | A skill has scripts, the runner cannot run code, and `ignoreScripts` is not set. |
| `ToolTargetNotFound` | `ResolvedRefs` | A tool's peer Agent, its interface version, or its Service or port does not exist. |
| `InvalidTool` | `ResolvedRefs` | A tool is invalid, for example a schema that does not compile or an agent calling itself. |
| `ToolProviderNotFound`, `ToolProviderNotReady`, `ToolProviderAccessDenied` | `ResolvedRefs` | The ToolProvider is missing, not ready, or does not admit this Agent. |
| `InputSchemaRequired` | `ResolvedRefs` | A tool on an A2A ToolProvider has no `inputSchema` (v0.5). |
| `IssuerNotFound` | `ResolvedRefs` | An `allowedCallers[].issuer` names no issuer of the chart's `userIssuers` (v0.5). |
| `InvalidSchema`, `InvalidLimits`, `InvalidGuardrail` | `ResolvedRefs` | An interface, a limit, or a guardrail (CEL rule, pattern, a guard whose interface does not answer `allow`) is invalid. |
| `GuardNotFound` | `ResolvedRefs` | A guardrail's guard agent, or its interface, does not exist. |
| `IncompatibleInterfaceChange` | `ResolvedRefs` | A change, of the Agent or of an InterfaceContract it implements, would break callers of a deployed version; add a new version instead. |
| `ContractNotFound` | `ResolvedRefs` | An interface's InterfaceContract does not exist. |
| `ContractVersionMissing` | `ResolvedRefs` | The InterfaceContract has no version named like the interface's. |
| `OwnershipConflict` | `Ready` | An object the operator would create already exists and belongs to someone else. |

ModelProvider: `SecretNotFound`, `SecretKeyMissing`, `SecretNotUsable`, `GatewayUnavailable`.

StateStore: `StoreConflict`, `StoreNotIsolated`, `StoreAccessDenied`, `StoreUnreachable`, `InvalidURL`, `SecretNotFound`, `SecretNotUsable`, `SecretKeyMissing` ([checks](#checks)).

ToolProvider: `ServiceNotFound`, `InvalidURL` (also an address outside the cluster without `https`), `EgressGatewayUnavailable` (the namespace's egress gateway has no available replica yet), `SecretNotFound`, `SecretNotUsable`; `Degraded` with `DependencyFailing` or `Healthy`.

Skill: `InvalidSkill`; for OCI skills also `EgressGatewayRequired` (registry outside the cluster), `PullFailed` (retried every minute), `SecretNotFound`, `SecretNotUsable`.

Application: `AllReady`, `MembersNotReady`, `NoMembers`.

InterfaceContract: `InvalidSchema`.

Flow: `InvalidStep`, `TargetNotFound`, `CallerNotAllowed`, `UserRequired`, `EngineNotInstalled` (the flow engine, or Argo Workflows for `engine: argo`), `OwnershipConflict` ([fields](#flow-fields)).

AgentTrigger: `TargetNotFound`, `CallerNotAllowed`, `InvalidInput`, `InputSchemaMismatch`, `OwnershipConflict` ([checks](#checks)).

AgentEvaluation (condition `Passed`): `ThresholdsMet`, `ThresholdNotMet`, `Running`, `TargetNotReady`, `EvaluationError`, `TargetNotFound`, `InvalidCase`, `CasesNotFound`, `OwnershipConflict` ([status](#status)).

## HTTP API

Every agent's Service listens on port 80. Every route except `/health/*` and `/.well-known/oauth-protected-resource` needs `Authorization: Bearer <ServiceAccount token>` with the audience `crewkube.com/<namespace of the agent>`, or, for an [issuer caller](https://crewkube.com/concepts/security/#callers-outside-the-cluster), a token of that issuer with the audience `crewkube.com/<namespace>/<agent>`.

| Route | Meaning |
|---|---|
| `POST /v1/interfaces/{name}/{version}` | Call an interface. The body is the input, the response body is the output; both are JSON and checked against the schemas. At most 1 MiB. |
| `GET /v1/interfaces` | The interfaces the caller may call. |
| `GET /v1/interfaces/{name}/{version}` | One interface with its input and output schema. |
| `GET /v1/openapi.json` | An OpenAPI 3.1 document of every interface version the caller may call. |
| `GET /v1/runs` | The caller's (and user's) asynchronous runs of the agent, newest first, among its 100 newest: `{"runs": [...]}` with ID, status, interface, version, and times, without input, output, or timeline. |
| `GET /v1/runs/{id}` | An asynchronous run: its status, and the output or error once it ended. |
| `GET /v1/runs/{id}/events` | The run's timeline as `text/event-stream`: one `timeline` event per entry (its `id` is the entry's position), then a `result` event with the status and output or error. `Last-Event-ID` continues after that entry. |
| `POST /v1/runs/{id}:cancel` | Cancels an asynchronous run. |
| `POST /v1/runs/{id}:approve`, `:reject` | Answers a tool call that waits for an [approval](https://crewkube.com/concepts/tools/#approval); only an approver of its tool may, and may also read the run with `GET /v1/runs/{id}` while the call waits. Body (optional): `{"call": "<idempotency key>", "reason": "..."}`; without `call`, the run's only waiting call. `204`; `409 ApprovalNotPending` when no such call waits for this approver. |
| `GET /v1/runs/{id}/artifacts/{name}` | An [artifact](#artifacts) the run wrote, for the caller (and user) of the run, also of a synchronous call; anyone else gets `404`. With `presignedURLs` on the store, a `307` redirect to a presigned URL valid for 15 minutes. |
| `POST /v1/runs/{id}:resume` | Resumes an `Interrupted` run from its runner's last checkpoint: `202` and the run is queued again. Only with a PostgreSQL run store and a runner that declares `checkpoints`; otherwise `409 ResumeUnsupported`. |
| `GET /v1/sessions/{id}` | A [session](#sessions) of the caller (and user): its turns, turn count, and state. |
| `DELETE /v1/sessions/{id}` | Deletes a session of the caller (and user). |
| `GET /v1/memory/{name}` | The caller's (or user's) records of an [AgentMemory](#agentmemory) the agent uses: `{"records": [...]}` with text, kind, times, and provenance, newest first, at most 1,000. See [Memory](#memory). |
| `DELETE /v1/memory/{name}` | Deletes all of them: `{"deleted": <count>}`. |
| `GET /v1/knowledge/{name}` | For an editor of an [AgentKnowledge](#agentknowledge) the agent uses: `{"records": [...]}` with key, text, source, editor, times, and digests, newest first, at most 1,000. See [Knowledge](#knowledge). |
| `PUT /v1/knowledge/{name}/records/{key}` | Writes one record, `{"text", "source"?}`: `201` for a new key, `200` for a replaced one, `{"key", "digest", "previous"}`. |
| `DELETE /v1/knowledge/{name}/records/{key}` | Deletes one record: `{"deleted": <key>}`, or `404`. |
| `POST /v1/knowledge/{name}/records` | Imports JSON Lines, one `{"key", "text", "source"?, "tags"?}` per line, at most 32 MiB: `{"created", "updated"}`. A malformed line is `400` and writes nothing; a refused record stops the import with its error. |
| `POST /a2a` | The [A2A adapter](#a2a): A2A 1.0 over JSON-RPC. |
| `GET /.well-known/agent-card.json` | The A2A agent card, with one skill per interface version the caller may call. |
| `POST /mcp` | The [MCP adapter](#mcp): the interfaces as MCP tools. |
| `GET /.well-known/oauth-protected-resource` | OAuth protected resource metadata (RFC 9728) for [callers outside the cluster](https://crewkube.com/concepts/security/#callers-outside-the-cluster), when an interface admits an issuer's callers: `resource` is the audience their token needs, `authorization_servers` the issuers. Else `404`. |
| `GET /health/live`, `GET /health/ready` | Probes. |

### Headers

| Header | Direction | Meaning |
|---|---|---|
| `Crewkube-Run-Id` | response | The run ID, which the audit line and traces record. |
| `Prefer: respond-async` | request | Runs the call asynchronously; see below. |
| `Idempotency-Key` | request | With `Prefer: respond-async`: the same caller, interface, and key return the existing run instead of a new one. |
| `Ce-Specversion`, `Ce-Id`, `Ce-Source`, `Ce-Type` | request | A [CloudEvent](https://cloudevents.io/) in binary mode: the body (its data) is the input, and the call is asynchronous without `Prefer`. Without `Idempotency-Key`, the (`source`, `id`) pair is the key, so a redelivered event returns its run. |
| `Crewkube-User`, `Crewkube-User-Issuer` | request | The end user the call acts for, percent-encoded. Accepted only from callers with `assertsUser`, passed unchanged to every tool call, never to the model. |
| `Crewkube-User-Token` | request | The end user's OIDC token. The gate verifies it against the chart's `userIssuers` and takes the user from it (no `assertsUser` needed); `Crewkube-User` and `-Issuer`, if sent, must match it. Passed on only to peer agents. An invalid token is `401 Unauthenticated`. |
| `Crewkube-Budget` | request | The remaining budget of the caller's call tree, such as `duration=40s, depth=2, toolCalls=10, modelCalls=5, tokens=20000, agentInvocations=3, cost=0.25` (cost a decimal amount). It lowers the agent's limits for this call. Gates send it on peer calls. |
| `Crewkube-Budget-Used` | response | What the call used, in the same form; the calling gate refunds the rest of the share it reserved. |
| `Crewkube-Call-Chain` | request | The agents the call passed through, comma-separated. A chain that already holds this agent is refused with `CallCycle`. |
| `Crewkube-Session-Id` | request, response | The [session](#sessions) of a turn. Leave it out to start one; the response names it. |
| `If-Match` | request | On a session turn: the turn count the caller expects, such as `"4"`. Another count is refused with `SessionConflict`. |
| `ETag` | response | On a session turn: the session's turn count after it, such as `"5"`. |

### Asynchronous runs

With `Prefer: respond-async`, the gate checks the call (token, caller, input schema, input guardrails), stores it as an [AgentRun](#agentrun) (or, when a PostgreSQL [StateStore](#statestore) serves `runs`, as a row in the namespace's schema), and answers `202 Accepted` with `{"runId", "status"}`, `Location: /v1/runs/{id}`, and `Crewkube-Run-Id`. Any replica of the agent runs it when a concurrency slot is free. Only the caller (and user) that started a run can read or cancel it; for anyone else it is `404 NotFound`. A run ends `Succeeded`, `Failed`, `Cancelled`, or `Interrupted`. An interrupted run is not resumed by itself; its caller can resume it with `POST /v1/runs/{id}:resume` when the namespace keeps runs in PostgreSQL and the agent's runner saved a checkpoint ([runtime contract](#custom-runners)). It goes on from that checkpoint, keeps its timeline, and numbers its tool calls after the recorded ones, so their `Idempotency-Key`s do not repeat.

### Streaming

With `Accept: text/event-stream`, a synchronous call answers `200` with `text/event-stream`: `delta` events `{"text"}` for display, then one `output` event with the validated output, or one `error` event with a problem ([Streaming](https://crewkube.com/concepts/interfaces/#streaming)). A failure before the first event is a plain problem response. The `Crewkube-Run-Id` and `Crewkube-Session-Id` headers come with the stream; `Crewkube-Budget-Used` and `ETag` do not: the `output` event's `id` is the session's turn count. `Prefer: respond-async` with a stream is refused with `InvalidInput`.

### Sessions

An interface with a `session` keeps a conversation ([Sessions](https://crewkube.com/concepts/interfaces/#sessions)). Every successful turn returns `Crewkube-Session-Id` and `ETag`; the next turn sends the ID, and `If-Match` with the ETag for safe retries. A session belongs to the user in the user context, or to the caller with `owner: caller` or without a user; for anyone else, and for another interface or version, it is `404 SessionNotFound`. Session turns are synchronous: `Prefer: respond-async` is refused with `InvalidInput`.

### Memory

`/v1/memory/{name}` is scoped exactly like the memory's tools: a `user` memory answers the records of the user in the user context (`Crewkube-User` from a caller with `assertsUser`, or a verified `Crewkube-User-Token`), a `caller` memory those of the caller, for requests without a user. The caller must be allowed on one of the agent's interfaces. The other partition kind is `403 MemoryAccessDenied`.

### Knowledge

`/v1/knowledge/{name}` answers only the knowledge's `editors`, any other caller `403 Forbidden`; being allowed on an interface is neither needed nor enough. A write runs the knowledge's guardrails (`422 GuardrailViolation`), and a text over 8 KiB or an invalid key is `400 InvalidInput`. In a vector knowledge, the gate embeds the text before it stores it; a failing embedding model is `502 ModelUnavailable`.

### Artifacts

Files too large for JSON travel by reference ([StateStore](#artifacts) `type: s3`). An interface schema marks a field with `"format": "crewkube-artifact"`; its value is a reference:

```json
{"uri": "s3://agents/support/summarizer/0b9e…/report.pdf", "mediaType": "application/pdf",
 "size": 48213, "digest": "sha256:9f2c…"}
```

The runner writes the file through its gate, which answers the reference; the run puts it in its output. The gate refuses an output whose references the run neither wrote nor got (`502 InvalidOutput`). The caller downloads the file from `GET /v1/runs/{id}/artifacts/{name}` (the run ID is in `Crewkube-Run-Id` and in the URI). It may pass the reference on unchanged, in the input of another call of an agent of the namespace; the gate checks that the file exists, matches the reference, and belongs to the same caller (and user), else `400 InvalidInput`. Artifacts are kept 7 days, like runs. Every download is in the audit log.

### A2A

From v0.5, every agent also speaks [A2A](https://a2a-protocol.org) 1.0 over JSON-RPC at `/a2a`, on the same port, token, caller checks, schemas, guardrails, budgets, and audit as the HTTP routes: each method is answered by the route it maps to.

| A2A | CrewKube |
|---|---|
| Agent card (`GET /.well-known/agent-card.json`) | Served to authenticated callers only. Skill ID = `<interface>/<version>` for each interface version the caller may call. |
| `SendMessage` | A call. The input is the message's first data part, else its text as `{"prompt": "<text>"}`. The metadata key `crewkube.com/interface` names the interface as `<name>/<version>`; a caller that may call just one interface may leave it out. The answer is a task: `completed` with the output as one data part, or `failed` with the problem's code and detail when the run started and failed. A call refused before it ran (input, caller, user context) is an A2A error instead. |
| `returnImmediately: true` | An [asynchronous run](#asynchronous-runs): a `submitted` task whose ID is the run ID. |
| Task ID | The run ID. `GetTask` reads the run (`submitted`, `working`, `completed`, `failed`, `canceled`); `CancelTask` cancels it. Only the caller (and user) that started it can read or cancel it. |
| Context ID | The [session](#sessions) ID, for an interface with a `session`: a message without one starts a session, a message with it continues it (synchronous only). Without a session, the context ID is the run ID. |

Not offered: streaming (`SendStreamingMessage`, `SubscribeToTask`), push notifications, `ListTasks` (use `GET /v1/runs`), the extended agent card, and messages to an existing task (a task is one call). User context and call chain go in the same headers as over HTTP. When an interface admits an issuer's callers, the card declares the issuer as an OpenID Connect security scheme.

### MCP

From v0.5, every agent is also an MCP server at `/mcp` (Streamable HTTP, MCP 2026-07-28 and 2025-11-25, stateless), on the same token, caller checks, schemas, guardrails, budgets, and audit as the HTTP routes:

- `tools/list` offers one tool `<name>_<version>` per interface version the caller may call, with its description and input schema, and its output schema when that is an object. Interfaces with a [session](#sessions), or whose input is not a JSON object, are not offered: MCP is stateless here, and its tools take objects.
- `tools/call` is the synchronous HTTP call. The output comes as JSON text and, when it is an object, as `structuredContent`; any refusal or failure (`InvalidInput`, `GuardrailViolation`, a failed run) is a result with `isError: true` carrying the problem, so a model can act on it.
- Asynchronous runs and sessions go over HTTP or [A2A](#a2a). Without a valid token the answer is `401`, with `WWW-Authenticate: Bearer resource_metadata="…/.well-known/oauth-protected-resource"` when an interface admits an issuer's callers.
- Limit: the metadata's `resource` is the token audience `crewkube.com/<namespace>/<agent>`, not the URL the client connects to. MCP clients that check it against that URL before signing the user in (as the MCP authorization spec asks) stop there. Get the token from the issuer yourself and configure the client to send it as `Authorization: Bearer <token>`.

### Errors

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details (`application/problem+json`) with a `code`:

| Status | `code` | Meaning |
|---|---|---|
| 400 | `InvalidInput` | The input does not match the interface's schema, or a header is invalid. |
| 400 | `UserContextRequired` | The interface requires `Crewkube-User`, or with `requireVerifiedUser` a verified `Crewkube-User-Token`. |
| 401 | `Unauthenticated` | No token, or a token that is invalid, expired, or for another audience; also an invalid `Crewkube-User-Token`. |
| 403 | `Forbidden` | The caller is not allowed on this interface, or sent a user context without `assertsUser`. |
| 403 | `MemoryAccessDenied` | On `/v1/memory`: a `user` memory without a user context, or a `caller` memory with one. |
| 409 | `KnowledgeFull` | On `/v1/knowledge`: a new key in a knowledge that holds its `maxRecords`. |
| 404 | `NotFound` | Unknown interface, version, or run. |
| 404 | `SessionNotFound` | Unknown or expired session, or one of another owner or interface version. |
| 409 | `SessionBusy` | Another turn of the session is running. |
| 409 | `ApprovalNotPending` | No call of the run waits for this approver, or several do and `call` names none of them. |
| 409 | `ResumeUnsupported` | The run is not `Interrupted`, the namespace's run store keeps no checkpoints, the agent's runner does not declare `checkpoints`, or it saved none. |
| 405 | `SyncNotSupported` | The agent runs in `Job` mode: send the call with `Prefer: respond-async`. |
| 412 | `SessionConflict` | `If-Match` names another turn count, or the session changed during the turn; the turn was not added. |
| 413 | `PayloadTooLarge` | The body is larger than 1 MiB, or larger than 256 KiB for an asynchronous run. |
| 422 | `BudgetExceeded` | The call reached a budget limit, here or in a peer agent below it. |
| 422 | `CallCycle` | A tool call would come back to an agent already in the call chain. |
| 422 | `GuardrailViolation` | An input guardrail blocked the call. |
| 429 | `RateLimited` | The agent's queue of asynchronous runs is full; retry after `Retry-After`. |
| 502 | `InvalidOutput` | The model's output does not match the schema, also after one repair. |
| 502 | `OutputBlocked` | An output guardrail blocked the answer. |
| 502 | `ToolFailed` | A tool failed in a way the runner could not recover from. |
| 502 | `ServerToolNotAllowed` | The agent's model request carried a tool the provider runs itself (web search, code execution, an MCP connector) that the Agent does not list in `model.serverTools`. |
| 503 | `PolicyViolation` | The agent is suspended: a policy change made it violate a `Hard` [AgentPolicy](#agentpolicy) rule. Not retryable until the agent or the policy is fixed. |
| 503 | `Overloaded` | The replica is at its concurrency limit; retry after `Retry-After`. |
| 503 | `ModelUnavailable` | The model provider did not answer or refused, or the gate's circuit breaker is open after three failures in a row (`Retry-After`). |
| 503 | `ArtifactsUnavailable` | An input names an artifact, and no artifact store serves the namespace, or it did not answer. |
| 503 | `SessionStoreUnavailable` | The session store did not answer; the turn was not added. |
| 504 | `DeadlineExceeded` | The call reached `maxDuration`. |
| 500 | `Internal` | An unexpected error in the agent. |

## Telemetry

### Metrics

On port 9090 at `/metrics`, admitted only from the namespaces in the chart value `agents.metricsNamespaces` (default `monitoring`). The chart value `agents.podMonitor.enabled` adds a PodMonitor that labels them with `agent`, and one for the generated model and egress gateways, whose requests name the calling agent themselves; `dashboards.enabled` adds a Grafana dashboard as a ConfigMap for the Grafana sidecar.

| Metric | Meaning |
|---|---|
| `crewkube_gate_calls_total`, `crewkube_gate_call_duration_seconds` | Calls by interface, version, and result. |
| `crewkube_gate_calls_in_flight`, `crewkube_gate_concurrency_limit` | Calls running now and the replica's limit. `blueprints/hello-agent/autoscaling.yaml` scales on calls in flight (needs a custom metrics adapter). |
| `crewkube_gate_async_runs_queued` | Asynchronous runs waiting for a replica. |
| `crewkube_gate_model_retries_total`, `crewkube_gate_model_breaker_open` | Retries after a provider `429`, and whether the circuit breaker is open. |
| `crewkube_gate_model_answers_total` | Model answers by requested and served model. |
| `crewkube_gate_memory_calls_total` | Memory tool calls by memory and operation (`search`, `save`, `forget`). |
| `crewkube_gate_adapter_calls_total` | Calls that arrived over the MCP or A2A adapter, by `adapter` (`mcp`, `a2a`) and the HTTP `status` of the interface route they map to. |
| `crewkube_gate_approvals_total` | Answered [tool approvals](https://crewkube.com/concepts/tools/#approval) by tool and decision (`approved`, `rejected`, `timedOut`). |
| `crewkube_gate_cost_total` | Cost of the agent's own model answers in the cluster's currency: estimated from the model's pricing, or as a model gateway reports it. Peer agents count their own. |
| `crewkube_decisions_total` | Decisions by interface, version, option, and `unsure`. |
| `crewkube_guardrail_decisions_total` | Guardrail matches by point, check, and action. |
| `crewkube_gate_session_turns_total` | Session turns appended, by interface, version, and `turn`: `first` starts a session, `later` continues one. |
| `crewkube_gate_policy_applied`, `crewkube_gate_policy_reload_errors_total` | The digest of the AgentPolicy settings the replica applies, and policy files it refused as invalid. |
| `crewkube_model_gateway_requests_total`, `crewkube_model_gateway_request_duration_seconds` | Requests through the model gateway. |

The operator serves its own metrics on port 8443 at `/metrics` over HTTPS; each scrape must be authorized, so bind the ClusterRole `crewkube-metrics-reader` to Prometheus' ServiceAccount. The chart value `operator.metrics.serviceMonitor.enabled` adds a ServiceMonitor for them.

| Metric | Meaning |
|---|---|
| `crewkube_evaluation_passed`, `crewkube_evaluation_pass_rate` | The last finished run of each [AgentEvaluation](#agentevaluation), by `namespace`, `evaluation`, and the evaluated `agent`: `1` if it met its thresholds, and the share of cases that passed. Only the leader replica reports them. |
| `crewkube_agent_policy_compliant` | Each Agent covered by an [AgentPolicy](#agentpolicy), by `namespace` and `agent`: `1` if it complies, `0` if it violates a rule. Agents without a policy have no series. |

The dashboard shows calls, latency, concurrency, queued runs, models, cost, decisions, guardrails, sessions, tool approvals, memory calls, egress gateway requests, MCP and A2A adapter calls, policies, and evaluations, filtered by namespace and agent. For the agent graph and single run timelines, use the plugin's read-only [`kubectl crewkube dashboard`](#kubectl-crewkube).

### Traces

With OpenTelemetry (GenAI semantic conventions) when the chart value `agents.otlpEndpoint` names an OTLP/HTTP collector. Model calls record the requested and the served model.

### Audit log

One line per call from the gate (`"msg":"audit"`): agent, revision, interface, version, caller, run ID, status, error code, duration, model calls, tool calls, skills loaded, the digest of the tool definitions per ToolProvider (`toolDefinitions`), requested and served model, guardrail decisions, and the cost of the agent's own model answers with the chart's currency (`cost`, `currency`). Never the input, output, or user context; never sampled.

## kubectl crewkube

```text
kubectl crewkube call <agent> <interface>/<version> --caller <serviceaccount> [-f <file>|-] [-n <namespace>]
kubectl crewkube runs <agent> --caller <serviceaccount> [-n <namespace>]
kubectl crewkube catalog [--application <name>] [-n <namespace>]
kubectl crewkube eval run <evaluation> [--wait] [--timeout <duration>] [-n <namespace>]
kubectl crewkube flow run <flow> [--input <json>] [--wait] [--timeout <duration>] [-n <namespace>]
kubectl crewkube flow approve <run> <step> [--reject] [--reason <text>] [-n <namespace>]
kubectl crewkube user erase|export --username <name> [--issuer <issuer>] [--image <gate image>] [-n <namespace>]
kubectl crewkube knowledge import <agent> <knowledge> --caller <serviceaccount> [-f <file>|-] [-n <namespace>]
kubectl crewkube dashboard [--port <port>] [--caller <serviceaccount>] [-n <namespace>]
```

`call` creates a 10-minute token for the caller ServiceAccount, port-forwards to a ready Pod of the agent, sends the input from the file or standard input, and prints the output. An error status is printed with its problem details. You need permission to create tokens for the ServiceAccount and to port-forward to Pods.

`runs` lists the caller's newest asynchronous runs of the agent the same way, through the gate's `GET /v1/runs`: run ID, status, interface, creation time, and duration, never input or output. It works whether the namespace keeps runs as AgentRun objects or in a PostgreSQL [StateStore](#statestore).

`catalog` prints one OpenAPI 3.1 document with the interfaces of every Agent in the namespace, or of one [Application](#application)'s Agents. Paths, operation IDs, and schemas are prefixed with the agent's name. It reads the catalog ConfigMaps the operator keeps current, one per Agent (`crewkube-catalog-<agent>`, labeled `app.kubernetes.io/component=catalog`); you need permission to list ConfigMaps.

`eval run` starts a new run of an [AgentEvaluation](#agentevaluation) by setting its annotation `crewkube.com/run-requested`; you need permission to patch it. With `--wait` it waits for the run's result (default timeout 35 minutes), prints the phase and the failed cases, and exits `0` when it passed, `1` when it failed, and `2` when it could not run.

`flow run` creates a [FlowRun](#flow) of the Flow with the input (default `{}`) and your Kubernetes user as its user context, and prints its name. With `--wait` it waits until the run ends (default timeout 2 minutes; a run waiting for approval needs a longer one), prints each step's phase, and exits `0` when it succeeded, `1` when it failed, and `2` when it could not run. `flow approve` approves a waiting approval step, or rejects it with `--reject`; you must be one of the step's approvers. Both need the role `crewkube-flowrun` in the namespace.

`user erase` deletes one user's data in the namespace and prints the counts: the sessions they own or spoke in (a group session goes as a whole), their finished asynchronous runs, and the records of their partition in every [AgentMemory](#agentmemory). Runs still in progress are kept and counted; erase again once they ended. `user export` prints the same data as one JSON document (`user`, `issuer`, `sessions`, `runs`, `memoryRecords`) and changes nothing. `--issuer` is the user context's issuer, empty for an unverified user; alice of one issuer is not alice of another. [Knowledge](#agentknowledge) is shared, not personal, and is never touched. One namespace per command: loop over namespaces for a whole cluster.

`knowledge import` sends a JSON Lines file of records to an [AgentKnowledge](#writing-records) through a ready Pod of an agent that uses it, with a token of the caller, who must be one of the knowledge's editors, and prints how many records were created and updated. A malformed line writes nothing.

`dashboard` serves a read-only dashboard of the namespace on `127.0.0.1` until you stop it with Ctrl+C, and prints its address (`--port` picks the port, default a free one). It reads with your kubeconfig, so it shows exactly what you may read, and a list you may not read is a note on the page; there is no login and nothing runs in the cluster. Its pages:

| Page | Shows |
|---|---|
| Overview | The Agents with their status, revision, model, and interfaces; the agent graph: who calls which interface, and each agent's tools, memories, and knowledge; the Skills and who uses them; the Flows with their steps and newest FlowRuns. |
| Agent | Its conditions, revision, runner, interfaces, skills, policies, callers and tools, and its newest asynchronous runs. |
| Run | An [AgentRun](#agentrun): status and error code, revision and served model, times, the timeline (tool calls with answer status and duration, approvals, peer runs), and its tool approvals with their decisions. |
| Flow run | A [FlowRun](#flow): each step's status, times, route case, attempts, and approver. |

It never shows a payload: no input, output, tool arguments, error details, or flow outputs. Approvals are shown, not answered: use the [run API](#http-api) or `flow approve`. Runs kept in a PostgreSQL [StateStore](#statestore) are not AgentRun objects: with `--caller`, an agent's page lists them through its gate as that caller, like `runs`, so you need permission to create its tokens and to port-forward, and you see only that caller's runs.

A [StateStore](#statestore) is reached only from the cluster, so for each one serving the namespace the command runs a Job with the gate image (by default the one the namespace's agents run; `--image` sets it) and the stores' credentials. The Job writes only counts to its termination message. An export is served on the Pod's loopback address and fetched through a port-forward, so the data never reaches a log. The Job and its Pod are deleted when the command ends, since their arguments name the user. Without a store serving runs, the command reads and deletes the AgentRun objects itself. A StateStore that is not ready stops the command: it may hold the user's data. You need permission to create and delete Jobs, list Deployments, Pods, and StateStores, port-forward to Pods (export), and list and delete AgentRuns when the namespace keeps runs as objects. The default timeout is 11 minutes.

## API versioning

- **v1alpha1**: no compatibility guarantee; fields may change between releases.
- **v1beta1**: replaces `v1alpha1` without conversion: reapply your resources with `apiVersion: crewkube.com/v1beta1`. From then on, CrewKube follows the [Kubernetes API deprecation policy](https://kubernetes.io/docs/reference/using-api/deprecation-policy/), with conversion to later versions.

### Upgrading from v0.5 to v0.6

v0.6 serves the API as `crewkube.com/v1beta1` only. Releases up to v0.5 served `crewkube.com/v1alpha1`, and there is no conversion between the two: you remove v0.5 with its CRDs, install v0.6, and apply your resources again with the new `apiVersion`. Kubernetes does not let a CRD update drop a version it has stored objects in (`status.storedVersions`), so an in-place `helm upgrade` cannot do it. [Upgrade](../getting-started/upgrade.md#from-v05-to-v06) walks through every step.

1. **Agents stop serving during the upgrade.** Removing the CRDs deletes every CrewKube resource and everything the operator generated for it: Deployments, Services, NetworkPolicies, generated Secrets and ConfigMaps. Your own Secrets, ServiceAccounts, and Services stay. Plan a maintenance window.

2. **What survives.** Data in a PostgreSQL or Redis [StateStore](#statestore) (sessions, durable runs, memory, knowledge) and artifacts in S3 stay where they are, and v0.6 reads them again. Runs kept as `AgentRun` objects (the default run store) and `FlowRun` objects are deleted with their CRDs: export them first if you need them.

3. **Field changes.** `spec.runner.harness` is gone: nano is the runner without `spec.runner`, and a custom runner is `runner: {image}`. An Agent's name is at most 58 characters and starts with a letter (it names a Service). Skill instructions are at most 128 KiB. A Service tool's `serviceRef.port` also takes a port name. Everything else is unchanged.

4. **Runtime contract `1.0`.** The gate runs runners of contract `1.x` only; a custom runner of contract `0.5` does not become ready. Nano and the example runners speak `1.0`.

5. **High availability.** The operator and the flow engine run two replicas with leader election and PodDisruptionBudgets: their requested CPU and memory double. Set `operator.replicas` and `flowEngine.replicas` to `1` on a small test cluster. The operator's memory limit is now 512 MiB.

6. **New chart value.** `modelGateway.replicas` and `modelGateway.resources` size every generated model gateway.

7. **Interface catalog.** The operator keeps one catalog ConfigMap per Agent, `crewkube-catalog-<agent>`, instead of one per namespace. A developer portal that read `crewkube-catalog` lists the ConfigMaps labeled `app.kubernetes.io/component=catalog` instead; `kubectl crewkube catalog` does that already.

8. **Plugin.** Use the v0.6 plugin. It refuses a cluster that serves another API version, and names both.

### Upgrading from v0.4 to v0.5

v0.5 adds no kinds, only fields (`model.serverTools`, `allowedCallers[].issuer`, `limits.maxArtifactBytes`, the AgentPolicy `egress` rule, StateStore `type: s3`, ToolProvider `protocol: a2a` and URLs outside the cluster, memory and knowledge `minScore` and `maxRecords`); every v0.4 resource stays valid.

1. **CRDs first, then the chart**, as from v0.1 to v0.2 below, with version `0.5.0`. [Upgrade](https://crewkube.com/getting-started/upgrade/) walks through every step.

2. **Every agent rolls out once.** The runtime contract moved to `0.5`. The gate also runs `0.4` runners, so a custom `spec.runner.image` keeps working; storing artifacts needs a `0.5` runner.

3. **Provider-run tools are refused.** The gate now reads every model request and refuses tools the provider runs itself, such as `web_search` or `code_execution`, with `ServerToolNotAllowed` (`502` to the caller) unless the Agent lists them in [`model.serverTools`](#agent). Nano never sends them; a custom runner that does needs the field.

4. **Every agent speaks MCP and A2A.** `/mcp` and `/a2a` serve the same interfaces to the same callers, with the same checks, as the HTTP routes. No caller gains access; a caller the interfaces admit can now also use an MCP or A2A client.

5. **New chart values.** `clusterDomain` (default `cluster.local`) decides which URLs are in the cluster; set it if your cluster uses another domain. `egressGateway.privateNetworks` and `egressGateway.caBundle` let the [egress gateway](#servers-outside-the-cluster) reach servers in a private network outside the cluster. `userIssuers[]` gain `name` and `groupsClaim` for callers outside the cluster.

6. **Memory.** The operator counts each AgentMemory's and AgentKnowledge's records (`status.records`); once it is above zero, `embedding` can no longer change: create a new memory for another embedding model.

7. **RBAC.** The operator's rights are unchanged; `crewkube-author` covers the new fields.

### Upgrading from v0.3 to v0.4

v0.4 only adds fields and kinds (`AgentProfile`, `AgentMemory`, `AgentKnowledge`); every v0.3 resource stays valid.

1. **CRDs first, then the chart**, as from v0.1 to v0.2 below, with version `0.4.0`. [Upgrade](https://crewkube.com/getting-started/upgrade/) walks through every step.

2. **Every agent rolls out once.** The runtime contract moved to `0.4`. The gate also runs `0.3` runners, so a custom `spec.runner.image` keeps working; resuming interrupted runs needs its `checkpoints` capability, which is new in `0.4`.

3. **Evaluations run once more.** A run is now keyed by the Agent's configuration digest instead of its revision number: every `AgentEvaluation` with `rerun: OnRevision` runs once after the upgrade, on the configuration the agent already serves.

4. **New chart value.** `cost.currency` (default `USD`) names the currency of model prices and `maxCost` budgets.

5. **RBAC.** `crewkube-author` covers the new kinds. The operator gains rights for `PodTemplates` (Job mode) and reading `RuntimeClasses` (sandboxes); the chart grants them. `kubectl crewkube user erase|export` runs a Job in the namespace: see the [plugin](#kubectl-crewkube) for the rights it needs.

### Upgrading from v0.2 to v0.3

v0.3 only adds fields and kinds (`StateStore`, `InterfaceContract`, `AgentTrigger`, `AgentPolicy`, `AgentEvaluation`, `Flow`, `FlowRun`); every v0.2 resource stays valid.

1. **CRDs first, then the chart**, as from v0.1 to v0.2 below, with version `0.3.0`. [Upgrade](https://crewkube.com/getting-started/upgrade/) walks through every step.

2. **Every agent rolls out once.** The runtime contract moved to `0.3`. The gate also runs `0.2` runners, so a custom `spec.runner.image` keeps working; sessions need its `history` capability, which is new in `0.3`.

3. **Egress is narrower.** An agent's NetworkPolicy admits only DNS, the API server, and the Pods behind its declared destinations (model or model gateway, tools, OCI skill registries, OTLP collector). Declare anything else it calls as a tool.

4. **Flow engine.** The chart installs the Deployment `crewkube-flow-engine`; `flowEngine.enabled=false` leaves it out.

5. **RBAC.** `crewkube-author` covers the new kinds; the new ClusterRole `crewkube-flowrun` starts and approves Flow runs.

### Upgrading from v0.1 to v0.2

v0.2 only adds fields and kinds; every v0.1 resource stays valid.

1. **CRDs first.** Helm installs CRDs only on install, never on upgrade. Apply them from the chart before upgrading; `--force-conflicts` takes over the fields Helm set at install, which Helm itself never updates:

    ```sh
    helm pull oci://ghcr.io/crewkube/charts/crewkube --version 0.2.0 --untar
    kubectl apply --server-side --force-conflicts -f crewkube/crds/
    ```

2. **Then the chart**: `helm upgrade crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.2.0 --namespace crewkube-system --reset-then-reuse-values --wait`. Plain `--reuse-values` fails on the new chart. [Upgrade](https://crewkube.com/getting-started/upgrade/) walks through every step.

3. **Every agent rolls out once.** The runtime contract moved to `0.2`; gate and runner must share it, so the operator replaces each agent's Pods with the v0.2 gate and runner images. A custom `spec.runner.image` must implement contract `0.2`. Synchronous calls in flight finish during the drain; Pods restart one at a time per the Deployment's rolling update.

4. **Replicas.** An Agent without `workload.replicas` now leaves the replica count to a HorizontalPodAutoscaler or `kubectl scale`. Set `workload.replicas` if you relied on the operator resetting it.

5. **RBAC.** The chart adds the ClusterRole `crewkube-author` for the new kinds; bind it to the people and pipelines that write CrewKube resources.
