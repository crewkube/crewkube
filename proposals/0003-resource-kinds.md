# 0003: Resource kinds for tools, state, triggers, contracts, and profiles

| | |
|---|---|
| **Status** | Accepted: all five kinds implemented (ToolProvider in v0.2; StateStore, AgentTrigger, InterfaceContract in v0.3; AgentProfile in v0.4) |
| **API version** | v1beta1 (`crewkube.com/v1beta1`) |
| **Created** | 2026-12-22 |
| **Depends on** | [0001 Architecture](0001-architecture.md), [0002 Runtime contract](0002-runtime-contract.md) |
| **Changes** | 0001 §1, §2, §3, §5, §6.2–§6.4, §6.8–§6.10, §7.2–§7.4, §8, §10, §12–§14 (applied together with this proposal) |

## 1. Summary

v0.1 has three kinds: `Agent`, `Skill`, `ModelProvider`. 0001 plans more (`Flow`, `FlowRun`, `AgentRun`, `AgentPolicy`, `AgentMemory`, `AgentKnowledge`, `Application`, `AgentEvaluation`). This proposal adds five kinds where the Agent today repeats something that has its own owner, its own lifecycle, or its own permission boundary (0001 §10), and removes three extension candidates they replace.

| Kind | What it is | Replaces | From |
|---|---|---|---|
| `ToolProvider` | One connection to an MCP server (later an A2A agent): address, transport, credential, which Agents may use it | The inline `mcp` tool target and the `a2a` target's URL and credential | v0.2 |
| `StateStore` | One connection to Redis or PostgreSQL for a namespace's sessions, memory, knowledge, and runs | "The store is chosen at installation" (0001 §6.2, §6.8, §6.9) | v0.3 |
| `AgentTrigger` | Calls an agent interface on a schedule | Hand-written CronJobs with a token and `curl`; the `Trigger` candidate | v0.3 |
| `InterfaceContract` | A named, versioned interface schema that several Agents and Services implement | Schemas copied between agents, Flow routes, and service tools | v0.3 |
| `AgentProfile` | Shared defaults for an Agent's model, runner, limits, and workload | The "profiles" of 0001 §10; the `ModelProfile` and `RunnerProfile` candidates | v0.4 |

Each kind is optional. The smallest Agent (0001 §2, Defaults) does not change, and capability level 1 (0001 §1) needs none of them.

## 2. Rules for every new kind

These rules are the ones `ModelProvider` and `Skill` already follow; every kind below follows them unless its section says otherwise.

- **Namespaced, same-namespace references.** No cluster-scoped variant and no references across namespaces (0001 §2). An address in another namespace is a `url`, as for a `ModelProvider`.
- **References are checked in reconciliation, not admission,** so GitOps can apply files in any order. A missing or invalid reference sets the referencing Agent's `ResolvedRefs=False` with a reason; a running Agent keeps its last applied configuration (0001 §8, step 5).
- **Status.** Conditions `ResolvedRefs` and `Ready` with `observedGeneration`, the number and names of the Agents using it, printer columns for `kubectl get`. No credentials, payloads, or records in status.
- **Credentials.** A `credentialRef` names a Secret of the same namespace whose annotation `crewkube.com/usable-by` names the referencing object (`toolprovider/<name>`, `statestore/<name>`), otherwise `Ready=False` (`SecretNotUsable`). The admission webhook checks direct applies with a SubjectAccessReview, as for ModelProviders (0001 §7.2). Credentials are mounted into the gate container only (0001 §7.1).
- **`access`.** Where a kind admits Agents, `access` is a list of `agentSelector`s; omitted, every Agent of the namespace. `access` restricts which Agents may use a connection; it never grants access at the destination.
- **Revisions.** The digest of every referenced object's spec is part of the Agent revision (0001 §8), so changing it rolls out exactly the Agents that use it, as a Skill change does. A rotated credential reaches the gate without a rollout (0001 §8, step 3).

## 3. ToolProvider (v0.2)

**Problem.** In 0001 an `mcp` target repeats the server's Service, port, and path in every tool of every Agent, and the `a2a` target (v0.5) repeats a URL and a credential per tool. Nobody owns the server's connection, and a moved server means editing every Agent.

**Design.** A `ToolProvider` is one connection to a server that offers tools. Agents name it and pick one tool from it, so least privilege stays: one agent tool per server tool (0001 §3).

```yaml
apiVersion: crewkube.com/v1beta1
kind: ToolProvider
metadata:
  name: incident-tools
  namespace: support
spec:
  protocol: mcp                 # mcp (v0.2) or a2a (v0.5)
  serviceRef:                   # a Service of this namespace; or url
    name: incident-tools
    port: http
  path: /mcp
  access:                       # optional; default: every Agent of the namespace
    - agentSelector:
        matchLabels:
          app: incidents
---
# in the Agent
tools:
  - name: normalizeSeverity
    description: Map a severity label to the application's severity scale.
    target:
      toolProvider:
        name: incident-tools
        tool: normalize-severity
```

| Field | Meaning |
|---|---|
| `protocol` | `mcp` (v0.2): MCP over Streamable HTTP, version 2026-07-28 with a fallback to 2025-11-25 for older servers. `a2a` (v0.5): an A2A agent that CrewKube does not run; a tool picks one of its skills. |
| `serviceRef` | `name`, `port` of a Service in the namespace. Exactly one of `serviceRef` and `url`. |
| `url` | An address in another namespace (`http://x.tools.svc/mcp`, v0.2) or outside the cluster (v0.5, only through the egress gateway, 0001 §7.1). |
| `path` | The MCP endpoint's path with `serviceRef`; default `/mcp`. |
| `credentialRef` | Optional `{name, key, header}`: a credential the gate sends instead of the agent's ServiceAccount token, in `header` (default `Authorization: Bearer`). For servers that cannot verify Kubernetes tokens, mostly outside the cluster. |
| `access` | The Agents that may use this server (§2). |

The tool side, `target.toolProvider`:

| Field | Meaning |
|---|---|
| `name` | The ToolProvider. |
| `tool` | The MCP tool name, or the A2A skill ID. |
| `inputSchema` | Optional for `mcp`: pins the schema; the gate refuses calls while the server's differs (0001 §3). Required for `a2a`, whose skills have no schema. |
| `outputSchema` | Optional; the gate validates results against it. |

**Behavior.**

- **Authentication at the server.** Without `credentialRef`, the gate sends a projected token of the calling Agent with the audience `crewkube.com/<namespace>/<toolprovider>` (one per ToolProvider an Agent uses, mounted into the gate), plus the user context headers (0001 §7.3). The server verifies the token and decides whether it trusts that Agent to assert users. With `credentialRef`, the server receives the credential and the user context headers, never a cluster token.
- **Discovery stays in the gate.** The operator never connects to a tool server, as in 0001 §3. Each gate discovers the input schemas of its granted tools, records their digest with every run, and reports a missing tool or unreachable server in the Agent's `Degraded` condition. The ToolProvider aggregates those reports: `Degraded=True` while any Agent using it reports it, with the count.
- **Network.** The agent's egress policy admits every Pod of the cluster in v0.2, as for peer and service targets. v0.3 narrows it to each Agent's declared targets (peer agents, Services, ToolProvider servers, the model gateway, DNS, and the API server; 0001 §7.1) before custom runners are supported, because a NetworkPolicy cannot tell the runner's traffic from the gate's. Outside URLs need the egress gateway (v0.4); before that, a ToolProvider with an outside `url` is not ready (`EgressGatewayRequired`).
- **Readiness.** The operator checks the ToolProvider without connecting to it: its Service and port exist (`ServiceNotFound`), the `url` is in the cluster (`InvalidURL`, `EgressGatewayRequired`), its credential's Secret allows it (`SecretNotFound`, `SecretNotUsable`, `SecretKeyMissing`), and its `protocol` is supported (`UnsupportedProtocol`, for `a2a` before v0.4). The resolved address is in its status, and the gates call that address. Like a ModelProvider, the webhook refuses a `credentialRef` to a Secret the requesting user cannot read.
- **Checks on the Agent.** A tool naming a missing ToolProvider, one whose `access` excludes the Agent, one that is not ready, or a `protocol` the tool fields do not fit is not rolled out (`ToolProviderNotFound`, `ToolProviderAccessDenied`, `ToolProviderNotReady`, `InvalidToolTarget`).
- **Status.** `kubectl get toolproviders` shows protocol, address, users, `Ready`, and `Degraded`.

**What stays.** `agent` targets (peer agents), `service` targets (one HTTP operation of a Service), and `local` targets keep their 0001 form: a peer Agent and a Service are already Kubernetes objects with an owner, so a ToolProvider would add nothing. CrewKube Agents are always called with `agent`, never through a ToolProvider.

**Name.** `ToolProvider`, parallel to `ModelProvider`: one connection to something agents use, with its own credential and `access`.

**Why its own kind.** Own owner (the team running the server), own lifecycle (moving or re-keying a server touches no Agent), own permission boundary (`access`, and the Secret annotation names the ToolProvider, not every Agent).

## 4. StateStore (v0.3)

**Problem.** Sessions (v0.3), long-term memory and knowledge (v0.4), and the PostgreSQL run store (v0.4) each need Redis or PostgreSQL. 0001 configures "the store" at installation and asks for per-namespace credentials without saying where they are declared, who checks them, or how a namespace without a store is told apart from a broken one.

**Design.** A `StateStore` declares one database connection for its namespace and the state it holds.

```yaml
apiVersion: crewkube.com/v1beta1
kind: StateStore
metadata:
  name: redis
  namespace: support
spec:
  type: redis                   # redis (v0.3) or postgresql (v0.4)
  url: rediss://redis.data.svc:6379
  username: crewkube-support    # the namespace's own Redis ACL user
  credentialRef:                # Secret annotated crewkube.com/usable-by: statestore/redis
    name: support-redis
    key: password
  serves: [sessions, memory]    # sessions, memory, runs
```

| Field | Meaning |
|---|---|
| `type` | `redis` (Redis, or a server with the same commands; v0.3) or `postgresql` (v0.4). |
| `url` | The server. TLS through the scheme (`rediss://`) or `sslmode`; an optional `caRef` (ConfigMap key) for a private CA. In the cluster, or outside it with `egressCIDRs` (the database's address ranges), because NetworkPolicy cannot name hosts (0001 §7.1). |
| `username` | The Redis ACL user, limited to the namespace's key prefix. |
| `credentialRef` | The namespace's own credential (§2). |
| `serves` | `sessions` (v0.3); `memory` (v0.4: `AgentMemory` and `AgentKnowledge`); `runs` (v0.4, `postgresql` only: async runs, timelines, and checkpoints). |

**Behavior.**

- **One store per purpose.** In a namespace, each purpose is served by at most one StateStore. If two claim the same purpose, the older one keeps it and the newer one is `Ready=False` (`StoreConflict`) for that purpose; nothing switches silently.
- **The operator checks the store before any data lands.** The StateStore reconciler connects with the credential (it reads only Secrets whose annotation names the StateStore) and checks: the server is reachable; the credential can write under its namespace's prefix (Redis key prefix `crewkube:<namespace>:`) or schema (PostgreSQL `crewkube_<namespace>`) and is refused outside it, otherwise `StoreNotIsolated`; for `memory`, Redis 8 or later with the Query Engine, persistence, and `noeviction`, or PostgreSQL with full-text search, and pgvector where a memory uses vector search (`StoreUnsuitable`). It repeats the check on every change of the StateStore or its Secret and every 10 minutes, and reports `Ready` (0001 §14.2 D9). There is no in-memory store for development. A store is infrastructure the platform owns, unlike a tool server, which is why the operator connects here and not in §3.
- **Agents need no field.** An Agent with a session-enabled interface uses the store serving `sessions`; one that names an `AgentMemory` or `AgentKnowledge` uses the store serving `memory`. Without a ready store for the purpose, it is not rolled out (`SessionStoreUnavailable`, `MemoryStoreUnavailable`, unchanged from 0001).
- **Runs.** Without a StateStore serving `runs`, async runs use the Kubernetes run store (`AgentRun`, 0001 §6.2). Adding one moves new runs of the namespace to PostgreSQL; runs already stored as `AgentRun` objects are served from there until their retention ends.
- **Switching stores.** Sessions, records, and runs are not migrated between stores. Changing `url` or `serves` ends the namespace's sessions (`SessionNotFound`) and leaves memory records behind; the StateStore's status says so, and migration is a platform task (0001 §14).
- **Status.** `kubectl get statestores` shows type, purposes, users, and readiness, never keys or contents.

**Permission.** Whoever can point a namespace's sessions or memory at another database can read every user's conversations there. Grant changing StateStores like access to Secrets; a cluster that needs that split leaves `StateStore` out of its authors' RBAC (§8).

**Why its own kind.** Own owner (the platform or namespace admin), own lifecycle (rotation, moves, and upgrades of the database touch no Agent), own permission boundary (above). It also gives the per-namespace credential rule of 0001 §6.8 a place to live.

## 5. AgentTrigger (v0.3)

**Problem.** Scheduled agents are common (daily reports, periodic checks), and 0001 leaves them to CronJobs that every team writes again: a ServiceAccount, a projected token, `curl` with `Prefer: respond-async`, an idempotency key, waiting for the result.

**Design.** An `AgentTrigger` calls one interface of one Agent on a schedule, with its own identity.

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentTrigger
metadata:
  name: nightly-report
  namespace: support
spec:
  schedule: "0 6 * * *"
  timeZone: Europe/Berlin       # optional; default UTC
  target:
    agent: report-writer
    interface: daily-report
    version: v1
  input:
    day: "${trigger.scheduledTime}"
  overlap: Skip                 # Skip (default) or Allow
  suspend: false
---
# in the target Agent's interface
allowedCallers:
  - trigger: nightly-report
```

**Behavior.**

- **Generated objects.** The operator creates a ServiceAccount for the trigger and a CronJob, both owned by it. Each Job runs the gate image in call mode with a projected token for the namespace audience `crewkube.com/<namespace>` (0001 §7.2). No component of its own, no token-creation permission.
- **One call per scheduled time.** The Job calls the interface asynchronously with the idempotency key `<trigger uid>/<scheduled time>`, so a retried Job returns the same run instead of starting another (0001 §6.2). It then follows the run until it ends (re-reading its projected token, which the kubelet refreshes) and exits with its outcome. `overlap: Skip` maps to the CronJob's `concurrencyPolicy: Forbid`: while a run is still going, the next time is skipped.
- **Input.** Literal JSON, or values written exactly `"${expr}"` in CEL, as in Flows (0001 §3, Expressions), over `trigger.name` and `trigger.scheduledTime`. The reconciler checks the literal parts against the interface's input schema (`InputSchemaMismatch`); the evaluated input is checked by the gate as for any call.
- **Authorization.** The destination authorizes the trigger like any caller: an `allowedCallers` entry `trigger: <name>`. The trigger's status says when the target does not admit it (`CallerNotAllowed`). A trigger sends no user context.
- **Status.** Last scheduled time, last run ID and status (from the Job's termination message), next time, and `Ready`. `kubectl get agenttriggers` shows schedule, target, last status, and next time.
- **Name.** `AgentTrigger`, not `Trigger`, because Knative Eventing's `Trigger` kind would collide when both are installed, the same reason `Flow` is not `Workflow` (0001 §3).

**Not in v0.3.** Event sources stay with the event systems and the recipes of 0001 §6.3; an `event` source on `AgentTrigger` waits for the decision on how event systems authenticate (0001 §14 #16). A Flow as target waits for the decision on where Flows are called over HTTP (0001 §14 #6).

**Why its own kind.** Own lifecycle (a schedule is created, suspended, and removed independently of the agent) and own identity (the trigger is a caller with its own ServiceAccount).

## 6. InterfaceContract (v0.3)

**Problem.** An interface's schemas are inline in its Agent (0001 §3). When several agents implement the same operation (the cases of a Flow `route`, a new agent replacing an old one) or a Service implements the operation an agent calls, the schema is copied and drifts. 0001 §14 #6 asks whether routes feeding one step must share an output schema; there is no way to say that they do.

**Design.** An `InterfaceContract` holds an operation's description and its schemas per version. An Agent interface or a `service` tool can implement it instead of declaring schemas inline.

```yaml
apiVersion: crewkube.com/v1beta1
kind: InterfaceContract
metadata:
  name: answer-ticket
spec:
  description: Answer a support ticket.
  versions:
    - version: v1
      inputSchema:
        type: object
        required: [ticket]
        properties:
          ticket:
            type: string
      outputSchema:
        type: object
        required: [answer]
        properties:
          answer:
            type: string
---
# in an Agent
interfaces:
  - name: answer
    version: v1
    contract: answer-ticket     # description and schemas of the contract's v1
    allowedCallers:
      - flow: support-router
```

| Belongs to the contract | Stays in the Agent's interface |
|---|---|
| `description`; `inputSchema`; `outputSchema`, or `decision.options` and `decision.reason` | `name`, `version`, `instructions`, `allowedCallers`, `requireUserContext`, `session`, `guardrails`; for decisions `examples`, `minConfidence`, `whenUnsure` (they depend on the agent's model) |

**Behavior.**

- **Exactly one source.** An interface has `contract` or inline schemas, never both (a CEL rule on the Agent). The interface's `version` selects the contract version; a missing one is `ContractVersionMissing`.
- **Compatibility is unchanged.** Every Agent compares the contract's schemas with its own last applied ones, as for inline schemas (0001 §3). An incompatible edit of an existing contract version is therefore applied by no Agent: each keeps serving and reports `IncompatibleInterfaceChange`, and the contract's status lists them. A new version is the way to change a contract.
- **Service tools.** A `service` tool target may set `contract: {name, version}` instead of `inputSchema` and `outputSchema`, so a service and the agents calling it share one definition.
- **Flows.** A `route` whose cases implement the same contract has one output schema for later steps. A route whose cases implement different contracts, or none, is reported in the Flow's status (`RouteSchemasDiffer`); later steps then see the union of the schemas. This answers that part of 0001 §14 #6.
- **Catalog.** The interface catalog (0001 §3, v0.2) lists each contract once, with the Agents and Services implementing it.
- **Status.** Versions, the Agents and Services implementing each, and readiness; `kubectl get interfacecontracts` shows them.

**Why its own kind.** Demonstrated reuse (several implementations of one operation) and an own lifecycle (a contract version is published before its implementations).

## 7. AgentProfile (v0.4)

**Problem.** Agents of one team repeat the same model, runner image, limits, and resources. 0001 §10 plans `ModelProfile` and `RunnerProfile` and a precedence "platform defaults < profile < Agent", but not where a profile lives or what it may contain.

**Design.** An `AgentProfile` holds defaults for four Agent sections; an Agent names at most one profile.

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentProfile
metadata:
  name: small-local
  namespace: support
spec:
  model:
    provider: local
    name: qwen3:4b
  limits:
    concurrency: 8
    budget:
      maxDuration: 30s
  workload:
    resources:
      runner:
        requests:
          memory: 96Mi
---
# in the Agent
spec:
  profile: small-local
  instructions: Route support tickets.
  callers:
    - serviceAccount: support-api
```

**Behavior.**

- **Only defaults, only four sections.** A profile may set `model`, `runner`, `limits`, and `workload`. It never sets instructions, interfaces, callers, tools, skills, memory, or knowledge: what an agent does and who may reach it stay in the Agent's own file.
- **Precedence, field by field.** Platform defaults < profile < Agent, merged per field; an Agent value always wins. Lists and schemas are never merged. A matching `AgentPolicy` stays the ceiling over the result (0001 §7.4).
- **`model` becomes optional** in an Agent that names a profile with a model; the Agent CRD requires one of the two (a CEL rule).
- **Rollout.** The profile's digest is part of the revision (§2); changing a profile rolls out the Agents using it. A missing profile is `ProfileNotFound`; running Agents keep their configuration.
- **Status.** The Agents using it; `kubectl get agentprofiles`.

**What this retires.** `RunnerProfile`: runner defaults live in `AgentProfile.runner`; approved runner images and signatures stay with admission policy tools (0001 §7.2, Images). `ModelProfile`: model defaults live in `AgentProfile.model`; model prices for cost budgets (v0.4) are facts of the provider and go on the `ModelProvider` (`spec.models[].pricing`).

**Why its own kind.** Demonstrated reuse and an own owner (the team that sets its agents' defaults), without inheritance: one profile per Agent, no profile of profiles.

## 8. Permissions

The Helm chart ships one role for now, `crewkube-author`: it may change every CrewKube kind, the five new ones included, but not read `AgentRun` objects, which is granted like reading Secrets (0001 §6.2). Two kinds decide more than an application does: `AgentPolicy` (rules every agent must follow) and `StateStore` (where users' data is stored). A cluster that must keep agent authors away from them leaves those kinds out of its authors' RBAC. A separate policy admin role in the chart follows once that need shows (0001 §10).

## 9. Kinds not added

| Candidate | Decision |
|---|---|
| `Guardrail` | A type, not a kind (0001 §7.4, unchanged). |
| `Interface`, `Caller`, `Session` | Their lifecycle is the Agent's; splitting them out would scatter one agent over several files without a new owner or boundary. Shared schemas are an `InterfaceContract`. |
| `Approval` | State of a run (`AwaitingApproval`) or a `FlowRun`, not something an author writes. |
| `Tool`, `CapabilityBinding` (0001 §10) | Covered: shared endpoints by `ToolProvider`, shared operation contracts by `InterfaceContract`. Removed from the candidates. |
| `ModelProfile`, `RunnerProfile` (0001 §10) | Covered by `AgentProfile` and `ModelProvider` pricing (§7). Removed. |
| `Trigger` (0001 §10) | Becomes `AgentTrigger` for schedules; event sources stay a later candidate. |
| Cluster-scoped variants | Still later and only on demand (0001 §10). |

## 10. Dependencies and order

| Kind | From | Needs | Enables |
|---|---|---|---|
| `ToolProvider` (`mcp`) | v0.2 | The gate's tool route and MCP client (v0.2) | MCP tools, the "Mixed application" and "Tool descriptions" acceptance rows |
| `ToolProvider` (`a2a`, outside URLs) | v0.5 | Egress gateway (v0.5) | `a2a` tools |
| `StateStore` (`sessions`) | v0.3 | — | Sessions and streaming (v0.3) |
| `StateStore` (`memory`, `runs`) | v0.4 | — | `AgentMemory`, `AgentKnowledge`, PostgreSQL run store, checkpoints (v0.4) |
| `AgentTrigger` | v0.3 | Async runs and idempotency keys (v0.2) | Scheduled agents |
| `InterfaceContract` | v0.3 | Interface compatibility check (v0.1), interface catalog (v0.2) | Shared route schemas in `Flow` (v0.3) |
| `AgentProfile` | v0.4 | `AgentPolicy` precedence (v0.3) | Profiles, cost budgets with `ModelProvider` pricing (v0.4) |

No kind needs a later one, and none moves an existing roadmap item: each lands with the feature that first needs it.

## 11. Acceptance criteria

Added to 0001 §13:

| Scenario | From | Observable result |
|---|---|---|
| ToolProvider | v0.2 | Two Agents use tools of one ToolProvider; changing its `path` rolls out both and nothing else. An Agent outside its `access` is not rolled out (`ToolProviderAccessDenied`). The MCP server receives a token with the audience `crewkube.com/<namespace>/<toolprovider>`. |
| State store | v0.3 | A StateStore whose credential can read outside its namespace's prefix is not ready (`StoreNotIsolated`). A second StateStore serving `sessions` reports `StoreConflict` and the first keeps serving. Without a ready store, a session-enabled Agent is not rolled out (`SessionStoreUnavailable`). |
| Trigger | v0.3 | An AgentTrigger calls its interface at the scheduled time; a retried Job returns the same run; with `overlap: Skip`, a time is skipped while the previous run is going; a target that does not admit the trigger is reported (`CallerNotAllowed`). |
| Contract | v0.3 | Two Agents implement one InterfaceContract version; an incompatible edit of that version is applied by neither and both report `IncompatibleInterfaceChange`; a new version works. |
| Profile | v0.4 | An Agent naming a profile gets its model and limits; an Agent value overrides the profile; an `AgentPolicy` ceiling still caps both; changing the profile rolls out only its Agents. |

## 12. Open decisions

Recorded in the one numbered list, 0001 §14: #24 (`AgentTrigger` event sources) and #25 (a `default` AgentProfile applied to Agents that name none). #23, the StateStore check, was decided on 2026-12-23 (0001 §14.2 D9).
