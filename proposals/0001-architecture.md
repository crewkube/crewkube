# 0001: CrewKube Architecture

| | |
|---|---|
| **Status** | Accepted and living: implemented through v0.6 (the roadmap, §12, marks what is still planned); decisions in §14, open ones there too |
| **API version** | v1beta1 (`crewkube.com/v1beta1`) |
| **Created** | 2026-11-26 |
| **Revised** | 2026-12-22, new kinds from [0003](0003-resource-kinds.md) (`ToolProvider`, `StateStore`, `AgentTrigger`, `InterfaceContract`, `AgentProfile`); 2026-12-11, after an architecture and documentation review; earlier, 2026-12-03, after three architecture reviews (the third on the runner). The reviews themselves are not part of the repository |
| **Depends on** | [0002 Runtime contract](0002-runtime-contract.md) |
| **Extended by** | [0003 Resource kinds](0003-resource-kinds.md): the full design of the five kinds it adds; this document summarizes them |

## 1. Top-level architecture

CrewKube is the Kubernetes-native platform for **agentic microservices**. A conventional microservice wraps deterministic business logic behind a service interface; an agentic microservice wraps probabilistic reasoning behind a versioned, typed service interface. Both live side by side in one application and use familiar HTTP request and response patterns. Model-backed calls have their own latency and failure behavior. CrewKube owns contracts, deployment, composition, lifecycle, and governance; it does not own the reasoning loop (§11).

**Principles.** The 22 design principles in the public docs ([Concepts, Design principles](../docs/concepts/principles.md)) are the yardstick for every change to this proposal; a change that breaks one says so and why.

**Who it is for.** Platform and application teams that already run services on Kubernetes and want agents as governed, typed services next to them. **Who it is not for:** teams without Kubernetes, chat assistants that need a ready-made UI, notebook or local prototypes, and building the reasoning loop itself, which belongs to an agent library.

![Agents as microservices: clients reach services and agents through the same API gateway, and an event broker delivers events to agents; each agent is its own service with interfaces, tools, skills, memory, a CrewKube gate, and a runner; an agent calls existing services as tools and other agents as peers; only the model gateway reaches model providers such as OpenAI, Anthropic, Google, and Azure outside the cluster](../docs/assets/diagrams/core-architecture.svg)

A minimal deployment is one `Agent` YAML. A multi-agent application adds Agent files that reference each other as tools, and optionally an `Application` that groups them and reports aggregate state. A `Flow` runs agents in a fixed order, in parallel, or with human approval. Every agent has its own workload, service endpoint, configuration, and scaling lifecycle.

The framework is general-purpose at the application boundary. Agents can participate in DevOps reviews, microservice request paths, monitoring pipelines, event pipelines, and scheduled workflows. An agent can call existing HTTP services and MCP tool servers and can be called by ordinary software. Existing workloads retain their Kubernetes and GitOps lifecycle.

![CrewKube architecture inside the cluster: each Agent Pod has a CrewKube gate and a runner; the gate calls peer agents, services, MCP servers, optional state stores, and the model gateway, the only way out to model providers; the operator turns CrewKube resources into Kubernetes objects outside the request path](../docs/assets/diagrams/architecture.svg)

**Control plane.** One operator binary watches the resource kinds and reconciles native Kubernetes resources. It publishes observed state through the Kubernetes API.

**Flow engine.** An optional, separately installed component runs `FlowRun`s with the default engine (§3). It calls agents like any other caller, so the operator stays out of the request path.

**Runtime.** Every agent Pod has two containers:

- the **runner**: a harness (the agent loop) plus a thin adapter that implements the runtime contract (§4). By default this is the built-in runner, nano, written in Go (§5); custom runner images implement the same contract;
- the **CrewKube gate**: a sidecar that CrewKube owns and that is the same for every runner. It serves the agent's external API and mediates the runner's configured remote calls. It enforces identity, schemas, guardrails, budgets, and policies, holds all credentials, and keeps runs, sessions, and memory scoped to their owners. It forwards to the runner on localhost. The runner protocol routes model and remote tool calls through the gate (§4.2). See §7.1 for the network boundary.

**The gate is the infrastructure runtime; the runner is the intelligence runtime; the runtime contract is the boundary that makes CrewKube harness-independent.**

There is no central gate: each agent's gate is in its own Pod, and callers talk to agents directly. During an operator outage, existing Pods can serve their last applied configuration while their dependencies are available. Rollouts, configuration changes, and operator-driven detection of interrupted async runs wait for recovery.

![The operator configures through the Kubernetes API; callers and agents talk directly](../docs/assets/diagrams/operator-out-of-path.svg)

**Capability levels.** A developer deploys and calls one agent without installing a database, message broker, workflow engine, external model gateway, or other distributed runtime. Everything beyond that is optional, in three levels:

![Capability levels: core, distributed applications, optional integrations](../docs/assets/diagrams/capability-levels.svg)

| Level | Contents | Extra infrastructure |
|---|---|---|
| 1 · Core | Operator, `Agent`, `Skill`, `ModelProvider` with the generated model gateway, built-in runner, gate, sync interfaces, telemetry | None |
| 2 · Distributed applications | Peer agents, MCP tools (`ToolProvider`), async runs, budgets, `Application`, `Flow`, `AgentTrigger`, `InterfaceContract`, `AgentProfile`, evaluation | No database or broker: async runs use the Kubernetes run store (§6.2); `Flow` uses the optional flow engine from the Helm chart; `AgentTrigger` uses CronJobs |
| 3 · Integrations | Sessions and streaming (need a `StateStore`: Redis from v0.3, PostgreSQL from v0.4), long-term memory (needs a `StateStore` with search: PostgreSQL from v0.4, Redis 8 or later from v0.5), Argo, Temporal, KEDA, model gateway, object storage, PostgreSQL run store, service mesh, egress gateway, sandbox runtimes | Installed only when needed |

A lower level never requires a higher one. Targets for level 1: two commands (`helm install`, `kubectl apply`), one mandatory resource kind, no custom code, no proprietary SDK, first call within five minutes after the cluster, model credential, and caller permissions have been prepared.

**Simple by default. Scalable by design. Secure by construction. Extensible by contract. Kubernetes-native by choice.**

## 2. API surface and ownership

| Resource | Authored by | Responsibility |
|---|---|---|
| `Agent` | Application team or GitOps | Declares one executable agent: instructions, model, runner, interfaces, tools and their targets, limits, workload. Owns its generated resources. |
| `Skill` | Skill author, often a platform or expert team | A reusable skill: its description, instructions, and files inline, or a digest-pinned OCI artifact. Validated on apply, checked against every Agent that uses it, and listed with its description and users. Agents use it by name. |
| `Flow` | Application team or GitOps | A fixed sequence of steps (agent or service calls, approvals) with dependencies and conditions, and the engine that runs it. Callable like an agent. |
| `FlowRun` | A caller, the flow engine, or `kubectl` | One execution of a Flow: input, user context, per-step status and revision, and pending approvals. |
| `AgentPolicy` | Namespace or platform admin | Governance for the Agents of its namespace: model allowlist, limit ceilings, required guardrails (§7.4). Evaluated by the operator, enforced by the gate. Never grants access. From v0.3. |
| `ModelProvider` | Whoever holds the provider key | One connection to a model service: type, URL, credential, and the Agents that may use it (§5). The operator generates the namespace's model gateway from it. From v0.1. |
| `AgentMemory` | Application or platform team | Long-term memory for the Agents it grants access: partitioning per user or per caller, search, retention, and guardrails for every saved record (§6.9). The records live in the memory store, never in the resource. From v0.4. |
| `AgentKnowledge` | Domain experts or a sync job | Shared knowledge: curated facts that are the same for every user, written by its editors and only read by the Agents it grants access (§6.10). The records live in the memory store. From v0.4. |
| `Application` | Application team or GitOps | Optional grouping. Members are the Agents whose `spec.applicationRef` names it. Reports membership, tool-graph resolution, and aggregate readiness (status `agents`, `readyAgents`, `unresolved`, condition `Ready` with `AllReady`, `MembersNotReady`, or `NoMembers`). Owns nothing. |
| `ToolProvider` | The team running the tool server | One connection to an MCP server (from v0.5 also an A2A agent): address, transport, optional credential, and the Agents that may use it. Agent tools pick one tool from it (§3). From v0.2. |
| `StateStore` | Namespace or platform admin | One Redis or PostgreSQL connection for the namespace's sessions, memory and knowledge, or runs, with its own credential, checked by the operator before any data lands (§6.8). From v0.3. |
| `AgentTrigger` | Application team or GitOps | Calls one interface of one Agent on a schedule, as its own caller identity, through a generated CronJob (§6.3). From v0.3. |
| `InterfaceContract` | The team that owns an operation | A named interface with its schemas per version, implemented by several Agents or Services instead of copying the schemas (§3). From v0.3. |
| `AgentProfile` | Application or platform team | Shared defaults for an Agent's `model`, `runner`, `limits`, and `workload`; an Agent names at most one (§10). From v0.4. |

The five kinds above are specified in [0003](0003-resource-kinds.md).

Runs of single agents (§6) are a logical HTTP API, not a resource authors write. The default run store keeps each async run, with its input and output, as an `AgentRun` object, so `kubectl get agentruns` works at low volume; other run stores keep them elsewhere.

**Application is not a deployment controller.** It groups agents and reports on them: organizational ownership labels, aggregated readiness, and the dependency graph of tool targets. It owns no Kubernetes objects. Metrics and cost roll-ups depend on the availability of their source data. It never creates workloads and never templates Agents; Helm, Kustomize, or GitOps tools do that.

Membership has a single source of truth: the Agent's `applicationRef`, the same way a Service selects Pods. The Application holds no roster and no bindings, so adding or removing an agent touches one file. `applicationRef` is optional and mutable. Deleting an Application does not affect its agents; they keep running and drop out of the aggregate.

Use namespaced resources and same-namespace references. Use the versioned API group `crewkube.com/v1beta1`. Define structural OpenAPI schemas, name-keyed lists (`x-kubernetes-list-type: map`), CEL rules for discriminated variants, and a `/status` subresource. Validate cross-object references in reconciliation, not admission, so GitOps can apply files in any order. Expose printer columns for readiness and endpoint. Keep instructions and credentials out of status. Async run input and output are an explicit exception to the usual payload-free status convention and are stored only in `AgentRun` status when using the default run store. [Kubernetes CRD documentation](https://kubernetes.io/docs/tasks/extend-kubernetes/custom-resources/custom-resource-definitions/)

| Agent section | Meaning |
|---|---|
| `profile` | Optional. An `AgentProfile` of the namespace whose `model`, `runner`, `limits`, and `workload` fill the fields the Agent omits (v0.4, §10). |
| `instructions` | What the agent does and how: the system prompt handed to the runner. One field; there is no separate task description. |
| `model` | The `ModelProvider` of the agent's namespace to use (§5), and the model name. The Agent holds no endpoint and no key; the runner calls the model through the gate. Optional only when the Agent's profile sets it. |
| `runner` | Optional. Without it the Agent runs on the built-in runner nano (§5); `runner.image` names a custom runner image for another harness, which declares its contract version in its capabilities (§4). |
| `skills` | Skills the agent may load, by `Skill` name (§5). |
| `interfaces` | Named inbound operations: name, version, input and output JSON Schema inline or from an `InterfaceContract` (§3), optional operation-specific instructions, allowed callers (and which of them may assert an end user), whether a user context is required (§3), and optional session settings (§6.8). |
| `callers` | Shorthand for the allowed callers of the default interface, used only when `interfaces` is omitted (see Defaults). |
| `applicationRef` | Optional membership in an `Application`. |
| `tools` | Named outbound operations. Each declares a description and exactly one target: a peer agent interface, an HTTP service operation, one tool of a `ToolProvider` (MCP, from v0.5 also A2A), or a trusted local handler. |
| `memory` | Long-term memories the agent uses, by `AgentMemory` name, each `read` or `readWrite` (§6.9). |
| `knowledge` | Shared knowledge the agent reads, by `AgentKnowledge` name (§6.10). |
| `limits` | The agent's own limits: the execution budget (§6.4), concurrency per replica (§6.6), and, for custom runners with built-in tools, a native tool allowlist. Each field states its enforcement point (§7). An `AgentPolicy` can set ceilings (§7.4). |
| `workload` | Execution mode (§9), replicas or autoscaling, compute resources, and an optional `runtimeClassName` for sandboxes (§7). |

### Example

These fragments illustrate the API shape. The `runner` section shows the defaults and can be omitted. They assume a `ModelProvider` named `anthropic` (§5) and separately provisioned services.

`application.yaml` (optional)

```yaml
apiVersion: crewkube.com/v1beta1
kind: Application
metadata:
  name: incident-response
spec: {}
```

`skills/incident-triage.yaml`

```yaml
apiVersion: crewkube.com/v1beta1
kind: Skill
metadata:
  name: incident-triage
spec:
  description: Triage an incident. Use when an alert or incident ID is given.
  instructions: |
    1. Get a log summary with summarizeLogs.
    2. Rate the severity with the scale in severity-scale.md.
    3. Recommend the next step.
  files:
    severity-scale.md: |
      critical: customer-facing outage or data loss
      high: degraded service, no workaround
      low: everything else
  requires:
    tools: [summarizeLogs]   # every Agent that uses this skill must declare it
```

`agents/triage.yaml`

```yaml
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: triage
spec:
  applicationRef:
    name: incident-response
  instructions: |
    Classify incidents and recommend next steps.
  model:
    provider: anthropic
    name: claude-sonnet-5-5
  skills:
    - name: incident-triage
  interfaces:
    - name: classify
      version: v1
      instructions: Answer with the severity first.   # optional, added to the agent's instructions
      inputSchema:
        type: object
        required: [title]
        properties:
          title:
            type: string
      outputSchema:
        type: object
        required: [severity]
        properties:
          severity:
            enum: [low, high, critical]
          nextSteps:
            type: array
            items:
              type: string
      requireUserContext: true
      allowedCallers:
        - serviceAccount: incident-api
          assertsUser: true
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
          name: incident-tools
          tool: normalize-severity
  limits:
    budget:
      maxDuration: 45s
      maxDelegationDepth: 2
      maxToolCalls: 5
  workload:
    mode: Deployment       # default
    replicas: 1
```

A separate `agents/log-summary.yaml` exposes the `summarize` interface with `agent: triage` in its `allowedCallers`. A `ToolProvider` named `incident-tools` points at the Service of a deterministic MCP server (§3).

**Another harness needs only an adapter.** To run the same agent on a different harness, point `runner` at a runner image for it. The rest of the Agent and every caller stay unchanged:

```yaml
  runner:
    image: registry.example.com/crewkube/runner-claude-agent-sdk:0.1.0
```

A minimal deployment is one Agent with no `applicationRef` and no targeted tools.

### Defaults

The smallest useful Agent names instructions, a model from a `ModelProvider` of its namespace (§5), and who may call it:

```yaml
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: classifier
spec:
  instructions: Classify customer requests.
  model:
    provider: openai
    name: gpt-5
  callers:                 # shorthand for the default interface's allowedCallers
    - serviceAccount: support-api
```

Without `interfaces`, the operator adds one default interface, `ask` version `v1`, with input `{"prompt": string}` and output `{"text": string}`; `spec.callers` is its allowed-caller list; it is refused when `interfaces` is set, so there is one place per interface to look. Sessions are off for the default interface. Runner, resources, probes, Service, telemetry, deadline (60 s), and concurrency have defaults. Nothing is open by default: an Agent without any allowed caller is deployed but reports that no one can call it.

**Catalog metadata.** Recommended labels and annotations (`crewkube.com/domain`, `crewkube.com/team`, `crewkube.com/owner`, a description) make agents discoverable with `kubectl` and are aggregated by the Application. No separate registry database.

## 3. Interfaces, tools, and workflows

An **interface** is an operation the agent offers to callers. A **tool** is an operation available to the agent, bound to exactly one target. Multiple interfaces share one Service. Ingress, TLS termination, and public routing use the cluster's existing infrastructure.

### Interface contract

- **Route.** `POST /v1/interfaces/{name}/{version}`. `/v1` versions the CrewKube runtime API; `{name}/{version}` addresses the business contract. Several versions of one interface coexist during a migration: publish the new version, migrate callers, then remove the old one.
- **Schemas.** Input and output are JSON Schema 2020-12, inline in the Agent or, from v0.3, taken from an `InterfaceContract` that several Agents and Services implement (`contract: <name>` on the interface; the interface's version selects the contract's; never both, [0003 §6](0003-resource-kinds.md#6-interfacecontract-v03)). One dialect means one validation behavior across runners. The gate validates input before the runner sees it and output before the caller sees it.
- **Compatibility.** An interface version is a promise. When a change to an existing version's schema would break callers (a new required input field, a removed or narrowed output field), the operator does not apply it and reports `IncompatibleInterfaceChange`; a new version is the way to change the contract. The same holds when the change comes from an `InterfaceContract`: every implementing Agent compares against its own last applied schemas, so none applies an incompatible edit.
- **Discovery.** The gate serves `GET /v1/interfaces` (names, versions, descriptions), `GET /v1/interfaces/{name}/{version}` (one interface with its schemas), and `GET /v1/openapi.json` (an OpenAPI 3.1 document generated from the Agent), so callers can generate clients. Discovery answers per agent and lists only what the caller may call. For people browsing what exists, the operator also builds an **interface catalog** per namespace (v0.2): one OpenAPI 3.1 document with every interface of every Agent and Flow, their descriptions, schemas, and Service addresses, never callers or payloads. It lives in generated ConfigMaps, one per Agent (`crewkube-catalog-<agent>`, labeled `app.kubernetes.io/component=catalog`, key `openapi.json`, a complete OpenAPI document, owned by the Agent so its deletion removes it; one shared ConfigMap filled the 1 MiB ConfigMap limit at about 680 Agents in the v1beta1 benchmark), is updated on every reconcile, and `kubectl crewkube catalog` prints it, optionally for one Application, for import into a developer portal such as Backstage. In the joined document every path and schema name starts with the agent's name (`/<agent>/v1/interfaces/{name}/{version}`), so equal interfaces of different agents stay apart; each path names the agent's Service as its server, and the call goes there without that first segment. Clients are generated from an agent's own `/v1/openapi.json`. Reading it needs read access to ConfigMaps in the namespace; calling still needs `allowedCallers`.
- **Request and response.** The body is the input exactly as the interface's `inputSchema` describes it, and a successful response body is the output exactly as `outputSchema` describes it, so an agent call looks like any other microservice call and the OpenAPI document shows the business schemas, not a wrapper. Everything else travels in headers: `Authorization: Bearer` with the caller's ServiceAccount token (§7.2); the user context in `Crewkube-User` (percent-encoded UTF-8), `Crewkube-User-Issuer`, and, for verified users, `Crewkube-User-Token` (§7.3); the remaining budget in `Crewkube-Budget`, a structured-field dictionary such as `duration=40s, depth=2, toolCalls=10`, and the usage in the response's `Crewkube-Budget-Used` (§6.4); the call chain in `Crewkube-Call-Chain` (§7.2); plus `Idempotency-Key`, `Prefer: respond-async`, `traceparent`, and the session headers (§6.8). Errors use RFC 9457 problem details (`application/problem+json`) with the stable code in `code`.
- **Errors.** Stable codes with fixed HTTP statuses: `InvalidInput` (400), `UserContextRequired` (400), `Unauthenticated` (401), `Forbidden` (403), `SyncNotSupported` (405, a `Job` mode agent answers asynchronous runs only), `NotFound` (404, unknown interface, version, run, or session; `SessionNotFound` for sessions), `SessionBusy` (409), `SessionConflict` (412), `PayloadTooLarge` (413), `BudgetExceeded` (422), `CallCycle` (422, the called agent is already in the call chain), `GuardrailViolation` (422, an input guardrail blocked the call), `RateLimited` (429, the agent's queue is full), `Internal` (500), `InvalidOutput` (502, the model's output failed the schema after the runner's retries), `ToolFailed` (502), `OutputBlocked` (502, an output guardrail blocked the result), `PolicyViolation` (503, the agent is suspended by a `Hard` policy rule; not retryable), `Overloaded` (503, the replica is at its concurrency limit), `ModelUnavailable` (503, the model provider is rate-limiting or failing), `DeadlineExceeded` (504). `Cancelled` and `Interrupted` occur only as the status of a stored run. Each code states whether a retry can help; `RateLimited` and `Overloaded` carry `Retry-After`. `PolicyViolation` is not retryable while suspension applies. Status reasons such as `UnsupportedCapability` belong to the Agent's status, not to calls.
- **Operation instructions.** `interfaces[].instructions` adds instructions for one operation on top of the agent's instructions, so one agent can serve distinct operations cleanly.

**Structure, not truth.** A schema guarantees that a response has the expected structure. It does not guarantee that the content is correct. Correctness is measured by evaluation (§10, `AgentEvaluation`), not promised by the schema.

### Decision interfaces

Many agents only decide: route a ticket, gate an expensive step, approve or flag, pick a severity. They are the cheapest and most predictable agents and the building blocks of routing and checks in Flows, so CrewKube gives them a shorthand. A decision interface is an ordinary interface whose output is one option from a fixed set; it declares `decision` instead of `outputSchema`:

```yaml
interfaces:
  - name: decide
    version: v1
    inputSchema:
      type: object
      required: [title]
      properties:
        title:
          type: string
        errorRate:
          type: number
    decision:                       # instead of outputSchema
      options:
        escalate: A person must look at it now
        auto-resolve: A known issue with an automatic fix
        ignore: Noise; no action needed
      reason: true                  # add a short reason; default false
      examples:                     # optional; at most 20
        - input:
            title: Disk full on db-1
            errorRate: 0.4
          decision: escalate
      minConfidence: 0.8            # optional
      whenUnsure: escalate          # required with minConfidence
```

| Aspect | Behavior |
|---|---|
| Output schema | Generated by the operator: `decision` (an enum of the options), `reason` (a string, if enabled), `confidence` (a number from 0 to 1, when known), `unsure` (a boolean). It appears in discovery and OpenAPI like any schema; `decision` and `outputSchema` are mutually exclusive. At most 50 options; small models do best with fewer than 10. |
| Compatibility | Adding or renaming an option is an incompatible change, because callers and Flow routes may not handle it; it needs a new version. Removing an option or changing a description is compatible. |
| Prompt | The built-in runner builds the request from the agent's and the interface's instructions, the options with their descriptions, the examples, and the input, and asks for the option as structured output in the provider's JSON response format (not a tool call, because providers return token probabilities only for message content), with a low temperature where the model accepts one (some reject any setting) and a small output limit. With no tools declared, a decision is a single model call. |
| Confidence (v0.2) | Models do not report calibrated confidence when asked, so CrewKube never asks. `confidence` is the probability of the chosen option computed from the model's token probabilities, present only when the configured provider, model, and structured-output mode return usable token probabilities. It is the joint probability of the tokens that spell the chosen option inside the JSON value (the exponential of their summed log probabilities); the JSON around the value is excluded. This is correct when an option spans several tokens and when options share a prefix. Both sides must declare them: the runner with the `tokenProbabilities` capability (0002 §10), and the provider by its type (`openai`, `azure-openai`) or, for `openai-compatible`, with `capabilities: [tokenProbabilities]` on the `ModelProvider` (§5). Checked in the providers' documentation (2026-12-11): OpenAI returns token probabilities for message content only, so decisions use native JSON output, not a tool call; Anthropic does not return them; Ollama's OpenAI-compatible API does not support them. vLLM and the full v0.2 support matrix are pending integration tests. |
| Unsure handling (v0.2) | With `minConfidence`, a decision below the threshold becomes `whenUnsure` with `unsure: true`. The fallback is a declared, visible outcome, never a silent guess. The operator refuses `minConfidence` for a model without token probabilities (`ConfidenceUnsupported`), so a decision is never unsure on every call; a single response that unexpectedly lacks them is also unsure. |
| Decision metrics (v0.2) | The gate counts decisions per option and unsure decisions (`crewkube_decisions_total`). Options are a fixed, small set, so they are safe as a metric label, unlike run IDs or usernames (§9). |
| Flows | A `route` over a decision interface is checked against its options: a case naming an unknown option, or an option with neither a case nor a `default`, is reported in the Flow's status before any run. |
| Evaluation | `AgentEvaluation` reports accuracy and a confusion matrix per option for decision interfaces (v0.3). |

Small models, such as Qwen3 4B served in the cluster by vLLM or Ollama, are candidates for bounded decisions; `examples` help them most. The gate sends model input to the configured provider. Measure accuracy, cost and latency on representative inputs before choosing the model, deployment and examples (§5).

### Guardrails

Guardrails check content where schemas cannot: personal data in an input, a leaked secret in an output, a business rule on a typed result. They are **interface settings enforced by the gate**, never by the runner, so they hold for every runner.

```yaml
interfaces:
  - name: answer
    version: v1
    guardrails:
      input:
        - check: pii                 # built into the gate
          action: redact
        - agent: prompt-guard        # a guard agent's interface returning {allow, reason}
          interface: check
          version: v1
      output:
        - check: secrets
          action: block
        - cel: "self.refund.amount <= 500"
```

| Point | When | From |
|---|---|---|
| Input | After input schema validation, before the runner sees anything | v0.2 |
| Output | After output schema validation, before the caller sees anything | v0.2 |
| Tool results | Before a tool or peer result returns to the runner, where prompt injection enters | v0.3 |

**Checks.** Three kinds, in the order the gate runs them:

1. **Built-in deterministic checks** in the gate (`check`), no model call, v0.2: `secrets` (PEM private keys, cloud and Git host tokens, model provider keys, JWTs; patterns only, no entropy guessing), `pii` (email addresses, phone numbers in international form or with an area code in parentheses, IBANs with their checksum, card numbers with the Luhn check, IPv4 and IPv6 addresses; a subset with `types`), `size` (bytes, string length), and `denylist` (words or regular expressions). `redact` writes `[REDACTED:<type>]`. National identifiers (social security or tax numbers) follow later as named sets per country.
2. **CEL rules** (`cel`) on structured input or output, with the value as `self`: business invariants JSON Schema cannot express, such as a maximum refund or "never recommend deletion at low severity". Typed output makes these exact; this is the advantage over guardrails on free text. A rule that cannot be evaluated, for example on a missing field, fails. v0.2.
3. **Model-based checks** (`agent` or `service`): prompt injection, toxicity, off-topic. They call a **guard**: an ordinary CrewKube agent, or a service, whose interface returns `{allow, reason}`, fixed in v0.3; a model-based check blocks or flags, never redacts (§14.2 D8). No new protocol: the call reuses interfaces, `allowedCallers`, deadlines, and tracing, and existing guard models or libraries sit behind it. v0.3.

**Actions.** `block` (default) stops the call: a blocked input answers `GuardrailViolation` (422), a blocked output `OutputBlocked` (502), because it is the agent's failure. `redact` replaces the matching parts (built-in checks only). Revalidate the transformed data against the relevant schema before passing it on. `flag` only records the decision. Every decision is recorded with the run and in the audit log line (`guardrails`, as `<point>/<check>:<action>`), without the matched content, and counted in `crewkube_guardrail_decisions_total`. Input guardrails run before an async run is stored, so a stored run holds only the redacted input.

**Limits.**

- **Probabilistic checks are not a security boundary.** A classifier lowers the risk of injection or toxicity; it does not stop a determined attacker. The boundary stays authorization, credentials, and budgets (§7.1). An injected instruction can still trigger any operation the destination authorizes. Use destination-side authorization for sensitive operations.
- **Streaming.** Text already streamed cannot be taken back. An interface with a `block` or `redact` output guardrail streams no deltas; the stream carries only the final, checked output.
- **Cost.** A model-based check adds a call per request. Guard calls are not charged to the call's budget; the audit line counts them (`guardCalls`), so the cost of guarding is visible.
- **Failure.** A guard that cannot be reached, refuses the call, or answers without a boolean `allow` counts as a block: guardrails fail closed. A blocked tool result reaches the runner as a `GuardrailViolation` tool error.
- **Runner guardrails** (for example those of the agent library) stay allowed as quality features; only the gate's guardrails are enforced.

An `AgentPolicy` (§7.4) can require guardrails for selected agents; an Agent can add guardrails but not remove required ones. Guardrails are not their own kind: the owner who needs them mandatory, the namespace or platform admin, already owns `AgentPolicy`.

### Tools

Tool targets are a discriminated union:

| Target | Resolves to |
|---|---|
| `agent` | A peer Agent's declared interface and version, at its stable Service address, called through the peer's interface route (`POST /v1/interfaces/{name}/{version}`). |
| `service` | One HTTP operation of an ordinary Service, declared inline: `serviceRef` (name, port), `method`, `path`, a required `inputSchema` (the tool's arguments, sent as the JSON body), and an optional `outputSchema` the gate validates the response against; or, from v0.3, `contract: {name, version}` of an `InterfaceContract` the Service implements, instead of both schemas. |
| `toolProvider` | One tool of a `ToolProvider` (`name`, `tool`), with an optional pinned `inputSchema` and `outputSchema`. A ToolProvider with `protocol: mcp` is an existing MCP server over Streamable HTTP ([MCP specification](https://modelcontextprotocol.io/specification)), from v0.2; with `protocol: a2a`, an A2A agent that CrewKube does not run, whose skill is the `tool` and whose `inputSchema` is then required, from v0.5. CrewKube Agents are always called with `agent`, never through a ToolProvider. |
| `local` | A trusted handler packaged in a custom runner's image; the built-in runner has none. |

The runner reaches every non-local target through the gate, which adds the caller token and user context, counts the call against the budget, and records it in the run (§4.2). The runner sees every target type through one tool route; for ToolProvider targets the gate speaks MCP (or A2A) and lists only the granted tools. An unreachable target is a failed tool call the model can adapt to (`ToolFailed`), not a failed run: the gate stops connecting after five seconds, because a Service without ready endpoints may drop connection attempts instead of refusing them, and a connected target then has until the run's deadline.

**Tool providers.** A `ToolProvider` holds the connection once: a Service of the namespace (`serviceRef`, `path`) or a `url`, an optional `credentialRef`, and `access`, the Agents that may use it ([0003 §3](0003-resource-kinds.md#3-toolprovider-v02)). Moving or re-keying a server touches no Agent; changing it rolls out exactly the Agents that use it. Without a credential, the gate sends the calling Agent's token with the audience `crewkube.com/<namespace>/<toolprovider>` (§7.3); with one, the server receives the credential instead. An Agent whose tool names a missing ToolProvider, or one whose `access` excludes it, is not rolled out (`ToolProviderNotFound`, `ToolProviderAccessDenied`). The ToolProvider's status shows its users and aggregates their `Degraded` reports.

Each ToolProvider target maps one agent tool to one server tool. This is deliberate least privilege: the agent sees only the tools it was granted, not everything a server offers. The cost is verbosity for servers with many tools; a grouping construct can be added later if that cost shows up in practice. The gate discovers each granted MCP tool's input schema from its server and reports a missing tool or an unreachable server in the `Degraded` condition, never in readiness (§8); calls to such a tool fail with `ToolFailed`. The model sees the **description from the Agent**, never the server's: a server cannot inject instructions through its tool descriptions. A tool may also declare its `inputSchema`; the gate then refuses calls while the server's schema differs, so a server cannot change a tool's shape unnoticed. The digest of the discovered definitions is recorded with every run (§8).

**Outside agents (ToolProvider `protocol: a2a`, v0.5).** A tool on an A2A ToolProvider brings an agent built outside CrewKube into the tool list, with the same argument validation, budget, user context, and timeline as any other tool. The gate reads the target's agent card at startup and reports an unreachable agent or a missing skill in `Degraded`, as for MCP. A call sends the arguments as a data part with `message/send`, follows the task until it ends or the run's deadline passes, and returns the task's data part, validated against `outputSchema` when one is declared, or its text as `{"text": …}`. When the run ends first, the gate cancels the task. In-cluster A2A servers receive a token with their ToolProvider's audience, like MCP servers. A credential for an outside agent is the ToolProvider's `credentialRef`, a Secret whose `crewkube.com/usable-by` annotation names the ToolProvider (`toolprovider/<name>`). Agent Pods never reach the internet, so an outside URL is reachable only through the egress gateway (v0.5); before that, a ToolProvider with an outside URL is not ready (`EgressGatewayRequired`).

**Approval (v0.4).** A tool can require a person's approval before each call:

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

The gate holds the call, sets the run to `AwaitingApproval`, and records the pending call (tool and arguments) in the run. An approver, a caller listed in `approvers` (same syntax as `allowedCallers`; typically a console acting for a user with `assertsUser`), reads it with `GET /v1/runs/{id}` and answers `POST /v1/runs/{id}:approve` or `POST /v1/runs/{id}:reject` with an optional reason. Approved, the gate makes the call unchanged; arguments cannot be edited. Rejected or timed out, the runner receives a tool result that says so and why, so the model can adapt; neither fails the run. The decision, the approver, the user hash, and the time go into the run's timeline (§6.1) and the audit log. Limits: the runner waits on its open tool call, so approval needs an asynchronous run; in a synchronous run the call is rejected at once with the reason `approval needs an asynchronous run`. The wait counts against the run's deadline, `timeout` defaults to the remaining deadline and cannot exceed it, and the waiting run keeps its concurrency slot. A Pod that ends during the wait interrupts the run like any other. Waits of hours or days belong in a Flow approval step, which holds no connection. Approvers see the arguments, which are user data, so the role is granted like read access to runs. An `AgentPolicy` can require approval for matching tools (§7.4).

**Tool search (v0.3).** Every declared tool costs prompt tokens and model attention; an agent with dozens of tools, or a small model, chooses worse. With `toolSearch`, an Agent whose declared tools exceed a threshold shows the model only its pinned tools and two tools served by the gate:

```yaml
spec:
  toolSearch:
    threshold: 20
    pinned: [lookupOrder]
```

`tools_search` takes a query and returns up to five matching declared tools with name, description, and input schema, matched on the names and the descriptions from the Agent; `tools_call` takes a tool name and arguments. The gate validates and authorizes `tools_call` exactly like a direct call, and the search covers only the Agent's own declared tools, so nothing undeclared ever becomes reachable. Because the runner's tool list stays fixed, every runner supports it. The cost is one extra model step per new tool, and models fill nested arguments less reliably through `tools_call`; pin the frequent tools. The names `tools_search` and `tools_call` are reserved. Search by embeddings may follow if matching on words proves insufficient.

Reject duplicate, undeclared, and incompatible targets during reconciliation. Check declared interface versions against the peer's declared interfaces. The operator resolves addresses from Service identity without waiting for Pods or calling third-party endpoints.

Local deterministic tools run as trusted handlers in a custom runner's image, or as a sidecar when they need separate packaging. Shared tools and tools needing their own credentials run as a separate Deployment and Service. Large inputs and outputs move as artifact references, not inline JSON (§6.5, v0.4).

**Tools describe available calls. Flows define execution order.** A triage agent can decide to ask a peer for a log summary. A flow can require log and metric collection in parallel, pass both outputs to classification, and require approval before publishing a critical report. Give each mandatory step one owner. CronJobs, CI pipelines, event sources (§6.3), and external workflow engines invoke the same interfaces as conventional applications.

### Flows

![An external workflow engine owns execution and calls CrewKube agents](../docs/assets/diagrams/external-workflows.svg)

External engines come first: v0.2 documents how Argo Workflows and Temporal call agent interfaces, with no CrewKube component involved. The `Flow` resource is the convenience for small cases.

A `Flow` defines steps and their order. Like the runner, the engine that executes it is replaceable: CrewKube ships a minimal default engine for small DAGs, and an adapter can hand the same Flow to an established engine. CrewKube does not grow its own general-purpose workflow engine. In this example, the `incident-classifier` agent takes the `logs` and `metrics` outputs and returns a `severity`.

```yaml
apiVersion: crewkube.com/v1beta1
kind: Flow
metadata:
  name: incident-report
spec:
  engine: crewkube            # default; or: argo
  allowedCallers:
    - serviceAccount: incident-api
      assertsUser: true
  steps:
    - name: logs
      call:
        agent: log-summary
        interface: summarize
        version: v1
      input:
        incidentId: "${flow.input.incidentId}"
    - name: metrics           # no dependency: runs in parallel with logs
      call:
        agent: metrics-check
        interface: analyze
        version: v1
      input:
        incidentId: "${flow.input.incidentId}"
    - name: classify
      dependsOn: [logs, metrics]
      call:
        agent: incident-classifier
        interface: classify
        version: v1
      input:
        logs: "${steps.logs.output}"
        metrics: "${steps.metrics.output}"
    - name: approve
      dependsOn: [classify]
      when: "steps.classify.output.severity == 'critical'"
      approval:
        approvers:
          - group: oncall
    - name: publish
      dependsOn: [approve]
      call:
        service: status-page
        port: http
        method: POST
        path: /v1/incidents
      input:
        report: "${steps.classify.output}"
```

**Steps.** A step calls an agent interface (`agent`, `interface`, `version`) or one HTTP operation of a Service (`service`, `port`, `method`, `path`; the step input is the JSON body, the JSON response its output), or waits for approval. `dependsOn` orders steps; steps without a dependency between them run in parallel. `when` skips a step. Inputs and conditions are CEL expressions over the flow input and earlier step outputs (see Expressions below). Each step has a timeout and bounded retries. The engine sends a stable idempotency key per step; a retried call is free of duplicate side effects **only if the receiver deduplicates on that key**. Agents do (their gate deduplicates async runs, §6.2); for service steps, it is the service's responsibility, and steps calling services that do not deduplicate should not be retried automatically (`retries: 0`). The run's user context (§7) and budget (§6.4) are passed to every step. Each step records the agent revision that served it (§8).

**Expressions.** All expressions are [CEL](https://kubernetes.io/docs/reference/using-api/cel/). Fields that are always an expression (`when`, `route.on`, `forEach`, `evaluate.accept`, `evaluate.feedback`) hold plain CEL, like guardrail rules. In `input`, a value that is exactly `"${expr}"` is evaluated and keeps its JSON type (object, list, number, string); any other value is a literal, and there is no interpolation inside longer strings. Variables: `flow.input`, `steps.<name>.output` (and `.outputs` after `forEach`), `item` and `index` in a `forEach` step, `attempt` and `evaluation` in an `evaluate` step. Guardrail rules use `self` for the checked input or output.

**Patterns.** The five common patterns for combining agents map onto steps. Three need a step field of their own; each is bounded, so the largest possible run is known before it starts.

![Flow patterns: chaining, routing, parallel, orchestrator-workers, evaluator-optimizer](../docs/assets/diagrams/flow-patterns.svg)

| Pattern | Use it for | In a Flow |
|---|---|---|
| Chaining | A fixed sequence, each step working on the previous output; a check between steps can stop the chain | `dependsOn`; `when` as a check |
| Routing | Classify an input and send it to the agent for that kind | A `route` step |
| Parallel | Independent subtasks at once (sectioning), or the same task several times for a vote | Steps without a dependency between them; `forEach` over a list for votes |
| Orchestrator-workers | Subtasks that are not known in advance: an agent plans them, workers handle them, a last step combines | `forEach` over the plan's output, optionally with `route` per item |
| Evaluator-optimizer | One agent produces, another judges and gives feedback, until the result is accepted | `evaluate` on a step |

```yaml
steps:
  # Routing: one of several agents answers, chosen by a classification
  - name: classify
    call:
      agent: ticket-router
      interface: route          # a decision interface: billing, technical, other
      version: v1
    input:
      ticket: "${flow.input.ticket}"
  - name: answer
    dependsOn: [classify]
    route:
      on: "steps.classify.output.decision"
      cases:
        billing:
          agent: billing-agent
          interface: answer
          version: v1
        technical:
          agent: tech-agent
          interface: answer
          version: v1
      default:
        agent: general-agent
        interface: answer
        version: v1
    input:
      ticket: "${flow.input.ticket}"

  # Orchestrator-workers: a planner returns tasks, one worker call per task
  - name: plan
    call:
      agent: planner
      interface: plan
      version: v1
    input:
      change: "${flow.input.change}"
  - name: work
    dependsOn: [plan]
    forEach: "steps.plan.output.tasks"
    maxItems: 10
    maxParallel: 5
    call:
      agent: coder
      interface: implement
      version: v1
    input:
      task: "${item}"
  - name: combine
    dependsOn: [work]
    call:
      agent: integrator
      interface: combine
      version: v1
    input:
      results: "${steps.work.outputs}"

  # Evaluator-optimizer: a reviewer sends feedback until it accepts
  - name: draft
    call:
      agent: writer
      interface: draft
      version: v1
    input:
      brief: "${flow.input.brief}"
      feedback: "${attempt.feedback}"   # null on the first attempt
    evaluate:
      call:
        agent: reviewer
        interface: review
        version: v1
      input:
        brief: "${flow.input.brief}"
        draft: "${attempt.output}"
      accept: "evaluation.approved"
      feedback: "evaluation.comments"
      maxAttempts: 3
      onExhausted: fail                 # or useLast
```

**`route`.** `on` is a CEL expression; its value selects one case, otherwise `default`; with no default, an unmatched value fails the step (`NoRoute`). Exactly one target is called. The step's output is that target's output, so later steps use `steps.answer.output` whichever agent answered, and the run records the case taken. Targets that feed a common later step should implement the same `InterfaceContract` (§3), so they share one output schema; a route whose cases implement different contracts, or none, is reported in the Flow's status (`RouteSchemasDiffer`), and later steps then see the union of their schemas. Every possible target must allow the flow in its `allowedCallers`; the Flow reports unreachable cases in its status before any run. When `on` reads a decision interface, the cases are also checked against its options (§3).

**`forEach`.** A CEL expression that yields a list; the step runs once per item, with `item` and `index` in its input, at most `maxParallel` at a time (default 5). `maxItems` bounds the list (default 20); a longer list fails the step before any call (`TooManyItems`), never truncated silently. `steps.<name>.outputs` is the list of outputs in item order. By default one failed item fails the step and cancels the others; `continueOnError: true` continues, with `null` in `outputs` and the error in `errors`. Each item has its own idempotency key (the step's key plus the index), so a resumed run does not repeat finished items, and its own allotment of the run's budget (§6.4). A vote is `forEach` over identical inputs, decided by a CEL expression or an agent in the next step. `route` and `forEach` combine on one step: `on` may use `item`, so each task goes to the worker for its kind.

**`evaluate`.** After the step's call, the engine calls the evaluator, an agent or a service, and checks `accept`, a CEL expression over its output (`evaluation`). An evaluator without `call` checks `accept` over the step's own output (`attempt.output`), a rule-based judge. If `accept` is false and attempts remain, the step runs again with `attempt.number`, `attempt.output` (the previous output), and `attempt.feedback` (the `feedback` expression) in its input. `maxAttempts` (default 3) bounds the loop; when it is used up, `onExhausted: fail` fails the step (`NotAccepted`) and `useLast` passes the last output on, marked as not accepted. Every attempt and verdict is recorded in the run; each attempt has its own idempotency key and counts against the budget. An agent that reviews its own work needs no Flow; `evaluate` is for producer and judge being separate agents, models, or owners.

`NoRoute`, `TooManyItems`, and `NotAccepted` are step failure reasons in the `FlowRun`, not HTTP error codes.

**Fixed shape, bounded choices.** A Flow is deterministic orchestration: its shape is declared, and `route`, `forEach`, and `evaluate` choose only within bounds declared in advance. When the model itself should decide which agents to call and how often, use an orchestrator agent with peer agents as tools (§3); its budget (§6.4) bounds it. The two combine: a Flow step can call such an agent.

**Starting a run.** Create a `FlowRun` with `kubectl`, or call the Flow over HTTP like an agent: the flow engine serves one address per cluster, `/v1/namespaces/{ns}/flows/{name}`, with the agents' token audience `crewkube.com/<ns>`; it answers `202 Accepted` with the run's name and serves its status ([0005 §2.2](0005-flow-details.md)). `allowedCallers` and `assertsUser` work as for interfaces. Every call into a Flow is asynchronous by design. A run's user context comes from a trusted caller over HTTP; a `FlowRun` created with `kubectl` can only name the requesting Kubernetes user, issuer `kubernetes` ([0005 §2.3](0005-flow-details.md)).

**Approval.** An approval step pauses the run until an allowed approver approves or rejects it. The approver adds an entry to the run's `spec.approvals`; the validating webhook accepts it only in the requesting user's name, from one of the step's approvers, for a waiting step, and never lets it change ([0005 §2.1](0005-flow-details.md); custom resources have no subresource for this without an aggregated API server). A run can wait for days; nothing holds a connection open.

**Engines.**

| Engine | How it runs | Version |
|---|---|---|
| `crewkube` (default) | The CrewKube flow engine, a separate Deployment with leader election. Run state lives in `FlowRun` status; step outputs live in a Secret owned by the run, readable only by the engine's ServiceAccount, and deleted after a retention time. No database. Hard limits below. | v0.3 |
| `argo` | The Flow is translated into an Argo `WorkflowTemplate` and each run into an Argo `Workflow`; status is mirrored back into the `FlowRun`. Argo provides durability, large artifacts, and its UI. | v0.3 |
| Others | Temporal and Dapr Workflow through further adapters. | Later |

An adapter must support every step field or refuse the Flow: the Argo adapter maps `route` to conditional steps, `forEach` to `withParam` with `parallelism`, and `evaluate` to a recursive template bounded by `maxAttempts`. A Flow using a field an engine cannot map is not ready (`UnsupportedStep`), never run differently.

**Limits of the default engine.** etcd is not an execution database and Secrets are not an artifact store, so the default engine is for small, low-frequency DAGs and says so in numbers. Initial limits, all configurable downward: 20 steps per Flow, 50 items per `forEach`, 5 attempts per `evaluate`, 200 calls per run, 100 active runs per namespace, 256 KiB of step output per run (use application-managed references in v0.3; CrewKube-managed artifacts are planned for v0.4), retention 7 days. Its only repetition is bounded (`forEach`, `evaluate`); it has no open loops, sub-flows, compensation steps, or long-term run history. Flows needing more use another engine. The kind is named `Flow`, not `Workflow`, so it does not collide with Argo's `Workflow` when both are installed.

**Identity.** Each Flow gets its own ServiceAccount. The engine requests an audience-bound token for it per call (its RBAC allows that only for Flow ServiceAccounts, §7.2), so agents authorize a flow by name (an `allowedCallers` entry `flow: incident-report`), never the engine as a whole.

## 4. Runtime contract and the CrewKube gate

The runtime contract is the boundary between CrewKube and the runner. Every other section depends on it, so it is specified in its own proposal (0002) and accepted before CRD types are implemented. This section fixes its scope.

### 4.1 Division of work

Security and correctness controls must not depend on runner code that CrewKube does not own. So the contract splits the work:

![Agent Pod: the gate is the infrastructure runtime, the runner the intelligence runtime](../docs/assets/diagrams/agent-pod.svg)

| CrewKube gate (one implementation, every runner) | Runner (built-in or custom) |
|---|---|
| Serves the agent's Service (port 80, forwarded to the gate's port 8080); the runner listens on loopback only | Serves the runner protocol on `127.0.0.1:8081` (§4.2) |
| Verifies the caller token, checks `allowedCallers`, `assertsUser`, `requireUserContext` | Builds the prompt and runs the reasoning loop: selects tools, interprets their results |
| Validates input and output against the interface schemas (authoritative) | Produces output that matches the schema it is given, and may validate it too |
| Assigns run IDs, issues each run's execution token, records async runs, deduplicates idempotency keys, handles cancellation | Stops work when the gate closes the connection |
| Loads, checks, and appends session history | Uses the history it is given, keeps none |
| Holds the agent's tokens for peers, tools, and the model gateway; validates tool arguments; forwards model, tool, and peer calls; counts them against the budget | Calls models and tools through the gate's loopback endpoints with the run's execution token |
| Exports base telemetry, audit records, and scaling metrics | Exports agent-loop spans under the same trace |

Both containers may validate and emit telemetry; the gate's checks are the authoritative ones. A runner therefore implements four loopback routes and outbound calls to the gate. Async invocation, sessions, event delivery, budgets, and authorization come from the gate for free, which makes custom runners much cheaper to write and impossible to misconfigure into an open door. A runner has no database, session manager, credential store, authorization system, scheduler, or workflow engine of its own.

**The runner decides which tool to call; the gate decides whether the call is permitted.**

![One run: the gate creates the run, the runner reasons, every model and tool call is authorized by the gate, and the gate validates the output](../docs/assets/diagrams/execution-lifecycle.svg)

### 4.2 Contract areas

| Area | Contract |
|---|---|
| Configuration | The operator mounts the effective agent configuration (instructions, model, interfaces with their instructions and schemas, skills) as one file into both containers. Credentials are mounted into the gate container only. The runner validates its configuration at startup and gets tool definitions (name, description, input schema) from the gate at `GET /internal/tools` once per execution, with that execution's token, because the input schemas of ToolProvider tools are discovered by the gate at runtime (0002 §4.3). |
| Inbound (caller → gate) | `POST /v1/interfaces/{name}/{version}` with the input as the body; caller token, user context (§7.3), budget (§6.4), and call chain in headers (§3, Interface contract); `Idempotency-Key`, `Prefer: respond-async`, W3C `traceparent`. Session headers `Crewkube-Session-Id` and `If-Match` (§6.8). Run API `GET /v1/runs/{id}`, `GET /v1/runs/{id}/events` (v0.3), `POST /v1/runs/{id}:cancel`, `POST /v1/runs/{id}:approve` and `:reject` (v0.4), and, for runners with checkpoints, `POST /v1/runs/{id}:resume` (v0.4). Session API `GET` and `DELETE /v1/sessions/{id}`, `DELETE /v1/sessions`. Memory API `GET` and `DELETE /v1/memory/{name}` (§6.9). Discovery `GET /v1/interfaces`, `GET /v1/interfaces/{name}/{version}`, and `GET /v1/openapi.json`. |
| Access | Every route requires an authenticated caller, except the gate's `/health/*`, which reports only status, for the kubelet. Metrics are served on a separate port, `9090` (`/metrics`), for Prometheus. Discovery lists only the interfaces the caller may call. A run can be read, cancelled, or resumed only by the caller that started it, and, if it carried a user context, only on behalf of that user; anyone else gets `NotFound`, as for sessions. The only exception: an approver of a pending tool call may read that run and approve or reject the call. |
| Inbound (gate → runner) | The **runner protocol** on `127.0.0.1:8081`. `POST /v1/execute` carries the run ID, the execution token, the interface name and version, the validated input, the session history and state, the remaining limits (deadline, model calls, tool calls, tokens), and, only for local tools, the user context. The response is one result. With the `streaming` capability, `POST /v1/execute/stream` returns text deltas followed by the result. Closing the connection means cancel. The runner applies the limits itself so it can stop cleanly (the built-in runner ends its loop at them); the gate enforces them independently. |
| Execution token | A random token per run, issued by the gate and valid only while the run is active. The runner sends it with every outbound call: as the API key for model calls, as a bearer token for tools. The gate uses it to attribute each call to its run (budget, user context, call chain, trace, audit) and refuses calls without a live token. It never leaves the Pod and grants nothing outside it. It is an attribution mechanism, not a security boundary against the runner: a malicious runner holds the token of every run it serves; the boundaries against it are the credentials and the network (§7.1). |
| Outbound (runner → gate) | Internal endpoints on a separate loopback-only port (`127.0.0.1:8082`), never on the Service port. **Models:** provider-specific passthrough at `/internal/models/{provider}/…`; the runner points its provider SDK's base URL there, and the gate checks the execution token, enforces the allowed model, budget, and rate limits, reads token usage, and forwards the call with its own token to the namespace's model gateway, which adds the provider key (§5), or directly to an in-cluster provider without a key. There is no universal translation protocol. **Tools:** one route for every target type, `POST /internal/tools/{name}/invoke` with `{"arguments": …}`. The gate validates the arguments against the tool's input schema, authorizes the call, and forwards it over HTTP, MCP, or the peer's interface, adding the caller token, user context, idempotency key, and trace context. The runner needs no MCP client; a runner whose harness takes tools only from MCP servers may reach the same route as an MCP server (v0.3, below). **Everything else** goes through the same port: telemetry (an OTLP endpoint that the gate forwards to the collector), artifacts (§6.5), and checkpoints (§6.1). A conforming runner sends its remote calls through the gate. Pod-level policy and destination authentication govern direct reachability (§7.1). |
| Invocation modes | Sync and async (§6.2), both served by the gate for every runner. Streaming (`text/event-stream`, §6.8): text deltas with the runner's `streaming` capability, otherwise only the final event. |
| Isolation | Requests are independent. A runner keeps no conversation, memory, files, or caches with user data from one request to the next (session history comes from the gate with each request), and concurrent requests in one Pod cannot see each other's data (for example, a separate scratch directory per request, removed afterwards). Immutable configuration, compiled schemas, tool definitions, and connection pools may be cached; execution context, execution token, history, user context, and reasoning state live per request, never in global mutable state. Concurrent executions share one process. A runner may declare concurrency of 1 when it provides sequential isolation only. Every runner must clear request-specific state between requests. Contract tests exercise sequential reuse, cancellation, and concurrent requests where supported. |
| Health | The runner serves `GET /health/live` and `GET /health/ready` on loopback. The kubelet cannot reach a loopback-only port, so the runner container's liveness probe targets a health path of the gate that forwards to the runner's `/health/live`, with thresholds that tolerate a gate restart, and a hung runner is restarted. The gate's readiness includes the runner's `/health/ready`, so the Pod takes traffic only when both are ready. Readiness fails on invalid configuration or missing required capabilities, not on peer health. |
| Capabilities | The runner serves its descriptor at `GET /v1/capabilities` (contract version, harness, capabilities). Required of every runner: synchronous invocation, health endpoints, stopping on cancel or deadline, trace propagation, isolation, outbound calls only through the gate, graceful shutdown. Optional: streaming, history (needed for session-enabled interfaces, including session state, §6.8), checkpoints (§6.1, resumed through `POST /v1/executions/resume`), native code execution, skill formats, native tools, provider-specific model features. The built-in runner supports streaming and history. The gate compares the descriptor with what the Agent needs, because only it sees the descriptor; an Agent that needs a capability its runner lacks is not served: its gate stays not ready and reports `UnsupportedCapability` (in `Degraded`, dependency `runner`), never silently degraded. The operator refuses what it can see itself, such as skills with scripts on the built-in runner. |
| Mandatory routes | `GET /health/live`, `GET /health/ready`, `GET /v1/capabilities`, `POST /v1/execute`. Optional: `POST /v1/execute/stream` (streaming), `POST /v1/executions/resume` (checkpoints). |
| Telemetry | OTLP export, by the runner through the gate, using the [OpenTelemetry GenAI semantic conventions](https://opentelemetry.io/docs/specs/semconv/gen-ai/) (`invoke_agent`, `execute_tool`, model call spans and `gen_ai.*` attributes). CrewKube adds attributes only under its own namespace. |

**Tool route over MCP (v0.3).** Some harnesses take tools only from MCP servers (coding agents run headless, for example) and cannot register function tools, so they cannot use the HTTP tool route. For them the gate offers the same route as an MCP server at `/internal/mcp` on its loopback port (Streamable HTTP; MCP 2026-07-28, which is stateless, and 2025-11-25 for older clients). It is the same route in a second protocol, not a second way out, and using it is the runner's choice, with no capability to declare:

- **Same tools.** `tools/list` returns exactly the definitions of `GET /internal/tools`, including gate-served tools (`tools_search` and `tools_call` with `toolSearch`, memory and knowledge tools). `tools/call` is `POST /internal/tools/{name}/invoke`: the same argument validation, authorization, budget, approval, guardrails, run timeline, and audit.
- **Same token.** Every request carries the run's execution token as `Authorization: Bearer`; without a live token the gate answers `401`. A runner therefore connects once per execution, with that execution's token, never with one connection for all runs. The gate assigns no MCP session ID.
- **Tools only.** The gate declares only the `tools` capability, without `listChanged` (a runner reads the list when it connects, as it reads `GET /internal/tools`; a changed server schema is handled by the gate as in §3), and offers no resources, prompts, sampling, or elicitation, so nothing beyond the declared tools becomes reachable.
- **Results.** A result that is a JSON object is returned as `structuredContent`; every result is also returned as JSON text. What the model should see and adapt to (invalid arguments, a rejected or timed-out approval, a failed target) is a result with `isError: true` carrying the same problem as the HTTP route. An undeclared tool is a protocol error.
- **Waiting and cancelling.** A call can stay open until the run's deadline (tool approval, v0.4), so a runner sets its MCP client's request timeout to the remaining deadline. A cancel notification or a closed connection cancels the call like a closed HTTP request.

It serves only the runner. The MCP adapter below serves callers on the Service port (v0.5); the two share the protocol and nothing else.

**A2A and MCP.** [A2A](https://a2a-protocol.org/) was considered as the native invocation protocol. It brings asynchronous tasks and streaming but requires every caller, including ordinary microservices and workflow engines, to speak JSON-RPC task semantics. The native contract stays plain HTTP and JSON. Adapters in the gate (v0.5) expose every interface over A2A and as an MCP tool, regardless of the runner. They map onto the same contract: the same caller authorization, the run ID as the A2A task ID, the A2A context ID as the session ID (§6.8), and cancellation passed through.

![HTTP, MCP, and A2A clients share one canonical contract through the gate](../docs/assets/diagrams/protocol-adapters.svg)

![Model calls go through the gate: the runner sends the execution token, the gate checks it and forwards the call to the model gateway with its own token](../docs/assets/diagrams/model-invocation.svg)

![One tool route for every target: a generic tool adapter in the runner, argument validation and authorization in the gate](../docs/assets/diagrams/tool-adapter.svg)

### 4.3 Conformance

The contract is specified before more runners are built: protocol first, then conformance tests, then a second runner. From contract `0.3` the gate also accepts runners one minor version older, so a custom runner keeps working across a CrewKube release; what a minor version adds, a runner declares as a capability (0002 §6, §14.2 D2). Contract tests check a runner image against the contract: the mandatory routes, sync invocation, cancellation, isolation (including no per-request state in global variables), graceful shutdown, outbound calls only through the gate and always with the execution token (over HTTP or, from v0.3, over MCP), capability descriptor accuracy. They are written with the built-in runner and run in its CI from v0.2, so the contract is tested before anyone else implements it. The built-in runner (§5) is the reference implementation of the contract; a runner in another language passing the tests shows that the contract does not depend on Go. A custom runner is documented as supported once a runner outside CrewKube passes them (v0.3). That runner is a Pydantic AI runner in Python, kept in this repository under `runners/pydantic-ai/` and published as `ghcr.io/crewkube/runner-pydantic-ai`: a contract proof and an example for runner authors, not a CrewKube component, so the Go rule (§14.1 #1) does not apply to it (§14.2 D1). Later candidates: LangGraph (exercises checkpoints), CrewAI, the OpenAI Agents SDK, or the Claude Agent SDK (exercises native tools and skills). Custom runners with business logic, in Python or Java, implement the same protocol.

![Runner ecosystem: every runner implements the runtime contract under the gate](../docs/assets/diagrams/runner-ecosystem.svg)

## 5. Runner, models, and skills

**Decision: one built-in runner, an open contract.** CrewKube ships one runner, **nano** (used when the Agent sets no `runner.image`), written in Go without an agent framework, like the operator and the gate: everything CrewKube ships is Go (decided 2026-12-15). It is the default when an Agent has no `runner` section and the only runner supported in v0.1. The gate already does most of what a framework would, so the loop that remains is small and under CrewKube's control: decision prompts and token probabilities, structured output, and the tool loop. It speaks two model protocols: the OpenAI-compatible Chat Completions API, which OpenAI, Azure OpenAI (v1 API), Gemini (OpenAI-compatible endpoint, beta), vLLM, Ollama, and model gateways offer, and Anthropic's own Messages API, because Anthropic's OpenAI-compatible endpoint is not meant for production (§14 #22). So CrewKube is **LLM-agnostic** by default. What each endpoint lacks (structured output, token probabilities) is recorded per provider type.

**Built-in runner stack.** Go, the standard library's HTTP server and client, a JSON Schema library, and OpenTelemetry; one static binary in a distroless image, `ghcr.io/crewkube/runner`, many concurrent runs per container, scaled by replicas. It is a **generic runner**: it builds the agent from the effective configuration (the model pointed at the gate, one tool per declared tool through the gate's tool route, the output type from the interface's output schema, history from canonical turns) and needs no user-written code.

**Output schemas.** The built-in runner sends the output schema to the model as the response format (`json_schema`), names it in the system prompt as well, and, if the output does not parse or validate, asks once for a repair. An output of the shape `{text: string}`, as in the default `ask`, is asked for as plain text and wrapped, which small models handle far more reliably than JSON. The user message is the prompt itself for an input `{prompt: string}`, and the input as JSON otherwise. Providers accept different subsets of JSON Schema for structured output; where a provider refuses a schema, the runner asks for JSON in the prompt instead and relies on validation. The gate validates against full JSON Schema 2020-12 and stays authoritative.

![Generic and custom runners: the built-in runner needs only YAML; a custom runner adds an adapter and its own code](../docs/assets/diagrams/generic-custom-runner.svg)

The runtime contract stays open, so CrewKube is harness-agnostic by construction: **supporting another harness takes one adapter**, packaged with the harness as a runner image. The adapter maps the effective configuration into the harness and serves the runner protocol on loopback; the Agent API and its callers do not change. A team can run such a custom runner image, for example to deploy an existing agent built with another library, or a coding agent such as the Claude Agent SDK. Custom runners are an advanced path: they are documented as supported once a second runner passes the runtime contract tests (§4.3). The `Agent` API stays independent of any agent library; no field exposes library-specific concepts.

The **runner** owns the agent loop and the model call; there is no separate model adapter. The built-in runner implements the same runtime contract as any custom runner, so it can change or be replaced without any change to the Agent API or to callers. `model` settings pass through to it; the call itself goes through the gate. A runner that constrains model providers declares that in its capability descriptor. Runner-specific configuration stays inside `runner`, and the runner reports unsupported features through readiness and diagnostics. Portability across models is a tested property, not an assumption.

CrewKube sits one level above agent frameworks. Choosing Pydantic AI, LangGraph, or CrewAI for an agent is an implementation detail, like choosing Spring Boot or Quarkus for a microservice; callers see the same contract.

![CrewKube sits one level above agent frameworks](../docs/assets/diagrams/framework-layers.svg)

**Scope of nano.** Nano is written without any agent framework. The gate already handles authentication, schemas, budgets, tool calls, sessions, memory, knowledge, guardrails, and telemetry, so the remaining agent loop is small: build the prompt, call the model through the gate, run the requested tools through the tool route until the model answers or a limit is reached, and parse and validate the output. Nano is a small static binary with a fast cold start, which suits `OnDemand` agents, and it controls decision prompts and token probabilities directly instead of through a library's options. Its scope is fixed, so it stays minimal:

| Nano does | Nano never does (use a custom runner) |
|---|---|
| Two model protocols: the OpenAI-compatible Chat Completions API (OpenAI, Azure OpenAI, Gemini, vLLM, Ollama, model gateways) and the Anthropic Messages API; other providers through a gateway | Other native provider APIs |
| JSON Schema output, with one repair attempt for invalid output | Planning, reflection, or sub-agents inside the runner |
| A tool loop through the gate, bounded by the run's limits | Local in-process tools or code execution |
| Decision interfaces, with token probabilities | Checkpoints and resume |
| Session history and state from the gate; skills through `load_skill` | Its own memory or retrieval |

**Runner sequence.** v0.1 ships nano as the only built-in runner, and nano stays the default. Custom runners are supported from v0.3 (§4.3); the Pydantic AI runner of v0.3 proves the contract and shows runner authors how to write one. Making it a supported second built-in runner, for agents that need native provider APIs or local Python tools, is an extension candidate (§10).

**One runner per agent.** The runner is chosen per Agent, so one application or Flow can mix them: a coding agent on a heavyweight harness, a triage agent on the built-in runner, and a decision agent on the built-in runner with a small local model.

**Small and local models.** The built-in runner talks to any OpenAI-compatible endpoint, so a model served inside the cluster works exactly like a hosted one:

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: local
spec:
  type: openai-compatible
  url: http://ollama.models.svc:11434/v1
---
# in the Agent
model:
  provider: local
  name: qwen3:4b
```

The gate sends model requests to the in-cluster server and counts them; a provider without a key needs no model gateway. Data locality also depends on where that endpoint, configured tools, and telemetry send data. Small models (roughly 1 to 8 billion parameters) fit decision interfaces (§3) and short extractions; long tool loops and multi-step reasoning need larger ones. Serving the model is the platform's job: CrewKube connects to Ollama, vLLM, or a model gateway, and deploys no models itself (§11).

**Model providers.** An Agent never holds a model endpoint or key. It names a `ModelProvider` of its namespace: one connection to a model service, with its type, URL, and credential.

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: anthropic
  namespace: support
spec:
  type: anthropic              # anthropic, openai, gemini, azure-openai, or openai-compatible
  credentialRef:               # a Secret in the same namespace
    name: anthropic-key
    key: api-key
  access:                      # optional; default: every Agent in the namespace
    - agentSelector:
        matchLabels:
          app: support
  models:                      # optional settings per model name (v0.3)
    - name: claude-sonnet-5-5
      maxOutputTokens: 8192
---
# in the Agent
spec:
  model:
    provider: anthropic        # the ModelProvider's name
    name: claude-sonnet-5-5
```

`type` sets the default URL and the header that carries the key: `Authorization: Bearer` for OpenAI and OpenAI-compatible servers, `x-api-key` for Anthropic, `x-goog-api-key` for Gemini, `api-key` for Azure OpenAI. `url` overrides the URL, for a model served in the cluster or an existing gateway. `ModelProvider` is its own kind (§10): it has its own owner (whoever holds the key), its own lifecycle (adding a provider or rotating a key touches no Agent), and its own permission boundary. There is no cluster-scoped variant; keys stay in the tenant's namespace.

**Settings per model (v0.3).** `models[]` holds settings for one model name of the provider: `temperature` and `maxOutputTokens`. The runner sends them with every request for that model; a model not listed gets the provider's own defaults. They belong to the provider, not the Agent, because they depend on the model: a decision interface needs a low temperature, but some models accept only their default, and output limits differ per model. An Agent's limits still cap them: `maxOutputTokens` never exceeds what the run's `maxTokens` leaves. This replaces nano's fixed cap of 4,096 output tokens for the Anthropic API (§14.2 D10).

**The model gateway.** For every namespace with a `ModelProvider` that has a credential or a URL outside the cluster, the operator generates a minimal **model gateway**: a Deployment with two replicas, a Service, a ServiceAccount, a Role that can only read Agents and ModelProviders (to check which Agents a provider admits), and NetworkPolicies. The keys are mounted into the gateway as a projected Secret volume, so it holds no permission on Secrets. It is the gate's binary in gateway mode, and it does four things:

1. **Authenticates the gate.** It accepts only a ServiceAccount token with the audience `crewkube.com/<namespace>/model-gateway` from an Agent that the provider's `access` admits, so no other Pod can spend the keys.
2. **Swaps the key.** It removes the incoming `Authorization` header and sets the provider key.
3. **Forwards unchanged.** It sends the request to the provider's URL and streams the response back. It does not read or translate bodies.
4. **Reports** requests, statuses, and latency per agent and provider.

A `ModelProvider` with an in-cluster URL and no credential, such as Ollama in the cluster, needs no gateway: the gate calls it directly.

![Model gateway: each agent's gate calls the namespace's model gateway, which checks the agent, adds the provider key, and is the only workload that leaves the cluster](../docs/assets/diagrams/model-gateway.svg)

**The gate and the gateway split the work.** The gate decides whether a run may make the call: budget, deadline, allowed model, counting, telemetry for the run. The gateway adds what one Pod cannot: provider keys leave every agent Pod and live in one place per namespace, and the gateway is the only workload with internet egress (§7.1). Agent Pods never reach the internet.

**Advanced gateways.** The minimal gateway has no shared quotas, model aliases, fallback between providers, translation between APIs, or cost reporting, and it cannot sign requests (Bedrock) or refresh OAuth tokens (Vertex AI). For those, run an existing gateway and point a `ModelProvider` of type `openai-compatible` at it: the minimal gateway then adds only that gateway's key, and the gate calls it directly if it needs none. CrewKube names no gateway product. A gateway qualifies if it meets the **gateway contract**, checked by integration tests against each gateway the documentation shows:

| Expectation | Why |
|---|---|
| The OpenAI-compatible Chat Completions API | The one protocol every runner, including nano, can rely on |
| `429` with `Retry-After` when a quota is exhausted, and the remaining deadline (`Crewkube-Budget: duration=…`) honoured | The gate backs off correctly and never waits past the run's deadline |
| The model that actually answered, in every response | The gate records it, separate from the requested alias |
| Token probabilities passed through when requested | Decision confidence (§3) |
| Optional: accepts the gate's ServiceAccount token and the `Crewkube-*` headers | Quotas, cost, and logs per agent without a key per agent |
| Optional: the cost of each response, in the response header `Crewkube-Cost` (a decimal amount in the cluster's currency) | Exact cost budgets (v0.4) |

**Rules for every model call.**

- **Agent identity.** The gate sends its ServiceAccount token and the headers `Crewkube-Agent`, `Crewkube-Run-Id`, and `traceparent`, and the remaining deadline as `Crewkube-Budget: duration=<ms>ms`.
- **Served model (v0.2).** The gate records the model that answered (the `model` of each JSON answer) in the run record (`servedModel` in the audit line next to the requested `model`, and in a stored run's status) and telemetry (`gen_ai.request.model` and `gen_ai.response.model` on the gate's span, and `crewkube_gate_model_answers_total` by requested and served model). An alias in an advanced gateway keeps Agents unchanged when models switch, but evaluation results and decision confidence depend on the served model, so a change is visible in metrics, not silent.
- **One retry owner.** An advanced gateway owns provider retries and fallback; the minimal gateway retries nothing. The gate passes the remaining deadline and retries only on `429` with `Retry-After` while time remains, so one failure never multiplies into retries at two layers.
- **Decisions.** `minConfidence` against an `openai-compatible` provider needs the declared capability `capabilities: [tokenProbabilities]` on the `ModelProvider`; otherwise it is refused with `ConfidenceUnsupported`.
- **No shared answers across users.** A semantic cache in an advanced gateway can return an answer produced for another user. For runs with a user context, the gate sends `Cache-Control: no-store`; the documentation warns against semantic caching for such agents.
- **Cost (v0.4).** Where a gateway reports the cost of a response, cost budgets use it instead of an estimate.

**Local tools.** The built-in runner has none; trusted local tools exist only in custom runners, as code in the runner's own image. HTTP and MCP tools stay language-neutral. Local tools run inside the runner, so the gate neither sees nor counts them: they are outside `maxToolCalls` and the gate's audit, and appear only in the runner's spans. Anything that needs enforcement or audit belongs behind the tool route.

### Skills

A skill is a folder with a `SKILL.md` (name, description, instructions) and optional reference files or scripts, in the [Agent Skills format](https://agentskills.io/specification). Skills describe the task, not the harness, and each runner declares the skill formats and capabilities it supports.

**`Skill` resource: the Skill is the skill.** A `Skill` holds the skill itself, so one YAML file defines it; it is not a pointer to files kept elsewhere. It qualifies as its own kind under §10: it often has its own owner (a platform or expert team), its own versioning, its own RBAC (who may publish versus use skills), and reuse across agents.

| Source | Fits | Version |
|---|---|---|
| Inline: `description`, `instructions`, and text `files` in the spec | Small skills, written next to the agents; at most 256 KiB in total, because Kubernetes objects must stay small | v0.1 |
| `source.oci`: an Agent Skills folder packaged as an OCI artifact, pinned by digest | Larger or shared skills, binary files, scripts | v0.2 |

The inline fields map one to one onto the Agent Skills format: `metadata.name` is the skill name, `description` the frontmatter description, `instructions` the body of `SKILL.md`, and `files` the reference files. An inline text skill can round-trip between a Skill resource and a folder within the supported inline format. An OCI source must name a digest, not a tag, so a skill changes only when its Skill changes; the reconciler reads `SKILL.md` from the artifact.

**What the Skill adds over plain files.**

- **Validated during reconciliation.** The reconciler checks the name, description, size, and format, and publishes the description, the file list, whether the skill contains scripts, a content digest, the number of Agents using it, and a `Ready` condition. `kubectl get skills` shows name, description, source, users, and readiness.
- **Checked against its Agents.** `requires.tools` names tools the skill relies on. An Agent that uses the skill without declaring them is not rolled out; its status names the skill and the missing tool (`ResolvedRefs=False`, reason `SkillToolMissing`). A skill never grants tool access by itself.
- **Scripts are explicit.** An Agent whose runner cannot execute code is not rolled out with a skill that contains scripts, unless the Agent opts in with `ignoreScripts: true` on that skill reference; the runner then loads only instructions and files. Nothing is dropped silently.
- **Pinned.** The content digest is part of the Agent revision (§8), and every run records it. Changing a Skill rolls out exactly the agents that use it.

An Agent lists skills by name in `spec.skills`; Skills and Agents are in the same namespace.

**Delivery.** The operator mounts each referenced skill read-only into the runner container. The runner's adapter places it where its harness expects skills: the built-in runner exposes the skills' names and descriptions in the prompt and offers a `load_skill` tool that returns `SKILL.md` and its reference files on demand; a Claude-based runner places them under `.claude/skills/`.

**Instructions only in the built-in runner.** Running a skill's scripts needs code execution, which the built-in runner does not have. It loads instructions and reference files; a skill with scripts needs `ignoreScripts: true` on the Agent's skill reference (see above), so nothing is dropped silently. Custom runners with code execution may run scripts and declare that in their capability descriptor.

**Rules.** A skill can refer to tools, but tool access comes only from declared tools and runtime authorization. The operator delivers inline skills through a ConfigMap it generates and owns; users never write one. OCI skills use the Agent Skills OCI format (draft artifact type `application/vnd.agentskills.skill.v1`, one tar+gzip layer holding the skill folder; a plain tar+gzip layer with `SKILL.md` at its root is accepted too). The reconciler pulls the artifact by digest to validate it (at most 10 MiB) and reads `SKILL.md`. Pods receive it from an init container, the gate image in fetch mode, which verifies the digest and writes it into a volume that the runner mounts read-only; Kubernetes image volumes (stable from 1.36) may replace the init container later. A private registry needs `source.oci.pullSecretRef`, a Secret of type `kubernetes.io/dockerconfigjson` whose `crewkube.com/usable-by` names the Skill (`skill/<name>`). Agent Pods have no internet egress, so the registry must run inside the cluster (a Service name such as `registry.skills.svc:5000`, often a pull-through mirror of an outside registry) until the egress gateway (v0.4); a Skill that names an outside registry reports `EgressGatewayRequired`. `source.oci.plainHTTP` allows a registry without TLS. The Skill reports `PullFailed` (retried every minute), `InvalidSkill`, `SecretNotFound`, or `SecretNotUsable`; an Agent waits with `SkillNotReady` until its OCI skills are ready.

## 6. Runs and execution

Stateless compute is the default and stays so. Stateless compute must not mean disposable execution state: if a Pod dies mid-request, the caller must be able to find out what happened instead of retrying blindly into duplicate side effects.

### 6.1 Runs

Every invocation is a **run**. The gate assigns a run ID and returns it in the `Crewkube-Run-Id` header, in sync and async responses alike, and in every span. A run has:

- a run ID, the caller, the interface and version, and the agent revision that serves it (§8);
- a status: `Accepted`, `Running`, `AwaitingApproval` (v0.4, §3 Tools), `Succeeded`, `Failed`, `Cancelled`, `Interrupted`;
- a deadline, the user context (a stored async run keeps issuer and username, because the replica that runs it passes them to its tools; it is user data like the input), and the budget used;
- a **timeline**: what happened, in order and with times: status changes, tool calls (target, idempotency key, status, duration; never payloads), approvals, and the run IDs of peer calls;
- for async runs: the input, output, and artifact references, kept for the retention time.

**Sync runs are not stored**; they exist in the response and in telemetry, so the hot path writes nothing. **Async runs are stored** in the run store.

**Run events (v0.3).** `GET /v1/runs/{id}` returns the timeline of an async run. `GET /v1/runs/{id}/events` with `Accept: text/event-stream` streams it as it grows: one event per timeline entry, then a final event with the status and output; `Last-Event-ID` resumes after a dropped connection. Any replica serves the stream by watching the run in the run store, so it needs nothing from the runner. The gate appends timeline entries to the stored run at most once per second, so a run with many tool calls costs a few more store writes. Model calls and text deltas are not in the timeline; streaming text belongs to sessions (§6.8). A sync run's timeline exists only in its trace.

**What is guaranteed.** CrewKube makes an interrupted run visible: when the runner, the gate, or the Pod dies, the run ends as `Interrupted` with the tool calls made so far, never silently lost. The gate marks its own runs when the runner connection breaks or when it restarts; the operator marks runs of Pods that are gone (in a PostgreSQL run store, the other gates do, by a Pod beat). CrewKube does not resume an interrupted run by itself, because the model's next step is not reproducible. A runner that declares the `checkpoints` capability (for example LangGraph) writes checkpoints through the gate into a PostgreSQL run store, and the caller can resume an interrupted run with `POST /v1/runs/{id}:resume`, which the gate passes to the runner's `POST /v1/executions/resume` (v0.4); otherwise the caller decides, using the tool-call records. Durable, replayable execution belongs to an external engine (Temporal, Dapr Workflow, Argo).

**Execution durability is not conversation memory.** Runs record what happened in one execution. The conversation across executions is a session (§6.8); each turn of a session is a run.

### 6.2 Invocation modes

| Mode | Example | How | Version |
|---|---|---|---|
| Synchronous | Classify a document | `POST /v1/interfaces/{name}/{version}`; the response carries the output. | v0.1 |
| Asynchronous | Analyze a repository | Same route with `Prefer: respond-async`. The gate stores the run and answers `202 Accepted` with `{"runId": "…", "status": "Accepted"}` and a `Location: /v1/runs/{id}`. Status and output with `GET /v1/runs/{id}`; cancel with `POST /v1/runs/{id}:cancel`. | v0.2 |
| Event-driven | Investigate an alert | An async call from an event source (§6.3). | v0.3 |
| Streaming | Interactive assistant | `Accept: text/event-stream`; text deltas, then the validated output (§6.8). Deltas need the runner's `streaming` capability. | v0.3 |
| Run events | Show the progress of a long run | `GET /v1/runs/{id}/events` with `Accept: text/event-stream`: the run's timeline as it grows, then the result (§6.1). | v0.3 |

![Synchronous versus asynchronous invocation through the gate](../docs/assets/diagrams/invocation.svg)

**Idempotency.** An async call with `Idempotency-Key` returns the existing run when the same caller already sent that key for that interface within the retention time. Sync calls are not deduplicated (nothing is stored); callers needing deduplication use async.

**Queue.** An accepted async run is written to the run store as `Accepted` before the `202` is sent. Any replica with free concurrency claims the oldest one with a conditional update (the run's phase is mirrored in a label, so replicas find queued runs with a metadata-only list), so the queue is shared by all replicas: new replicas drain it, and a run that has not started is never lost or `Interrupted` when a Pod dies; it simply waits. The queue is bounded per agent (`RateLimited` when full).

**Run store.** Async runs need storage shared by all replicas, because a status request can reach any of them. The default store keeps each async run as one `AgentRun` object, its input and output included, in the object's status. The gate's only Kubernetes API access is this store: a Role in its own namespace with `create`, `get`, `list`, `watch`, `update`, and `patch` on `agentruns` and `agentruns/status`, used through a projected API token mounted into the gate container only. It has no access to Secrets or any other resource, apart from `create` on `tokenreviews` for the token verification fallback (§7.2, from v0.1) and `create` on `events` for its `Degraded` reports (§8, from v0.2). Run payloads are user data, and whoever may read `agentruns` sees them, so read access is granted like read access to Secrets and is not part of the `crewkube-author` role. Each gate using this store can read and mutate AgentRun objects across its namespace. HTTP owner checks govern caller access and do not narrow Kubernetes RBAC. Initial limits, configurable downward: 256 KiB of input and output per run, 100 queued or running runs per agent, 1,000 stored runs per namespace, retention 7 days; each run costs about four API writes (create, claim, finish, delete). That suits low volume and needs no database. A PostgreSQL store for high volume and checkpoints follows in v0.4: a `StateStore` of type `postgresql` serving `runs` (§6.8) moves the namespace's new runs there; runs already stored as `AgentRun` objects are served from them until their retention ends. The store is chosen per namespace, not per agent.

### 6.3 Event-driven invocation

![Event sources reach agents through existing event systems as CloudEvents over HTTP](../docs/assets/diagrams/event-driven-agents.svg)

CrewKube builds no message broker. Event systems already deliver events over HTTP: Knative Eventing, Argo Events, and KEDA-scaled consumers post [CloudEvents](https://cloudevents.io/) to an interface with `Prefer: respond-async`. The gate accepts CloudEvents in binary mode, maps the event data to the input, and deduplicates on the CloudEvent (`source`, `id`) pair within the authenticated caller, interface version, and async retention window. A retry in that scope returns the existing run. [CloudEvents identity](https://github.com/cloudevents/spec/blob/main/cloudevents/spec.md#id) `202 Accepted` is the acknowledgement; retries and dead-letter handling stay with the event system. Documented recipes cover Kafka (through Knative or Argo Events), Alertmanager, and GitHub webhooks. Event sources on `AgentTrigger` are a candidate once these recipes show repeated boilerplate (§10).

**Sender identity (v0.3).** An event system calls an agent like any other caller: with a Kubernetes ServiceAccount token whose audience is `crewkube.com/<namespace>`, admitted by an `allowedCallers` entry. Knative Eventing does this with its OIDC sender identity (the `authentication-oidc` feature): the source or broker presents a token of its own ServiceAccount, with the audience set on the sink. Argo Events sensors send a projected ServiceAccount token from a mounted file in the `Authorization` header. No other authentication is added (§14.2 D6). The exact Knative and Argo Events settings are verified and documented in v0.3 step 11.

**Schedules (`AgentTrigger`, v0.3).** An `AgentTrigger` calls one interface of one Agent on a cron schedule ([0003 §5](0003-resource-kinds.md#5-agenttrigger-v03)). The operator generates a ServiceAccount and a CronJob; each Job runs the gate image in call mode with a projected token for the namespace audience, calls asynchronously with the idempotency key `<trigger uid>/<scheduled time>` (a retried Job returns the same run), follows the run to its end, and exits with its outcome. `overlap: Skip` (default) skips a scheduled time while the previous run is going. The input is literal JSON or `"${expr}"` CEL values over `trigger.name` and `trigger.scheduledTime`, as in Flows (§3). The destination admits it with an `allowedCallers` entry `trigger: <name>`; a trigger sends no user context. The kind is not named `Trigger` because Knative Eventing's `Trigger` would collide.

### 6.4 Execution budgets

Per-agent limits do not bound a call tree: with only two levels and three peer calls per agent, one request becomes 13 agent executions, and every further level multiplies that again. Budgets therefore apply to the whole distributed execution.

![One request fans out into 13 agent executions](../docs/assets/diagrams/cascading-agent-calls.svg)

```yaml
limits:
  budget:
    maxDuration: 120s
    maxDelegationDepth: 3
    maxAgentInvocations: 20
    maxToolCalls: 50
    maxModelCalls: 30
    maxTokens: 100000
```

**Carved out, not copied.** The `Crewkube-Budget` header carries the remaining budget. Before a call to a peer agent, the caller's gate reserves an allotment from its own remaining budget (by default an equal share: what remains divided by the number of its child calls in flight plus one, so the caller retains a share, subject to rounding and the remaining budget; a tool can declare a fixed share instead, `budgetShare: 25` for 25 percent of what remains) and sends that allotment as the child's budget, together with the remaining time as `duration` and one level less of `depth`. Calls to services and ToolProviders reserve nothing: each counts as one tool call. The child's gate reports its usage on every response, errors included, in `Crewkube-Budget-Used`, a structured-field dictionary such as `modelCalls=3, tokens=5120, toolCalls=4, agentInvocations=1` (the caller measures duration itself); the parent gate clamps it to the allotment and refunds the rest. Only gates send it, so runners and services need nothing. Without the header (a timeout, cancellation, or a lost response), the reservation remains charged to the parent for the rest of the run. A child that under-reports can let its parent spend a little more than the root budget; where that matters, a service mesh with mTLS authenticates the peer. Retries need their own reservation. Parallel calls each reserve before starting, so the sum over the whole tree never exceeds the root budget, without a central counter. A receiving agent applies the smaller of the incoming budget and its own `limits.budget`.

**Enforcement.** The gate counts model calls and tokens (it forwards the model calls), tool and agent calls (it forwards them; local tools are not counted, §5), depth (it increments it), and time (it enforces the deadline). Exceeding a limit fails the run with `BudgetExceeded`; a peer that answers `BudgetExceeded` fails its caller's run the same way, so the whole call tree stops, as with `CallCycle`. Cost limits come in v0.4 with model prices on the `ModelProvider` (`spec.models[].pricing`) and are estimates where the provider does not report exact cost. Cost is one more dimension of the budget (`maxCost`, `cost=` in both budget headers, a decimal amount counted in millionths); the gate checks it before each model call and charges each answer afterwards, so the last answer may overdraw it.

**No cycles.** Each gate appends its agent (`namespace/name`) to `Crewkube-Call-Chain`, a comma-separated list, before a peer call. A gate refuses an incoming call with `CallCycle` when its own agent is already in the chain, so A → B → A fails at once instead of running until the depth budget is used up. An agent that needs the same work several times uses a Flow `forEach`. A cycle through a service that drops the header is still bounded by the depth budget.

### 6.5 State and memory

Agents remember on four layers. Each has one owner, one writer, and one place, and the runner keeps none of them from one request to the next (§4.2).

| Memory | Lifetime | Holds | Where it lives | Scope set by | From |
|---|---|---|---|---|---|
| **Working memory** (short-term) | One run | Prompt, model messages, tool calls and results, reasoning | The runner, in memory, while the run lasts; checkpoints with the runner's `checkpoints` capability (§6.1) | The run | v0.1 |
| **Session memory** | One conversation, until its `ttl` | Each turn's validated input and output, and an optional session state | The session store, managed by the gate (§6.8) | The gate: the session owner | v0.3 |
| **Long-term memory** | Across conversations, until its retention ends | Records about a user or a caller: facts, preferences, episodes, saved by the agent | An `AgentMemory`, its records in the memory store, reached only through the gate (§6.9) | The gate: the memory partition | v0.4 |
| **Knowledge** | Until its editors change it | Curated facts that are the same for every user: domain rules, product data, a glossary; written by people or a sync job, read-only for agents | An `AgentKnowledge`, its records in the memory store, reached only through the gate (§6.10) | One shared partition per knowledge | v0.4 |

**One rule for all four: the gate sets the scope, never the model.** The runner receives session memory with the request and reaches long-term memory only through tools served by the gate; neither takes a user, owner, or namespace as an argument. The gate derives the scope from the authenticated caller and the trusted user context (§7.3), so a prompt injection can reach at most the memory of the user the run already acts for. Knowledge has no per-user scope, so agents can only read it: no run can change what other users' runs are told.

Related state that is not memory:

| Category | Example | Where it lives |
|---|---|---|
| Execution state | Run status, tool-call records, checkpoints | The run store (§6.2); CrewKube's responsibility. |
| Documents | Manuals, wikis, large document collections | A search or retrieval service behind a tool (§4); Skills (§5) for instructions and small reference files. CrewKube parses and indexes no documents. |
| Artifacts | Reports, files, generated code | Object storage, passed by reference (v0.5). |

**Artifacts by reference.** Large data is never embedded in the JSON body (format in §14.4 P1–P3). An interface schema marks a field as an artifact reference (a URI to S3-compatible object storage configured per namespace); the runner reads and writes exactly the referenced objects through the gate's internal endpoint, and the gate uses its own storage credentials, so the runner needs no egress to the storage. Callers may receive presigned URLs for results. No PVC is provisioned per agent.

### 6.6 Backpressure and provider limits

Scaling out can make a provider overload worse: 20 replicas with 10 concurrent requests each are 200 simultaneous model conversations. The gate therefore bounds work instead of accepting everything:

| Mechanism | Behavior |
|---|---|
| Max concurrency | Per replica (`limits.concurrency`; the agent's total is that times the replicas); excess sync calls get `503 Overloaded` with `Retry-After`. |
| Bounded queue | Async runs wait in a bounded queue in the run store, shared by all replicas (§6.2); when full, `429 RateLimited` with `Retry-After`. |
| Model rate limits | On a provider `429` with `Retry-After`, the gate retries after that time, with jitter, while the deadline allows, at most three times (one retry owner, §5); otherwise the runner gets the `429` and fails the run with `ModelUnavailable`. |
| Circuit breaker | Per model endpoint: after three failures in a row (`5xx`, `429` left after retries, no answer), calls fail fast with `ModelUnavailable` and `Retry-After` for a 30-second cool-down instead of piling up; then one probe call decides. The model is reported for `Degraded` when the breaker opens and recovered at the first success. |
| Deadlines and cancellation | Propagated to every child call; work for a cancelled or expired caller stops. |
| Scaling signal | Active runs and queue depth (§9), not CPU. |

Limits across all agents for one provider account belong to a model gateway (§5); the gate only protects its own Pod and honors the gateway's `429`.

### 6.7 Reliability levels and failure behavior

| Level | Behavior | Infrastructure |
|---|---|---|
| Stateless | Synchronous, independent request | None |
| Asynchronous | Stored status and result, visible interruption | The run store (Kubernetes by default) |
| Durable | Checkpoints and recovery | A runner with `checkpoints`, or an external engine |

Async is not automatically durable. Defined behavior:

| Event | Sync run | Async run |
|---|---|---|
| Caller disconnects | Cancelled | Continues; the caller reads the result later |
| Cancel requested | — | Runner connection closed, run `Cancelled` |
| Tool call fails | The runner decides (retry, other tool, or fail with `ToolFailed`) | Same |
| Pod receives SIGTERM | Gate turns unready, stops accepting, lets running calls finish within the grace period | Same; runs not finished in time end `Interrupted` |
| Pod or node dies | Connection error at the caller; outcome unknown | Run ends `Interrupted` with its tool-call records |

The termination grace period is derived from the longest interface deadline, capped by the platform (default 5 minutes). Consequence: **every rollout interrupts async runs that last longer than the cap.** Long runs belong in `Job` mode (§9), where a rollout does not touch running Jobs, or in an external durable engine.

### 6.8 Sessions

Many agents are talked to, not just called: a support assistant, an incident chat, a coding helper. Each turn needs the earlier turns. CrewKube provides **sessions** without giving up stateless runners: the gate keeps the conversation, the runner stays stateless.

![Sessions: the gate loads and appends history in a session store; the runner stays stateless](../docs/assets/diagrams/sessions.svg)

```http
POST /v1/interfaces/chat/v1
Crewkube-Session-Id: s-7f3a9c        # omitted on the first turn; the gate creates the session
If-Match: "4"                         # optional: the turn count the caller expects
Crewkube-User: alice
```

```json
{ "message": "And what about yesterday's incident?" }
```

The response carries `Crewkube-Session-Id` and `ETag: "5"` (the new turn count).

**Enabling.** Sessions are switched on per interface:

```yaml
interfaces:
  - name: chat
    version: v1
    requireUserContext: true
    session:
      ttl: 24h              # since the last turn
      maxTurns: 50          # older turns drop out of the history (sliding window)
      maxHistoryTokens: 20000
      owner: user           # user (default) or caller, for group conversations
      stateSchema:          # optional: state the agent carries between turns, at most 8 KiB
        type: object
        properties:
          ticketId:
            type: string
          step:
            type: integer
```

![One session turn: load and lock, run, validate, append](../docs/assets/diagrams/session-sequence.svg)

**How a turn works.**

1. The gate authenticates the caller and the user context as for any call (§7).
2. It loads the session from the **session store**, checks the owner, and takes the session's turn lock, a lease that expires with the turn's deadline, so a crashed gate cannot block a session forever.
3. It sends the runner the new input plus the history: the earlier turns of this session as `{input, output}` pairs in CrewKube's runner-independent format. The runner maps them into its harness's messages, runs one turn, and keeps nothing afterwards (§4.2 isolation is unchanged). If the interface declares a `stateSchema`, the runner also gets the current session state and returns the new one with its output. The built-in runner maps each turn to a user message holding the input as it holds a new input (the prompt itself for `{prompt}`, otherwise JSON) and a model response holding the output as the model gave it (the text for `{text}` outputs, otherwise JSON). Conversation continuity is not execution checkpointing: a session restores context, never a half-finished run.
4. The gate validates the output and the returned state; a state that fails `stateSchema` fails the turn with `InvalidOutput`. Only a turn that succeeded is appended, with its state, atomically and only if the turn count is still the one it loaded. A failed, cancelled, or interrupted turn leaves the session unchanged.

**Ownership.** The user context decides whose session it is. A session is stored under namespace, agent, interface name and version, owner, and session ID. The owner is fixed when the session is created, by `session.owner`:

- `user` (default): the issuer and username of a user context accepted under §7.3; without one, the caller's identity (agent, flow, or ServiceAccount);
- `caller`: always the caller's identity, even when turns carry a user context. This serves **group conversations**, such as an incident channel where several people talk to one agent: a trusted front end (a chat bot with `assertsUser: true`) owns the session, and each turn carries the user who is speaking. That user reaches tools, peers, and long-term memory, and is recorded with the turn, as usual. Everyone in the conversation sees its history, so the front end decides who joins it.

Every later turn must have the same owner. A mismatch answers `SessionNotFound`, exactly as for an unknown ID, so a guessed or leaked session ID reveals and gives nothing. Session IDs are random 128-bit values. An interface used by people should set `requireUserContext: true`; otherwise a service caller without users owns one shared set of sessions, and keeping its users apart is then the caller's job.

**Concurrency and retries.** One turn per session runs at a time; a second concurrent turn gets `409 SessionBusy`. `If-Match` with the expected turn count makes a retried turn safe: if the first attempt was already appended, the retry gets `412 SessionConflict` instead of appending twice. Async turns (`Prefer: respond-async`) work the same way and are appended when they succeed.

**What the history contains.** Only each turn's validated input and output. Tool calls and tool results are not kept: they are large, and keeping them would let a prompt injection in one tool result steer every later turn. This reduces persistent injection but does not remove it: an output that an injection already influenced stays in the history. Sessions for sensitive operations should be short (`maxTurns`, `ttl`). The history is truncated oldest first to `maxTurns` and `maxHistoryTokens`; summarizing old turns would need an extra model call and is a later option (§10). History tokens count against the turn's budget (§6.4).

**Session state.** An interface may declare `stateSchema`: a small JSON object, at most 8 KiB, that the agent carries from turn to turn, such as the ticket under discussion or the step of a guided procedure. The runner receives it with the history and returns the new state with its output; the gate validates it, stores it with the turn, and omits it from invocation responses. The session API returns it to the owner. This replaces hiding such fields in the output schema. The same injection caveat as for outputs applies. The built-in runner gives the model the state as JSON with the history and, only when `stateSchema` is declared, requests the output as one JSON object `{output, state}` built from both schemas; it validates the object and asks once for a repair before the gate's own check. The runner then returns `output` and `state` separately. It keeps no memory or conversation store of its own: state outside the gate would escape the owner check, TTL, and erasure.

**Session API.** `GET /v1/sessions/{id}` returns the metadata, turns, and state to the owner; `DELETE /v1/sessions/{id}` deletes one session; `DELETE /v1/sessions` deletes all of the caller's (or the asserted user's) sessions at this agent. Erasing one user across all agents of a namespace is a platform task against the store (§14).

**Scope.** A session belongs to one interface version: a new version starts new sessions, because old turns may not match the new schemas. A session survives rollouts, because its history does not depend on the runner or its revision; each turn records its revision. Sessions are never passed on: peer agents called during a turn and Flow steps stay stateless.

**Session store.** Sessions need a store that all replicas share and that handles frequent small writes with expiry, which etcd does not: Redis (or a compatible server) or PostgreSQL, declared per namespace by a `StateStore` that serves `sessions` ([0003 §4](0003-resource-kinds.md#4-statestore-v03)):

```yaml
apiVersion: crewkube.com/v1beta1
kind: StateStore
metadata:
  name: redis
  namespace: support
spec:
  type: redis                   # redis (v0.3) or postgresql (v0.4)
  url: rediss://redis.data.svc:6379
  credentialRef:                # Secret annotated crewkube.com/usable-by: statestore/redis
    name: support-redis
    key: password
  serves: [sessions, memory]    # sessions (v0.3), memory (v0.4), runs (v0.4, postgresql)
```

Each namespace has its own store credential, restricted to its own keys or schema (Redis ACL key prefix `crewkube:<namespace>:`, PostgreSQL schema `crewkube_<namespace>`), mounted into the gate only; a gate can never read another namespace's sessions. The operator checks this before any data lands: a credential that can reach outside its prefix or schema makes the StateStore not ready (`StoreNotIsolated`). At most one StateStore serves each purpose in a namespace; a second one reports `StoreConflict` and the first keeps serving. The operator repeats its checks on every change of the StateStore or its Secret and every 10 minutes, so a credential widened later is noticed. There is no in-memory store for development; one Redis Pod is enough (§14.2 D9). Sessions are not migrated when the store changes. Whoever may change a StateStore decides where users' conversations are stored, so grant that like access to Secrets (§7.4). The PostgreSQL run store (v0.4) follows the same rules. Encryption at rest and backups are the store's job. Without a ready store serving `sessions`, an Agent with a session-enabled interface is not rolled out (`SessionStoreUnavailable`), never silently stateless. Sessions are therefore a level 3 integration (§1). In v0.3 the session store is Redis; PostgreSQL follows together with the run store in v0.4 (§14.2 D3). Without a store, a conversation still works at level 1 if the caller sends the earlier turns in its own input.

**Streaming.** Conversations need visible progress, so streaming arrives with sessions. With `Accept: text/event-stream`, the gate relays the runner's text deltas as `delta` events for display only, then sends one final `output` event with the validated output, or an `error` event, in which case nothing is appended. Callers must treat deltas as provisional: only the final event is typed and validated. Deltas need the runner's `streaming` capability; with a runner without it, the stream carries only the final event, so a caller never has to know the runner (0002 §3.5).

**Beyond the session.** A session ends with its TTL, and nothing is extracted from it automatically. What an agent should remember beyond one conversation, it saves to long-term memory during the turn (§6.9).

### 6.9 Long-term memory

Some agents must remember a user across conversations: a support agent that knows a customer prefers German and has a premium contract, an assistant that knows a developer's repositories. Left to each team behind tools, every team builds its own store, and every memory tool must keep users apart using arguments the model sends, which a prompt injection controls. CrewKube therefore provides long-term memory as a governed resource: the store is shared infrastructure, the gate sets the scope, and retention, guardrails, and erasure are declared, not rebuilt by every team.

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentMemory
metadata:
  name: customer
  namespace: support
spec:
  description: What we know about a customer across conversations.
  partition: user              # user or caller
  search: fulltext             # fulltext or vector (needs an embedding model)
  retention:
    ttl: 180d                  # per record, from when it was written
    maxRecordsPerPartition: 500
  guardrails:                  # applied to every saved record
    - check: secrets
      action: block
    - check: pii
      action: redact
  access:                      # who may use this memory; nobody else can
    - agentSelector:
        matchLabels:
          app: support
      mode: readWrite          # read or readWrite
---
# in the Agent
spec:
  memory:
    - name: customer
      mode: readWrite
```

**Access needs both sides.** The AgentMemory's `access` lists the Agents that may use it and how; the Agent names the memories it uses. The effective mode is the lower of both, so the memory's owner controls who reads and writes it, and an agent gets no memory it did not declare. An Agent naming a memory that does not grant it access is not rolled out (`MemoryAccessDenied`). Only memories in the Agent's namespace can be used.

**Memory as tools.** For every memory an Agent uses, the gate serves built-in tools through the same tool route as every other tool (§4.2), so every runner supports memory without a contract change. Their names start with the memory's name, and their descriptions come from its `description`; a clash with a declared tool stops the rollout.

| Tool | Arguments | Effect |
|---|---|---|
| `<name>_search` | `query`, optional `kind`, `limit` (at most 20) | Returns matching records of the current partition |
| `<name>_save` | `text` (at most 2 KiB), `kind`: `fact`, `preference`, or `episode` | Saves one record; `readWrite` only |
| `<name>_forget` | `id` | Deletes one record of the current partition; `readWrite` only |

**The gate sets the partition.** No tool takes a user, owner, or namespace. The gate determines the partition from the run:

| `partition` | Partition key | Use |
|---|---|---|
| `user` | Namespace, memory, and the issuer and username of the trusted user context. In a run without one, the tools fail; there is no shared fallback. | Memory about people |
| `caller` | Namespace, memory, and the caller's identity (agent, flow, or ServiceAccount). Only in runs without a user context: in a run with one, the tools fail with `MemoryAccessDenied`, so a shared front end such as a group chat bot cannot turn it into memory shared by its users. | Memory about a calling system, such as one tenant's integration |

A prompt injection can therefore read or change only the memory of the user the run already acts for, never another user's. Peer agents called during a run receive the user context unchanged (§7.3), so several agents of an application can share one memory about the same user when it grants all of them access.

A shared partition, one memory for all users, is deliberately not offered (§10): whatever one user's conversation writes into it would reach every other user, which makes it the most effective place for a persistent prompt injection. Facts for all users are curated by people in an `AgentKnowledge` (§6.10), which agents only read.

**Records.** Each record holds its text, kind, creation and expiry time, and its provenance: agent, revision, run ID, and session ID. Provenance makes every record auditable and lets a platform team delete everything a faulty revision wrote. Search results reach the model as data, marked with kind and age, never merged into the instructions.

**Writing.** An agent saves explicitly, by calling the save tool during a turn; its instructions or a skill say what is worth keeping. Every save passes the memory's configured guardrails. Pattern checks can block detected secrets and redact matched personal data. A run with write access can still save misleading content or delete authorized records. Memory tool calls count as tool calls against the run's budget (§6.4). Extracting memories automatically at the end of a session needs an extra model call and comes later (§10).

**Search.** `fulltext` needs no model: PostgreSQL full-text search, or the Redis Query Engine. `vector` uses pgvector or a Redis vector index and an embedding model declared on the AgentMemory (`embedding`: a `ModelProvider` of the namespace and a model). The gate calls it through that provider, like a model call (§5); embedding calls are counted separately from the agent's budget, like guard calls. Search hits return `{id, kind, text, created, score}` on every store; `score` (0–1) is the share of the query's words a record holds in `fulltext`, the cosine similarity mapped to 0–1 in `vector`, and the optional `minScore` drops lower hits (§14.4 P6). The `embedding` of a memory or knowledge that holds records cannot change: the operator counts records into `status.records` and a CEL rule refuses the change; a new embedding needs a new memory, re-embedding comes later (P8). Passing relevant records to the runner before each turn without a tool call (auto-recall) comes later (§10).

**Memory store.** Long-term memory needs search and durability. It uses the namespace's `StateStore` serving `memory` (§6.8): PostgreSQL (first, in v0.4, §14.3 D5), or Redis 8 or later (v0.5, after §14 #19), whose open source edition includes the Query Engine (full-text, vector, tag and numeric filters; formerly Redis Stack). Redis must run with persistence and the `noeviction` policy, because memory is kept for months, not cached; the namespace's credential cannot read the server's configuration (`INFO` and `CONFIG` are administrative), so the docs require it and the StateStore check refuses only a Redis without the Query Engine (`StoreUnsuitable`) or a credential that may not use it (`StoreAccessDenied`); a PostgreSQL store for vector memories needs pgvector (`StoreUnsuitable` on the Agent). Partitioning follows the session store: per-namespace credentials, mounted into the gate only, restricted to the namespace's schema in PostgreSQL, or in Redis by an ACL key prefix with one search index per memory and knowledge. A prefix-limited user cannot search, inspect, change or drop another prefix's index (tested on Redis 8.2), but a missing index answers "no such index" before the ACL check, so index names are random and kept in a hash under the prefix; `FT._LIST` names every index and the `FT.DICT*` dictionaries and `FT.CONFIG` are shared by all, so the documented ACL denies them, the gate keeps its own list of the namespace's memories, and the StateStore check refuses a user that may run them (`StoreNotIsolated`, §14.6 V11). Redis deletes a record when it expires. One StateStore can serve sessions and memory; with PostgreSQL also runs (v0.4). Redis-compatible servers are not supported for memory for now (Valkey's search module differs, §14.4 P10). Without a ready StateStore serving `memory`, an Agent using a memory is not rolled out (`MemoryStoreUnavailable`). Long-term memory is a level 3 integration (§1).

**Retention and erasure.** Records expire after `retention.ttl`; a partition over `maxRecordsPerPartition` drops its oldest records. The optional `maxRecords` bounds the whole memory: a save over it is refused (`MemoryFull`) and drops nothing; an `AgentPolicy` `memory.maxRecords` caps it (P7). Owners see and delete their own records with `GET` and `DELETE /v1/memory/{name}` on any agent that uses the memory, scoped exactly like the tools. Erasing or exporting one user across all memories, sessions, and stored runs of a namespace (data protection requests) is a platform operation: `kubectl crewkube user erase|export` (§14.3 D8). An `AgentPolicy` can cap retention (§7.4).

**Status.** `kubectl get agentmemories` shows partition, search, retention, the Agents using it, and record and partition counts, never contents, and readiness.

### 6.10 Shared knowledge

Many agents need the same facts for every user: a support agent needs the current plans and prices, a triage agent the escalation rules of each team. Instructions get too long for them, a Skill must be redeployed for every change, and a memory written by agents would let one conversation change what everyone else is told. An `AgentKnowledge` holds such facts as records that people or a sync job write and agents only read.

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentKnowledge
metadata:
  name: billing
  namespace: support
spec:
  description: Our plans, prices, and billing rules.
  search: fulltext             # fulltext or vector (needs an embedding model)
  maxRecords: 10000
  guardrails:                  # applied to every written record
    - check: secrets
      action: block
  editors:                     # who may write records; agents never can
    - serviceAccount: billing-knowledge-sync
  access:                      # the Agents that may read it
    - agentSelector:
        matchLabels:
          app: support
---
# in the Agent
spec:
  knowledge:
    - name: billing
```

**Different writers, not different readers.** Long-term memory is what an agent learned about one user; knowledge is what every agent of a team should know. That is why knowledge is its own kind and not a shared partition of `AgentMemory`: its writers are the `editors` (ServiceAccounts of a sync job or an editing tool), never agents, and the right to edit knowledge is granted separately from the right to read memories that hold personal data.

**Reading.** For every knowledge an Agent uses, the gate serves one tool, `<name>_search` (`query`, `limit` at most 20), through the tool route (§4.2), with the knowledge's `description` as tool description. There is no save or forget tool. Results reach the model as data, marked with their source and age, never merged into the instructions. Access needs both sides, as for memory: the knowledge's `access` and the Agent's `knowledge`; otherwise the Agent is not rolled out (`KnowledgeAccessDenied`).

**Writing.** Editors write through the gate of any Agent that uses the knowledge: `PUT` and `DELETE /v1/knowledge/{name}/records/{key}`, and `GET /v1/knowledge/{name}` to list records. A record has a stable `key` chosen by the editor, so a sync job can repeat its import without duplicates, its `text` (at most 8 KiB), and an optional `source` such as a document URL. The gate authenticates the editor like a caller, checks it against `editors` (`Forbidden` otherwise), runs the guardrails, and records provenance: editor, time, and the previous version's digest. A knowledge over `maxRecords` refuses new keys. Records may carry `tags` that the search tool filters by, and `POST /v1/knowledge/{name}/records` (or `kubectl crewkube knowledge import`) imports JSON Lines, one record per line, upserting by key; a malformed line writes nothing (P9). Records do not expire unless `retention.ttl` is set.

**Store and search.** Knowledge uses the StateStore serving `memory` and the same search options as long-term memory (§6.9), with one index per namespace and knowledge. Without a ready store, an Agent using a knowledge is not rolled out (`MemoryStoreUnavailable`).

**Scope.** Knowledge is for curated facts, up to thousands of records. CrewKube does not parse, chunk, or index documents; large document collections stay in a search or retrieval service behind a tool. Agents proposing new facts, held until an editor approves them, come later (§10).

**Status.** `kubectl get agentknowledge` shows search, record count, last update, the Agents using it, and readiness, never contents.


## 7. Security

### 7.1 Who enforces what

A runner is never trusted merely because it declares a security capability: a custom runner could skip a check or call a destination directly. Enforcement therefore sits outside the runner, at three boundaries:

![Enforcement outside the runner: callers reach only the gate, which holds the credentials; the runner has none](../docs/assets/diagrams/enforcement.svg)


| Boundary | Enforced by | What it stops |
|---|---|---|
| Inbound | The CrewKube gate, which owns the Service port; the runner binds to loopback only; an ingress NetworkPolicy admits only the gate's ports: `8080` from anywhere in the cluster, `9090` (metrics) only from the monitoring namespaces set in the Helm chart | Unauthorized callers, false user claims, invalid input, overruns of deadline and budget; a runner that listens on the Pod IP against the contract stays unreachable |
| Credentials | Credentials are mounted into the gate container only; containers in a Pod do not share their filesystems | A runner calling a model, peer, or credentialed tool around the gate: without a token or key, the destination refuses |
| Network | A default-deny egress NetworkPolicy that allows only the cluster DNS and the gate's in-cluster destinations, including the namespace's model gateway; agent Pods never reach the internet. Only the model gateway, which runs no agent code, gets HTTPS to the internet, for providers outside the cluster (§5); optionally an egress gateway outside the Pod (v0.5) | A runner reaching unauthenticated in-cluster destinations or the internet directly. External destinations such as a hosted model API have changing IP addresses, which NetworkPolicy cannot name, so HTTPS is opened only for the gateway |

The gate is the credential boundary, not the network boundary: containers in one Pod share a network namespace, so a NetworkPolicy cannot tell runner traffic from gate traffic. Where unauthenticated destinations or internet egress matter, the platform routes egress through an **egress gateway** outside the Pod (v0.5), which enforces FQDNs and HTTP operations; plain NetworkPolicy works on IP addresses only. From v0.5 the operator generates it per namespace with an outside ToolProvider, like the model gateway: the gate names the ToolProvider, never a URL, and the egress gateway adds the ToolProvider's credential, enforces the allowed hosts, and refuses private, cluster, and metadata addresses after resolving them (§14.6 V2, V3). An existing gateway (Envoy, a service mesh's egress) may replace it later through a small contract.

**Hosted models: secure by default from v0.1.** Agent Pods never get internet egress. A hosted model is reached through the namespace's model gateway (§5), which holds the key and is the only workload opened to HTTPS. Creating a `ModelProvider` with a URL outside the cluster is therefore the visible, reviewable line in Git that lets model traffic leave the cluster, and an `AgentPolicy` can restrict which providers Agents may use (§7.4). Agents that call other external services, such as an MCP server on the internet, wait for the egress gateway (v0.5).

**Trust tiers for runners.**

| Runner | Trust | Isolation |
|---|---|---|
| Built-in runner | Trusted, CrewKube's own image | Restricted Pod |
| Approved custom runner | Trusted image from an allowed registry, verified signature | Restricted Pod, gate enforcement |
| Runner that executes generated code | Untrusted code inside a trusted image | Sandbox runtime class (gVisor, Kata) required |
| Unknown third-party runner | Untrusted | Not supported without a sandbox and the egress gateway |

Ordinary Pods are not sufficient isolation for arbitrary untrusted code. NetworkPolicy applies to the whole Pod, not to one container, so it cannot stop a malicious runner from calling directly what the gate may call. Credentials stop it at authenticated destinations; at destinations without authentication only the egress gateway, or a sandbox with its own network enforcement, does. Hence the trust tiers: trusted and approved runners share a Pod with the gate; untrusted runners need the stronger isolation. In practice, any custom runner of an agent that uses an external model can reach the internet unless an egress gateway (or an in-cluster model gateway as the only allowed destination) is in place; the platform should treat that as the condition for approving custom runners.

![What stops a runner that bypasses the gate: missing credentials, then egress policy or gateway](../docs/assets/diagrams/runner-bypass.svg)

Runner-enforced fields remain only for what only the runner can see, such as `limits.nativeTools`; they are listed as such in the capability descriptor, and the Pod hardening is their backstop.

### 7.2 Controls

| Area | Design |
|---|---|
| Workload identity | Each agent gets its own ServiceAccount, named after the agent. The default token is not automounted. The gate gets short-lived, audience-bound projected tokens: for calling agents and services, and for the API server, to read the issuer keys for caller verification (`/openid/v1/jwks`, readable by every ServiceAccount by default) and, with the default run store, where RBAC limits it to its namespace's `AgentRun` objects (§6.2). |
| Peer authentication | The caller's gate sends a projected ServiceAccount token whose audience is the target's namespace (`crewkube.com/<namespace>`), so any caller, CrewKube or not, needs one token per namespace it calls, not one per agent. Only CrewKube gates accept that audience, and a gate never passes an inbound token on or shows it to the runner, so a called agent cannot replay it. The destination's gate verifies it locally against the cluster's OIDC issuer keys, so no call to the API server is made per request (TokenReview only where the issuer is not reachable), and checks the caller against the interface's `allowedCallers` (`agent`, `agentSelector` for every matching Agent of the namespace, `flow`, `trigger` for an `AgentTrigger` (§6.3), or `serviceAccount`). An unlisted caller is rejected. A tool target provides addressing; it never grants access. mTLS from a service mesh is compatible and can replace transport security, not caller authorization. |
| End-user identity | See "User context" below. |
| Tool authorization | Outside the reasoning loop: the destination authorizes, the gate enforces the declared targets and budget. Nothing the model writes changes either. |
| Sensitive operations | Mandatory human approval through a Flow approval step; tool-level approval required by an `AgentPolicy` (§7.4, v0.4). |
| Native tools | The built-in runner has no file or shell tools. Custom runners built on agents such as Claude Code can read files and run shell commands; for them `limits.nativeTools` is an allowlist, empty by default, which the runner maps into its own permission settings. |
| Pod hardening | Non-root, read-only root filesystem, no privilege escalation, dropped capabilities, read-only skill mounts. Untrusted code (custom runners with code execution) can run under an existing sandbox runtime class such as gVisor or Kata via `workload.runtimeClassName`. |
| Prompt injection | Treat tool and peer outputs as untrusted input. Destination authorization, budgets, and bounded delegation depth limit what an injected instruction can reach; guardrails on tool results (§3, v0.3) lower the chance that one gets through. |
| Guardrails | Input, output, and tool-result checks in the gate (§3): built-in patterns, CEL rules on typed data, and guard agents for model-based checks. They reduce risk; they are not the security boundary. |
| Tenant isolation | Agent authorship is privileged workload creation. Separate tenants by namespace; references across namespaces are denied (the API has none). Per-namespace quotas on agents, active runs, and resources. Shared stores (sessions, long-term memory, PostgreSQL runs) are partitioned per namespace with per-namespace credentials (§6.8, §6.9). |
| Secret references | A Secret is usable only if it says so: its annotation `crewkube.com/usable-by` lists, comma-separated, the objects of its namespace that may use it: ModelProviders (`modelprovider/anthropic`), from v0.2 ToolProviders (`toolprovider/incident-tools`) and Skills pulling from a private registry (`skill/incident-triage`), from v0.3 StateStores (`statestore/redis`), or `*` for all. The operator checks it during reconciliation, so the rule is the same under `kubectl` and GitOps and files apply in any order; a reference without it sets the referencing object's `Ready=False` (`SecretNotUsable`), and Agents using it are not rolled out. Whoever controls the Secret decides, so creating a ModelProvider, ToolProvider, or StateStore is never a way to read a Secret. For direct applies, the admission webhook also checks each reference with a SubjectAccessReview for the requesting user. |
| Calling by hand | `kubectl crewkube call <agent> <interface>/<version> --caller <serviceaccount> -f input.json` (v0.1) requests a short-lived token for a ServiceAccount the user may create tokens for, calls the agent through a port-forward, and prints the output, so people can try an agent without writing a Pod. |
| Tokens | The gate receives audience-bound tokens only through projected volumes; agents get no RBAC to create tokens. The flow engine is the one component that requests tokens (§3): a Role per namespace, kept by the Flow reconciler, allows `create` on `serviceaccounts/token` only for the `resourceNames` of that namespace's Flow ServiceAccounts, so it cannot mint a token for any other identity. |
| Images | Allowed registries and signature verification through existing admission policy tools (Kyverno, Sigstore policy-controller); CrewKube documents policies, it does not reimplement them. |
| SSRF | The gate forwards only to declared targets, the model gateway, and in-cluster model providers, and refuses link-local and cloud metadata addresses even if a target resolves there. |
| Confused deputy | Each call carries the call chain. The destination authorizes the immediate caller (authenticated), applies the user context (delegated identity), and records the original caller; the destination must independently authorize the requested operation on behalf of the asserted user. The call chain supports tracing and audit. |
| Secrets and telemetry | Keep Secret values out of CRs, ConfigMaps, status, and logs. Keep prompts, tool payloads, session history, and usernames out of default telemetry; a username or session ID may appear at most as a hash. |
| Session data | History is user data: owner-checked on every access (§6.8), expired by TTL, deletable through the session API, encrypted at rest by the store. |
| Memory data | Long-term memory is user data: partitioned by the gate (§6.9), guarded on every save, expired by retention, deletable by its owner, encrypted at rest by the store. Contents never appear in status, metrics, or default telemetry. |
| Audit | Every run, its caller, user hash, revision, and tool-call records form the audit trail; async runs keep it in the run store, sync runs in telemetry. Telemetry is often sampled, so the gate also writes one structured audit log line per run (no payloads), which is not sampled. |

### 7.3 User context

A caller often serves many end users. The **user context** tells an agent on whose behalf it is working, so tools can return only that user's data. Without it, an agent would load data with its own broad credentials, and a prompt injection could move one user's data into another user's answer.

```http
POST /v1/interfaces/classify/v1
Authorization: Bearer <caller ServiceAccount token>
Crewkube-User: alice
Crewkube-User-Issuer: https://login.example.com   # optional: which login system issued the username
Crewkube-User-Token: <OIDC token>                 # optional: verified mode
Content-Type: application/json

{"title": "Checkout latency above 2s"}
```

**Trust.** A username alone can be claimed by anyone, so the destination decides whom to believe:

| Level | How it works | Version |
|---|---|---|
| Trusted caller | The caller has authenticated the user and sets `username`. The destination accepts it only from callers marked `assertsUser: true` in `allowedCallers`; from any other caller, a request with a user context is rejected. | v0.2 |
| Verified token | The caller also sends the user's OIDC token. The destination's gate verifies it against the issuers the platform team trusts, configured once per cluster in the Helm chart's values (issuer URL, audience, username claim; §14.2 D4), and `username` is taken from the token. An interface requires this level with `requireVerifiedUser`. Delegated authorization (token exchange to a downstream audience) follows on the same path. | v0.3 |

**Rules.**

- An interface with `requireUserContext: true` rejects calls without a user context.
- The gate passes the user context, unchanged, to every tool call, in the same `Crewkube-User` headers, to peer agents and to HTTP and MCP targets alike. The tool decides what the user may see; the agent never widens access.
- A peer agent applies the same `assertsUser` check to its caller, so trust is granted hop by hop.
- Every call to a `service` target carries a projected ServiceAccount token of the agent whose audience is that Service (`crewkube.com/<namespace>/<service>`), and every call to a ToolProvider without a credential one whose audience is that ToolProvider (`crewkube.com/<namespace>/<toolprovider>`, §3); the operator mounts one per declared target into the gate. A service that verifies it (locally against the cluster's OIDC keys, or with a TokenReview) knows which agent is calling and accepts user-context headers only if it also explicitly trusts that Agent to assert users. Each destination authorizes the operation for the asserted user.
- The user context is never part of the model prompt, so model output cannot change it.
- `username` is unique per `issuer`. `issuer` is optional while only one login system is in use; `Crewkube-User-Issuer` without `Crewkube-User` is `InvalidInput`.
- A verified token needs no `assertsUser`: the gate takes `username` and `issuer` from it, and `Crewkube-User` or `-Issuer`, if also sent, must match (`InvalidInput`); an invalid token is `Unauthenticated`. Agent Pods never reach a login system, so the operator reads each trusted issuer's keys (on start, every 10 minutes, every 30 s while one fails) into the ConfigMap `crewkube-user-issuers` of every namespace with Agents; gates mount it read-only and read it again when it changes. The token goes on only to peer agents, which verify it again; an async run stores the username, not the token, so its peer calls carry none.
- The user context also decides session ownership (§6.8): a user can only continue, read, or delete their own sessions.
- Further fields (groups, tenant, locale) can be added without breaking changes.

### 7.4 Governance: limits, guardrails, policies

Three concepts, kept strictly apart:

| Concept | What it is | Form | Written by |
|---|---|---|---|
| **Limits** | The agent's own quantities: budget (§6.4), concurrency (§6.6), native tools | Section `spec.limits` of the Agent | Agent author |
| **Guardrail** | A content check on data passing through the gate: input, output, tool results (§3) | A type, not a kind: one schema, embedded in the Agent and in `AgentPolicy` | Agent author (optional) or policy admin (required) |
| **AgentPolicy** | Governance: rules that constrain the Agents of its namespace | The namespaced kind `AgentPolicy` | Namespace or platform admin |

A guardrail is a mechanism that runs per request. A policy is a rule set that never runs itself: the operator merges it into each matching Agent's effective configuration. A policy can require guardrails; both use the same guardrail schema. "Policy" means only `AgentPolicy`; the Agent has `limits`.

![Governance: the agent author writes the Agent, the policy admin writes the AgentPolicy; the operator derives revision-specific workload configuration and a separate policy overlay; the gate enforces it on every request and calls guard agents for model-based checks](../docs/assets/diagrams/governance.svg)

**Who checks what.** A policy is evaluated in exactly one place, the operator, and enforced in exactly one place, the gate.

| Component | When | Responsibility | Reads |
|---|---|---|---|
| Operator (Agent reconciler) | When an Agent or a matching AgentPolicy changes | Merges platform defaults, the Agent, and matching AgentPolicies into the effective configuration; refuses Agent changes and suspends Agents that violate a `Hard` rule; reports every violation in status | Agent, AgentPolicy |
| CrewKube gate | Every request | Enforces the effective configuration: callers, schemas, limits and ceilings (caps budgets sent by callers), and every guardrail, declared or required; refuses calls while its agent is suspended; reloads policy settings without a restart | The effective configuration only; it never reads policies and has no watches. Its only API access is its namespace's `AgentRun` objects (§6.2) |
| Guard agent | When a guardrail calls it | Returns a verdict `{allow, reason}`; the gate decides the action | Its input |
| Runner | Never | Enforces nothing; its own guardrails are quality features | — |
| Admission webhook | On apply | Secret references only (§7.2); no policy checks, so files apply in any order | — |
| Kubernetes admission tools (optional) | On apply of any resource | Rules unrelated to agents: image registries and signatures, Pod security, labels. CrewKube publishes recipes for ValidatingAdmissionPolicy and Kyverno; it does not rebuild them | Any resource |

**AgentPolicy.**

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentPolicy
metadata:
  name: production
  namespace: shop
spec:
  agentSelector:                 # empty: every Agent in the namespace
    matchLabels:
      crewkube.com/env: production
  models:
    enforcement: Hard            # required on every rule: Hard or Soft
    allowed:                     # ModelProviders of the namespace, by name
      - provider: anthropic
      - provider: openai
        name: gpt-5
  limits:                        # ceilings
    enforcement: Soft
    budget:
      maxDuration: 2m
      maxModelCalls: 20
      maxTokens: 200000
    nativeTools: []
  sessions:
    enforcement: Hard
    maxTtl: 168h
  guardrails:                    # required; always applied, so no enforcement mode
    input:
      - check: pii
        action: redact
    output:
      - check: secrets
        action: block
```

| Area | The Agent declares | The AgentPolicy governs | Enforced by | From |
|---|---|---|---|---|
| Models | `model` | Allowlist | Operator | v0.3 |
| Limits | `spec.limits` | Ceilings | Operator (Agent values), gate (budgets sent by callers) | v0.3 |
| Guardrails | `interfaces[].guardrails` | Required guardrails | Gate | v0.3 (Agent guardrails v0.2) |
| Native tools | `limits.nativeTools` | Ceiling | Operator, then the runner's mapping | v0.3 |
| Sessions | `session.ttl` | Maximum TTL | Operator | v0.3 |
| Memory | `spec.memory` (the memories it uses) | Maximum retention of those memories | Operator | v0.4 |
| Tool approval | `tools[].approval` | Required for matching tools | Gate holds the call | v0.4 |
| Egress | — | Allowed destinations | Generated NetworkPolicy, egress gateway | v0.5 |

Deliberately not in an AgentPolicy: **who may call an agent** (only the destination's `allowedCallers` grants access; a policy that grants it would be a second, hidden way in), **images, signatures, and Pod security** (general Kubernetes concerns for admission tools), and **Secret access** (the webhook's check).

**Combination: the most restrictive wins.**

| Field type | Rule |
|---|---|
| Numeric ceilings | The lowest across all matching policies. An Agent value above it is a violation; an omitted value becomes the lower of the platform default and the ceiling. |
| Allowlists | The intersection of all matching policies. |
| Required guardrails | The union of all policies and the Agent's own. |
| The same check twice | The stronger action wins: `block` over `redact` over `flag`. |
| Guardrail order | Input: policy guardrails first, so redaction precedes everything else. Output: policy guardrails last, so the admin has the final say. |
| A budget sent by a caller | Capped at the effective ceiling, never refused. |

**Enforcement: each rule decides, Hard or Soft.** Required guardrails and caps on budgets sent by callers are always applied. The other rules (models, limits, native tools, sessions, memory) can be violated by an Agent's own spec, so each declares `enforcement`; it is required, because the right default differs between a new rule and an established one. If matching policies set different modes for the same rule, `Hard` wins.

| Event | `Hard` | `Soft` |
|---|---|---|
| An Agent change violates the rule | Not rolled out; the previous revision keeps serving | Rolled out |
| An existing Agent violates the rule after a policy change | **Suspended**: its gate refuses every call with `PolicyViolation` (503, not retryable) until the Agent or the policy is fixed; the Pods keep running, so it recovers at once | Keeps serving |
| In every case | Status `PolicyCompliant=False` names the policy, the rule, and the field | Same |

The usual way to introduce a rule is `Soft` first, then `Hard` once the AgentPolicy's status shows no violations. Runtime protections (required guardrails, caller budget caps) reach every matching agent in both modes.

**Propagation: reload, no rollout.** A policy change never restarts Pods. The operator writes the policy-derived settings (required guardrails, ceilings, suspension) into a second, operator-owned ConfigMap per agent, mounted into the gate only and excluded from the Pod template checksum. The kubelet eventually refreshes the mounted file. Timing depends on its sync period and cache propagation strategy. [Kubernetes ConfigMap updates](https://kubernetes.io/docs/concepts/configuration/configmap/#mounted-configmaps-are-updated-automatically) The gate watches the file, re-reads it every 10 seconds in case an event is missed, validates it, and swaps it atomically: requests in flight finish under the old settings, new ones use the new; an invalid file is ignored, the last good one stays, and a metric reports it. The gate exports the digest it has applied, so dashboards show when a change has reached every replica. An agent that must stop at once is scaled to zero, which does not wait for the kubelet. Agent changes still roll out through a new revision as before; policies are not part of the revision but recorded with every run as the digest the gate actually applied.

**Status and audit.** The Agent reports `PolicyCompliant`, the applied policies, and its effective limits. The AgentPolicy reports how many Agents it matches and which violate it. Every audit line records the digest of the policy settings its gate applied and each guardrail decision; the decision's source (the Agent or `AgentPolicy/<name>`) follows from the digest's settings, not from the line.

**Permissions.** The Helm chart ships one role for now, `crewkube-author`: it may change every CrewKube kind, but not read `AgentRun` objects (§6.2). `AgentPolicy` is still its own kind because it has its own owner, the namespace admin (§10); a cluster that must keep agent authors from changing policies or StateStores leaves those kinds out of the authors' RBAC. Separate chart roles follow once that need shows (§10).

**Guard agents as callees.** A guard agent authorizes callers like any agent. So that one guard can serve every agent a policy covers, `allowedCallers` accepts an `agentSelector` entry: an empty `agentSelector` allows every Agent of the namespace, a label selector a subset.

**Scope.** `AgentPolicy` is namespaced. A platform team that wants the same rules everywhere applies one per namespace through GitOps. A cluster-scoped kind follows only if that proves to be a burden (§10).

## 8. Reconciliation, lifecycle, and revisions

| Controller | Responsibilities |
|---|---|
| Skill reconciler | Validate the inline content or resolve the pinned OCI artifact and its `SKILL.md`; publish the description, file list, scripts flag, content digest, users, and readiness. |
| Agent reconciler | Validate the spec, tool targets (each referenced `ToolProvider` exists and admits it), referenced Skills (their required tools and scripts against the Agent's tools and runner), its `AgentProfile` and `InterfaceContract`s, interface compatibility, that a ready `StateStore` serves sessions for session-enabled interfaces and memory for memories and knowledge, that its `ModelProvider` exists and admits it, and that every memory it names exists and grants it access; render the effective configuration; record the revision; reconcile generated objects. Publish endpoint, revision, and rollout state. Mark async runs of deleted Pods `Interrupted`. |
| AgentMemory reconciler | Validate the spec, check the memory store and the embedding model, resolve which Agents use it, and publish users, record counts, and readiness. |
| ModelProvider reconciler | Validate the spec and the Secret annotation; generate or update the namespace's model gateway (Deployment, Service, ServiceAccount, a Role limited to reading Agents and ModelProviders, the referenced keys as a projected volume, NetworkPolicies) and remove it with the last provider that needs it; publish readiness and the Agents using it. |
| AgentKnowledge reconciler | The same for shared knowledge: validate the spec and its editors, check the store and the embedding model, and publish users, record count, last update, and readiness. |
| Flow reconciler | Validate steps, targets, CEL expressions, and the dependency graph (no cycles). For a non-default engine, render the engine's own resources. Publish readiness. |
| Flow engine (separate component) | Execute `FlowRun`s of the default engine: call steps, record state and revisions, pause for approvals, clean up outputs. |
| Admission webhook | Validating only: checks Secret references against the requesting user (§7.2). It never mutates: defaults (default interface, runner, limits) are applied in the effective configuration, not written into the spec, so GitOps tools see no drift between Git and the cluster. It runs with `failurePolicy: Fail`, so Agents cannot be created or changed while it is down; running agents are unaffected. |
| Application reconciler | Read-only aggregation. List member Agents by `applicationRef`, report membership, unresolved targets, and aggregate readiness. |
| ToolProvider reconciler | Validate the spec, the Service or URL, and the Secret annotation; publish users, readiness, and the `Degraded` reports of the Agents using it. Never connects to the server; discovery stays in the gates (§3). |
| StateStore reconciler | Validate the spec and the Secret annotation; connect with the credential and check reachability, isolation to the namespace's prefix or schema, and suitability for each purpose served; repeat periodically; resolve conflicts between stores; publish users and readiness. |
| AgentTrigger reconciler | Validate the schedule, the target interface, and the literal input against its schema; generate and own the trigger's ServiceAccount and CronJob; report whether the target admits the trigger; publish the last and next run from its Jobs. |
| InterfaceContract reconciler | Validate the schemas of every version; publish the Agents and Services implementing each version and those holding back an incompatible change. |
| AgentProfile reconciler | Validate the spec; publish the Agents using it. |

For each Agent, generate a Deployment (runner and gate containers, rolling updates, topology spread), ClusterIP Service, ServiceAccount, a revision-specific ConfigMap holding the effective configuration, an ingress NetworkPolicy that admits only the gate's ports (`8080`; `9090` for metrics, from the monitoring namespaces only), an egress NetworkPolicy (generated by default; in-cluster destinations only, never to the internet, §7.1), and a PodDisruptionBudget when replicas > 1. Use existing Secrets through explicit references. NetworkPolicies take effect only where the cluster's network plugin enforces them; the operator reports when it cannot tell.

![What the operator generates for one Agent](../docs/assets/diagrams/generated-resources.svg)

1. **Resolve.** Validate tool targets and runner compatibility. Resolve peer addresses by Service identity, independent of target readiness. Index Agents, referenced Services, and referenced Skills so relevant changes enqueue affected agents.
2. **Apply.** Use stable names, owner references to the Agent, and server-side apply with a dedicated field manager. Report ownership conflicts instead of adopting unrelated objects. [Owner references](https://kubernetes.io/docs/concepts/overview/working-with-objects/owners-dependents/) · [Server-side apply](https://kubernetes.io/docs/reference/using-api/server-side-apply/)
3. **Roll out.** Create an immutable ConfigMap keyed by the effective configuration digest before applying a workload that references it. Retain the ConfigMap while any workload revision still references it. Each Pod serves its own configuration for its lifetime. Record the observed image digests separately from the configuration digest so tag drift is visible. Secret rotation follows gate reload or a controlled restart. [Kubernetes ConfigMaps](https://kubernetes.io/docs/concepts/configuration/configmap/)
4. **Report.** Conditions `ResolvedRefs` (references valid), `WorkloadReady` (runner and gate available), `Ready` (can accept calls), and `Degraded` (a model, peer, or tool endpoint is failing, from the gate's circuit breakers, or a granted MCP tool is missing; from v0.2). A gate reports a dependency that changes state, failing or recovered, as a Kubernetes Event on its Agent, repeated every minute while it fails; the operator sets `Degraded=True` while a Pod of the current revision has reported a failure within the last five minutes, and names the dependency. Any gate of the namespace could create such an Event, which is acceptable because `Degraded` only informs and never changes traffic. Every condition carries `observedGeneration` and an actionable reason. Liveness checks only the processes; readiness never depends on models or peers, so a provider outage causes errors, not restart storms. Record the current revision.
5. **Invalid spec.** An invalid spec, including an incompatible change to an existing interface version, is not applied. A new agent waits; a running agent keeps its last applied configuration, and status says why. Revoking access is enforced at the destination, where `allowedCallers` is checked on every call: it is effective across the Service after every replica serving the previous configuration has stopped accepting calls.
6. **Delete.** Deleting an Agent garbage-collects its owned objects. Referenced external resources keep their owners.

Reconciliation is idempotent and recovers from partial writes. A change spanning several agents is not an atomic rollout; coordinate breaking changes through interface versions.

### Revisions

A Deployment revision is not enough to reproduce or audit an execution. An **agent revision** is the immutable combination of everything that determines behavior:

| Component | Recorded as |
|---|---|
| Agent | Hash of the effective specification |
| Runner and gate | Container image digests (from Pod status, so tags cannot drift unnoticed) |
| Model | Provider and model identifier |
| Skills | Content digests |
| Tools | Target interface versions, contract versions, and the spec digests of referenced ToolProviders; the digest of discovered MCP tool definitions is recorded per run, because it can change without a revision |
| Profile and contracts | Spec digests of the referenced `AgentProfile` and `InterfaceContract`s |
| Limits | The effective limits, part of the spec hash. Applied AgentPolicies are not part of the revision: they reload without a rollout (§7.4), and every run records their digest. |

The operator stores each revision as a built-in `ControllerRevision` object owned by the Agent (the mechanism StatefulSets use), keeps the last ten, and publishes the current one in status. No new kind is needed; a public `AgentRevision` follows only if users need to address revisions directly. Every run and every Flow step records its revision, so a Flow that spans a GitOps rollout shows which steps ran on which revision. Pinning a run to an old revision needs the old Pods to keep running (side-by-side rollout, for example with Argo Rollouts), which is later work. Revisions enable audit, regression analysis, and evaluation gates (§10), and reproducibility as far as nondeterministic models permit.

## 9. Scaling and operations

| Area | Initial design |
|---|---|
| Workload scaling | Stateless replicas, also with sessions (history lives in the session store, so any replica serves any turn). When HPA or KEDA is enabled, the operator omits `replicas` from its applied intent. |
| Scaling metrics | Agents mostly wait on models and tools, so CPU is a poor signal. The gate exports active runs (`crewkube_gate_calls_in_flight`), its concurrency limit (`crewkube_gate_concurrency_limit`), and queued async runs (`crewkube_gate_async_runs_queued`) as Prometheus metrics for HPA or KEDA, on its own port `9090` (`/metrics`), named `metrics` on the Service, so a ServiceMonitor finds it and an Ingress for the agent never exposes it. An Agent without `workload.replicas` starts with one replica and the operator leaves the count to the autoscaler; with it set, the operator keeps that count. |
| Capacity | Per-agent resource requests, concurrency, and budgets. Shared model quotas are enforced at the provider or a model gateway; per-Pod limits control only local load. |
| Operator scaling | Indexed watches, bounded workers, rate-limited retries, status writes only on change, leader election. Namespace sharding when load warrants it. |
| Flow engine | One active replica through leader election; a restarted engine resumes runs from `FlowRun` status. Bounded concurrent runs and steps. |
| Observability | Traces, metrics, and logs per §4.2 telemetry. Standard metrics from the gate: requests (rate, success, failure, by error code), runs (duration, active, cancelled, interrupted), queue depth, concurrency, rejections, model calls (tokens, latency, errors), tool calls (count, duration, failures), delegation depth and fan-out, schema failures, estimated cost, decisions per option (§3). Run IDs and usernames never become Prometheus labels; they belong in traces. From the operator: reconciliation latency and errors. |
| Gate overhead | The gate is in every Pod, so its footprint counts 1,000 times: target ≤ 32 MiB memory request at idle (the demo starts with 64Mi for the gate and 128Mi for the runner, §14.1; the spike sets the final defaults) and negligible latency, verified by benchmark. The target assumes a gate written in Go (§14). Before proposal 0002 is accepted, benchmark a prototype against a fixed-response upstream so measured p95 and p99 latency isolate gate overhead. Record idle and concurrent request CPU and resident memory alongside resource requests. Session history and streaming add memory per active turn, bounded by `maxHistoryTokens` and concurrency. |

### Dashboard

A dashboard shows what only exists across CrewKube resources: the **agent graph** (callers, interfaces, tools, and their targets, from `allowedCallers` and tool targets), an agent's conditions, interfaces, tools, skills, revision, and runner on one page, the skill catalog with its users, Flow DAGs with live `FlowRun` steps and waiting approvals, async runs with status, revision, tool calls, and a link to the trace, and `Application` readiness.

| Rule | Why |
|---|---|
| Optional and installed separately (level 3) | kubectl stays sufficient; the operator never depends on it. |
| Read-only | GitOps owns changes; editing Agents in a UI would create drift. Later exceptions are only actions Kubernetes RBAC already guards: approving a `FlowRun` and cancelling a run. |
| The viewer's own Kubernetes permissions | No dashboard ServiceAccount with cluster-wide read and no permission model of its own, so the dashboard is never a way around namespace isolation. |
| No payloads shown by default | The plugin displays metadata and digests. A viewer with direct Kubernetes read access to AgentRun objects can still read their payloads. |
| No state of its own | Everything comes from the Kubernetes API, the run store, and the telemetry backend; no dashboard database. |
| Links, not reimplementation | Latency, tokens, cost, and traces stay in Grafana and the tracing backend. |
| No "try it" console | Calling agents from a browser needs end-user authentication and an allowed caller; not before verified user tokens, if at all. |

It comes in steps: first `kubectl get` columns (ready, revision, endpoint, users) with actionable status reasons and ready-made Grafana dashboards for the gate metrics (v0.2); then a read-only dashboard served by the kubectl plugin on `localhost` (`kubectl crewkube dashboard`, v0.5, §14.4 P4): server-rendered Go pages on the Kubernetes API with the viewer's own kubeconfig, so it applies exactly the viewer's RBAC and needs no login, no in-cluster component, and no dependency. It shows run timelines, never payloads. An in-cluster mode with OIDC login and a plugin for [Headlamp](https://headlamp.dev/) follow on demand; the views read only resource status, so they carry over.

### Scaling dimensions

| Dimension | Example | Answer |
|---|---|---|
| Agent count | 1,000 agents | Efficient reconciliation; `OnDemand` for rarely used agents |
| Request volume | 10,000 calls per minute | Horizontal scaling on active runs |
| Execution duration | 30 minutes | Async runs |
| Provider capacity | Token limits per account | Backpressure (§6.6) and a model gateway |

![1,000 agents at 128 MiB: 125 GiB always on, about 12.5 GiB with 10 percent active](../docs/assets/diagrams/idle-sizing.svg)

### Execution modes

One Deployment per agent stays the default: independent identity, resources, and scaling. For many rarely called agents, idle replicas are waste, so `workload.mode` offers alternatives without changing the Agent's callers:

![Deployment mode keeps one Pod per agent; OnDemand runs Pods only while called](../docs/assets/diagrams/execution-modes.svg)


| `mode` | Fits | How | Version |
|---|---|---|---|
| `Deployment` (default) | Frequently called agents | Deployment and Service, at least one replica | v0.1 |
| `OnDemand` | Rarely called agents | Scale to zero through KEDA: its HTTP add-on holds a synchronous call while the first Pod starts, and for asynchronous runs the operator exports the number of queued `AgentRun`s per agent, because at zero replicas no gate reports its queue. Callers keep the agent's address: its Service has no selector, and an EndpointSlice the operator keeps points it at the add-on's interceptor, which forwards to the Service `<agent>-pods`; callers' egress admits the interceptor (the agent's ingress already admits port 8080 from every namespace, and the gate checks the token). The first call pays a cold start within its deadline. Knative Serving only on demand (§14.2 D5) | v0.3 |
| `Job` | Batch work, long or isolated runs (coding agents) | Each async run gets its own Kubernetes Job with the same runner and gate; sync calls are rejected | v0.4 |

A shared worker pool, where one Pod serves several agents, would weaken per-agent identity and isolation; it is considered only on proven demand.

### API versioning

- **v1alpha1**: no compatibility guarantee; fields may change between releases. One served and stored version.
- **v1beta1**: introduced once all acceptance criteria (§13) pass. It replaces `v1alpha1` without conversion (user decision 2026-12-27): `v1alpha1` was never public, so no conversion webhook, no served or stored `v1alpha1`, and fields kept only for compatibility with earlier internal versions are removed. Resources of an earlier internal release are reapplied with the new `apiVersion`.
- **After v1beta1**: follow the [Kubernetes API deprecation policy](https://kubernetes.io/docs/reference/using-api/deprecation-policy/). From the next API version on, serve both versions with a conversion webhook, using the newest version as the hub, with round-trip conversion tests.
- **Storage migration** (from the next API version on): after a new storage version ships, rewrite stored objects, then drop the old version from `status.storedVersions` before removing it from the CRD.

## 10. Extension candidates

Keep the core small: `Agent`, `Skill`, `Flow`, `FlowRun`, `ModelProvider`, `AgentPolicy`, `AgentMemory`, `AgentKnowledge`, `Application`, and the five kinds of [0003](0003-resource-kinds.md) (`ToolProvider`, `StateStore`, `AgentTrigger`, `InterfaceContract`, `AgentProfile`), plus `AgentRun` as the default run store's representation. Introduce a kind only when it has its own owner, lifecycle, permission boundary, or demonstrated reuse. Every public kind adds compatibility, validation, and reconciliation obligations.

| Candidate | What would justify it | Target |
|---|---|---|
| `AgentEvaluation` | Quality gates for agents, the way tests gate code: a golden dataset (ConfigMap or OCI), mocked tools, deterministic and CEL assertions, optional LLM judge, thresholds (accuracy, schema compliance, p95 latency, tokens, cost). Covers functional accuracy, contract compliance, security restrictions and prompt-injection cases, and model migrations. Runs as a Kubernetes Job or a CI step against a revision, never as a permanent service, and builds on existing evaluation libraries instead of its own scoring. Usable as an Argo CD sync hook. Designed in proposal 0004 (decided 2026-12-24): a candidate copy with mocked tools, a Job per run, a judge as an interface, inline and ConfigMap datasets (OCI v0.4), reports only (promotion gating with an `AgentPolicy` rule in v0.4), rerun on every revision. | v0.3 |
| Pydantic AI as a built-in runner | The v0.3 contract-proof runner (§4.3) becomes a supported second built-in runner, with its own releases, for agents that need native provider APIs or local Python tools. | Later |
| `ClusterAgentPolicy` | One policy for every namespace, if applying an `AgentPolicy` per namespace through GitOps proves to be a burden. | Later |
| Knowledge proposals | Agents propose new knowledge records, held until an editor approves them; the only way agents would ever write shared facts (§6.10). | Later |
| Memory recall and extraction | Auto-recall (the gate searches before a turn and passes results to the runner) and extraction at session end (a model call that saves what a finished session revealed). Each costs a model or embedding call per turn or session. | Later |
| External memory backends | Existing memory services behind the same tools, partitioning, and guardrails, through a memory adapter. | Later |
| Session summaries | Summarizing turns that drop out of the history instead of discarding them. | Later |
| Event sources on `AgentTrigger` | Event subscriptions without per-source boilerplate, if the §6.3 recipes show repetition, once event-system authentication is decided (§14 #16). | Later |
| CLI | `crewkube doctor` and `crewkube inspect agent` for troubleshooting; kubectl stays sufficient for normal operations. | Later |
| Dashboard | Local read-only dashboard in the kubectl plugin with the agent graph, agent detail, skills, Flows and approvals, and run timelines (§9). Grafana dashboards and kubectl columns come first. | v0.5 |
| Dashboard in the cluster | The same views served in the cluster with OIDC login (impersonating the viewer), or as a Headlamp plugin. | Later |
| Agent packages | Reusable agents (incident investigation, CI failure analysis, document extraction) distributed through Helm, OCI, or Git. | Later |
| `AgentRevision` (public) | Users addressing revisions directly; internal `ControllerRevision` until then. | Later |
| Shared skill catalog | Cross-namespace `Skill` references through an explicit grant (as in Gateway API `ReferenceGrant`). | Later |
| Scripts in the built-in runner | Running skill scripts through a sandbox used as a tool. | Later |
| More flow engines | Temporal and Dapr Workflow, through engine adapters. | Later |
| Richer flows | Loops, sub-flows, and compensation, if the default engine needs them rather than another engine. Schedules come as an `AgentTrigger` with a Flow target, once the Flow HTTP endpoint is decided (§14 #6). | Later |
| Entry points | Application-level published operations, once a gateway or catalog consumes them. | Later |
| Separate chart roles | A policy admin role (also `AgentPolicy` and `StateStore`) next to `crewkube-author`, once clusters need the split and plain RBAC on those kinds is not enough. | Later |

Retired candidates, covered by 0003: `ModelProfile` (defaults in `AgentProfile.model`, prices on `ModelProvider`), `RunnerProfile` (defaults in `AgentProfile.runner`, approved images through admission policy, §7.2), `Tool` and `CapabilityBinding` (`ToolProvider` and `InterfaceContract`), `Trigger` (`AgentTrigger`).

**Agent engineering.** Evaluation is part of a lifecycle, not a feature on its own: define, validate (schemas, compatibility, capabilities), evaluate, deploy, observe, improve, all through GitOps and CI.

![Agent engineering lifecycle: define, validate, evaluate, deploy, observe, improve](../docs/assets/diagrams/engineering-lifecycle.svg)

**Configuration precedence.** Profiles are `AgentProfile`s (v0.4, [0003 §7](0003-resource-kinds.md#7-agentprofile-v04)): an Agent names at most one, a profile sets only `model`, `runner`, `limits`, and `workload`, and one fixed rule applies instead of inheritance or template merging:

![Configuration precedence: platform defaults, shared profile, agent settings; AgentPolicy as a ceiling](../docs/assets/diagrams/configuration-precedence.svg)

Agent settings override a profile, field by field, which overrides platform defaults; lists and schemas are never merged. An `AgentPolicy` is a ceiling written by the namespace or platform admin (§7.4): its values can only be tightened by profiles or agents, never loosened, so less privileged authors cannot undo a security restriction.

## 11. Non-goals

CrewKube's simplicity is its advantage; building everything would destroy it. It integrates these instead of building them:

| Component | Approach |
|---|---|
| Advanced model gateway: fallback, aliases, shared quotas, translation between APIs | A `ModelProvider` of type `openai-compatible` pointing at an existing gateway; CrewKube's own gateway only checks the agent, adds the key, and forwards (§5) |
| Vector database | Behind tools |
| Message broker | Kafka, NATS, or what the cluster already runs, through event integrations (§6.3) |
| Advanced workflow engine | Argo, Temporal, or Dapr Workflow through flow engine adapters |
| Secrets management | Kubernetes Secrets, filled by Vault or External Secrets |
| Service mesh, a full egress gateway | Existing solutions; CrewKube works with or without them. Its own egress gateway does only what tool calls need (§7.1), and an existing one may replace it |
| Monitoring backend | OpenTelemetry, Prometheus, Grafana |
| Dashboard platform | A local read-only dashboard and Grafana dashboards; no dashboard database or editing UI of its own (§9) |
| Agent reasoning framework | The built-in runner's small loop; agent frameworks through custom runners |
| Sandbox infrastructure | Existing runtime classes (gVisor, Kata) |
| Visual automation editor | Not a priority |
| Session and memory store technology | Existing Redis or PostgreSQL; CrewKube manages sessions and memory, not the database |
| Memory engine | CrewKube manages scope, retention, guardrails, and erasure of long-term memory (§6.9); no vector database or knowledge graph of its own; existing memory services later through adapters |
| Document ingestion | Shared knowledge holds curated records (§6.10); parsing, chunking, and indexing documents stays with search and retrieval services behind tools |
| Guardrail models | Behind guard agents or services (§3); CrewKube runs the checks, not the models |
| Multi-cluster | Existing tooling (GitOps, mesh); later at most |
| Self-improving agents | Deferred |
| Custom worker pools | Only if benchmarks justify them |

## 12. Roadmap

| Version | Theme | Scope |
|---|---|---|
| v0.1 | Production-oriented foundation | Operator, `Agent` with defaults, `Skill` (inline), `ModelProvider` with the generated model gateway, built-in runner (nano, Go), CrewKube gate (caller authentication, schema validation, deadlines, concurrency limit, model credential boundary, runner protocol with execution tokens), ingress and egress NetworkPolicies, versioned typed interfaces with discovery and OpenAPI, decision interfaces, `kubectl crewkube call`, health checks and graceful shutdown, OpenTelemetry, Helm chart; first agent in five minutes |
| v0.2 | Distributed agent applications | The gateway contract for existing model gateways (served model, one retry owner), peer calls and MCP tools through the gate with `ToolProvider`, OCI skills, async runs with cancellation and idempotency, trusted-caller user context, distributed budgets and deadlines, backpressure and rate limiting, revisions, `Application` status, the interface catalog, guardrails (built-in checks and CEL rules), decision confidence and metrics, runtime contract tests, Argo Workflows and Temporal examples, Grafana dashboards and kubectl columns |
| v0.3 | Interoperability and conversation | A runner outside CrewKube passing the contract tests (custom runners supported), sessions (with group sessions and session state) on a Redis `StateStore`, and streaming, run events, tool search, the tool route over MCP for custom runners, `AgentTrigger` schedules, `InterfaceContract`, `AgentEvaluation`, `Flow` with the default engine and the Argo adapter, event integrations, verified user tokens, guard agents and tool-result guardrails, `AgentPolicy` (models, limit ceilings, required guardrails), `OnDemand` mode with KEDA |
| v0.4 | State and governance | PostgreSQL `StateStore` for sessions and the run store (`serves: runs`), runner checkpoints, `AgentMemory` (long-term memory with full-text and vector search, on PostgreSQL), `AgentKnowledge` (shared knowledge), erasing and exporting one user's data, `AgentProfile`, tool approval (on tools and required by `AgentPolicy`), cost budgets with `ModelProvider` pricing, `Job` mode, sandbox runtime classes (required by `AgentPolicy`), evaluation as a rollout gate and OCI datasets |
| v0.5 | Reaching outside the cluster | Egress gateway integration, ToolProviders outside the cluster, egress in `AgentPolicy`, A2A ToolProviders, A2A and MCP adapters in the gate, artifact references, read-only dashboard (local, in the kubectl plugin), Redis 8 for memory; each with a design pass first |
| v0.6 | Stable platform | API `crewkube.com/v1beta1` (replaces `v1alpha1` without conversion, §9), contract `1.0`, security verification, benchmarks with 10, 100, and 1,000 agents (operator CPU and memory, API traffic, reconciliation time, Pod memory, invocation latency, cold starts, recovery; platform overhead separated from model latency), high availability, backup and recovery documentation; after the tag, the docs rewritten once for this API (getting started one step per page, concepts in reading order, reference generated from the CRDs, a page per blueprint), diagrams, the site design, release notes ([0009](0009-docs-and-site.md)) |
| v0.7 | Going public | Repository cleanup (secret scan, `proposals/` public without its history, DCO check, draft releases), docs for the public release (versioned docs, Discussions), hosted-provider smoke, launch ([implementation-v0.7.md](implementation-v0.7.md)) |
| v0.8 | Web applications | The optional `WebGateway` kind ([0011](0011-web-gateway.md)): OIDC sign-in, cookie sessions, roles per route, routes to agents and services, shaped by what CrewKubeOps 0.1 needs |

**CrewKubeOps** ([0012](0012-crewkubeops.md), user 2026-12-31) is a reference application in its own repository with its own version numbers: 0.1 is built on CrewKube v0.7, between v0.7 and v0.8, and its findings shape v0.8; 0.2 adopts the WebGateway of CrewKube v0.8.

The open contract (contract tests, a second runner) and evaluation are the differentiators; the flow engine is a convenience, so when v0.3 runs late, `Flow` with its Argo adapter moves to a later release first, then the `OnDemand` mode (§14.2 D12).

**Internal demo milestone.** Before v0.1, an internal demo proves the core path end to end, with the decisions in §14.1: the operator, one Agent with the built-in runner and a model in the cluster (no model gateway needed), the gate with caller authentication and schema validation, sync calls, and the Helm chart. Skills, decision interfaces, and OpenAPI complete v0.1. The repository goes public with the first public release ([implementation-v0.7.md](implementation-v0.7.md)).

## 13. Acceptance criteria

Each row must pass from the version named; all rows together are the condition for v1beta1 ([API versioning](#api-versioning)).

| Scenario | From | Observable result |
|---|---|---|
| Internal demo | before v0.1 | On kind, `helm install` and one Agent YAML give a callable agent: a call with an allowed ServiceAccount token returns schema-valid output from an in-cluster model; a call without a token answers `401`, an unlisted caller `403`, an invalid input `400`; the runner answers only on loopback. |
| Single agent | v0.1 | One Agent YAML with the built-in runner becomes callable at `/v1/interfaces/{name}/{version}`, returns schema-validated output and loads a skill from an inline `Skill`. |
| Contract | v0.1 | `GET /v1/openapi.json` describes every interface version. An incompatible schema change to an existing version is refused with a status reason; adding a new version works. |
| Enforcement | v0.1 | The runner is unreachable except through the gate; no container of an agent Pod holds a model key, and a direct model call from the Pod fails. |
| Model gateway | v0.1 | The gateway refuses a call without a gate token of an Agent its provider admits; responses, including streams, pass through unchanged; an agent Pod cannot reach the internet. |
| Skills | v0.1 | An invalid Skill is not ready and the Agent reports why. An Agent missing a tool the skill requires is not rolled out and names the tool. A skill with scripts is refused for the built-in runner unless the Agent sets `ignoreScripts`. Changing the skill rolls out only the agents that use it. |
| Any order | v0.1 | Agent and Skill YAMLs applied in either order converge to the same state. At v0.2 this also covers Application. |
| Mixed application | v0.2 | An ordinary service calls an agent, which calls a peer and an MCP tool server. |
| Async | v0.2 | An async call returns `202` and a run; status and output are readable from any replica, and only by the caller that started it; a run queued on a Pod that dies is still executed; the same idempotency key returns the same run; cancel stops the runner. Killing the Pod mid-run ends the run `Interrupted` with its tool-call records. |
| Budgets | v0.2 | A call tree whose agents together exceed the root budget fails with `BudgetExceeded`, including with parallel child calls. A call from A through B back to A fails with `CallCycle`. |
| Decisions | v0.1 | A decision interface with three options returns only one of them, and its generated schema appears in OpenAPI; adding an option to an existing version is refused. |
| Unsure decisions | v0.2 | With `minConfidence`, a model whose token probability for the chosen option is below the threshold yields `whenUnsure` with `unsure: true`; the decision metric counts it. A model without the capability is refused with `ConfidenceUnsupported`. |
| Guardrails | v0.2 | An input with a secret pattern is blocked with `GuardrailViolation`; a PII guardrail with `redact` passes the input with the match replaced; an output violating a CEL rule answers `OutputBlocked`; each decision is in the run record. |
| Policy violation | v0.3 | With `enforcement: Hard`, an Agent change to a model outside the allowlist is not rolled out and the previous revision keeps serving; with `Soft` it rolls out. Both report `PolicyCompliant=False` with the policy, rule, and field. |
| Policy tightening | v0.3 | Adding a required guardrail or lowering a ceiling reaches every replica of every matching agent without an Agent edit and without a Pod restart; requests in flight finish unchanged. An agent now violating a `Hard` rule answers `PolicyViolation` until fixed; under `Soft` it keeps serving and is marked. |
| Policy merge | v0.3 | Two matching AgentPolicies yield the lowest ceilings, the intersection of allowlists, and the union of guardrails; a caller's larger budget is capped, not refused. |
| Revisions | v0.2 | Every run records its revision; a configuration change creates a new revision and rolls out only the affected agent. |
| Flow | v0.3 | A Flow runs two agents in parallel, passes both outputs to a third, and pauses for approval; an unauthorized approver is rejected. Restarting the flow engine mid-run resumes the run without repeating finished steps. |
| Flow engines | v0.3 | The same Flow produces the same result with `engine: argo`. |
| External engine | v0.2 | An existing workflow engine invokes the same interfaces directly. |
| Events | v0.3 | A redelivered CloudEvent returns the existing run instead of starting a second one. |
| Run events | v0.3 | A client following `/v1/runs/{id}/events` sees each tool call of an async run while it runs and the output at the end; after a reconnect to another replica with `Last-Event-ID` it misses no entry. |
| Tool search | v0.3 | An Agent with 40 declared tools and `toolSearch` shows the model only its pinned tools and the two search tools; `tools_call` with an undeclared name fails like any undeclared tool. |
| Tool route over MCP | v0.3 | An MCP client with an execution token lists exactly the Agent's tools (with `toolSearch`, the pinned tools and the two search tools); its calls get the same validation, budget, and timeline entries as the HTTP route; without a live token it gets `401`; the gate offers no resources or prompts. |
| Tool approval | v0.4 | A tool with `approval` is not called until an approver approves; a rejection reaches the runner as a tool result and the run continues; a caller not in `approvers` cannot approve; the same tool in a synchronous run is rejected at once. |
| Interface catalog | v0.2 | After applying three Agents, `kubectl crewkube catalog` prints one OpenAPI document with all their interfaces, and an interface removed from an Agent disappears from it. |
| Rollout and recovery | v0.1 | An invalid target produces actionable status and leaves the running agent unchanged. |
| Authorization | v0.1 | A caller not in `allowedCallers` is rejected; removing a caller from the list revokes access once the destination applies its configuration, with no change to the caller. |
| User context | v0.2 | A username from a caller without `assertsUser` is rejected; a `requireUserContext` interface rejects calls without one. The username reaches a peer agent and an MCP tool unchanged, and never appears in the prompt or default telemetry. |
| Isolation | v0.1 | Two concurrent requests for different users in one Pod cannot see each other's input, files, or results (contract test). |
| Tool descriptions | v0.2 | An MCP server that changes a tool's description does not change what the model sees; one that changes a declared tool's schema gets its calls refused. |
| Store partitioning | v0.3 | A gate in one namespace cannot read sessions of another namespace with its store credentials. |
| Runner protocol | v0.1 | The built-in runner passes launch checks for synchronous execution, cancellation, and request isolation. The gate rejects runner requests to its internal endpoints without a live execution token. Those endpoints are unreachable from outside the Pod, and runner probes work with loopback binding. The reusable runner conformance suite ships in v0.2. |
| Portability | v0.3 | The same task and interface pass against two model providers. A second runner passes the runtime contract tests before custom runners are documented as supported. |
| Scaling | v0.2 | Stateless replicas scale behind a stable Service on the gate's active-runs metric. |
| Ownership | v0.1 | GitOps manages the CRs; the operator manages generated children. External Services survive Agent and Application deletion. |
| First agent | v0.1 | On a prepared cluster with model credentials and caller permissions, time chart installation through the first successful call. Report prerequisite setup separately. Target at most five minutes for install, apply, readiness, and call. |
| Operator stopped | v0.1 | Deployed agents keep serving synchronous calls (v0.1) while dependencies are available. With a healthy shared store, existing replicas can accept and claim async work (v0.2); operator-driven interruption detection waits for recovery. |
| Provider `429` or outage | v0.2 | Bounded retries, then `ModelUnavailable`; `Degraded` condition; no restarts. |
| Overload | v0.1 | 100 concurrent calls against a concurrency of 10 produce fast `503`s with `Retry-After`, not timeouts. |
| Peer unavailable | v0.2 | The call fails with `ToolFailed` within the caller's deadline. |
| Unsupported capability | v0.1 | An Agent needing a capability its runner lacks is not rolled out, with `UnsupportedCapability`. |
| Secret reference | v0.1 | A ModelProvider referencing a Secret whose `crewkube.com/usable-by` annotation does not name it is not ready (`SecretNotUsable`) and Agents using it are not rolled out, whether applied with `kubectl` or GitOps; a direct apply by a user who cannot read the Secret is rejected. |
| Upgrade during a run | v0.1 | A rolling update drains sync calls within the termination grace period. From v0.2, unfinished started async runs are marked `Interrupted`. |
| 1,000 agents | v0.6 | Publish bounds and results for operator CPU and RSS, API reads and writes, reconcile lag, per-replica gate CPU and RSS, and p95/p99 gate-added latency. Report idle and loaded profiles at 10, 100, and 1,000 agents, including startup, configuration fan-out, provider outage, and rolling updates. Separate measured usage from Kubernetes requests. |
| Sessions | v0.3 | Ten turns of one session, served by different replicas, each see the earlier turns. Another user sending the same session ID gets `SessionNotFound`. Two concurrent turns: one gets `SessionBusy`. A retried turn with a stale `If-Match` gets `SessionConflict` and is not appended twice. A failed or cancelled turn leaves the history unchanged. Deleting a session removes it from the store. |
| Session store missing | v0.3 | An Agent with a session-enabled interface and no configured store is not rolled out (`SessionStoreUnavailable`). |
| Group session | v0.3 | With `owner: caller`, turns of two users sent through the same front end share one session; each turn's user reaches the tools and is recorded with the turn. |
| Session state | v0.3 | The state returned in turn 1 reaches the runner in turn 2 and is omitted from the invocation response; a state that fails `stateSchema` fails the turn with `InvalidOutput` and is not stored. |
| Memory isolation | v0.4 | A record saved for alice is never returned to bob, even when the model is told to search for alice; a run without a user context cannot use a `user` memory; an Agent naming a memory that does not grant it access is not rolled out. |
| Memory hygiene | v0.4 | A save containing a secret is blocked; records expire after their TTL; the owner's `DELETE /v1/memory/{name}` removes all of their records; the records written by one revision can be found and deleted by provenance. |
| Knowledge is read-only for agents | v0.4 | An agent using a knowledge gets only its search tool; a write by a ServiceAccount not listed in `editors` is refused with `Forbidden`; a record containing a secret is blocked; repeating an import with the same keys creates no duplicates. |
| Verified user | v0.3 | A call with a user token from a trusted issuer is served with the token's username; a forged, expired, or other-audience token is `Unauthenticated`; a `requireVerifiedUser` interface refuses a call with only `Crewkube-User`. |
| Streaming | v0.3 | Deltas arrive before the final event; an output that fails the schema ends with an `error` event and is not appended. |
| ToolProvider | v0.2 | Two Agents use tools of one ToolProvider; changing its `path` rolls out both and nothing else. An Agent outside its `access` is not rolled out (`ToolProviderAccessDenied`). The MCP server receives a token with the audience `crewkube.com/<namespace>/<toolprovider>`. |
| State store | v0.3 | A StateStore whose credential can read outside its namespace's prefix is not ready (`StoreNotIsolated`). A second StateStore serving `sessions` reports `StoreConflict` and the first keeps serving. Without a ready store, a session-enabled Agent is not rolled out (`SessionStoreUnavailable`). |
| Evaluation | v0.3 | An evaluation of a decision interface passes with the right options and reports accuracy and a confusion matrix; changing the fake model's answers changes the Agent's revision, the evaluation reruns on its own and ends `Failed` (`ThresholdNotMet`); a case calling an unmocked tool fails with `ToolNotMocked` and no request reaches the real tool; an injection case passes on `GuardrailViolation`; `kubectl crewkube eval run --wait` exits 1. |
| Trigger | v0.3 | An AgentTrigger calls its interface at the scheduled time; a retried Job returns the same run; with `overlap: Skip`, a time is skipped while the previous run is going; a target that does not admit the trigger is reported (`CallerNotAllowed`). |
| Contract | v0.3 | Two Agents implement one InterfaceContract version; an incompatible edit of that version is applied by neither and both report `IncompatibleInterfaceChange`; a new version works. |
| Profile | v0.4 | An Agent naming a profile gets its model and limits; an Agent value overrides the profile; an `AgentPolicy` ceiling still caps both; changing the profile rolls out only its Agents. |
| Provider-run tools | v0.5 | A model request carrying a provider-run tool (web search, code execution, an MCP connector) or an unknown tool type is refused with `ServerToolNotAllowed`, for every runner; an Agent listing the tool in `model.serverTools` may use it; an `AgentPolicy` `models.serverTools` list caps it. |
| Egress | v0.5 | An Agent with an outside ToolProvider reaches it only through the namespace's egress gateway; the agent Pod cannot reach the outside address directly; the gateway refuses a host resolving to a private, cluster, or metadata address. |
| Outside ToolProvider | v0.5 | A ToolProvider with an outside URL and a credential works through the egress gateway; the credential is mounted only into the gateway, never into an agent Pod. |
| Egress policy | v0.5 | With `egress.allowedHosts` and `enforcement: Hard`, an Agent using a ToolProvider outside the list is not rolled out, and the egress gateway refuses calls to a host outside the list. |
| A2A tool | v0.5 | A tool on an A2A ToolProvider sends the arguments, follows the task to its end, and returns its data; when the run's deadline passes, the task is cancelled. |
| A2A adapter | v0.5 | An A2A client reads the agent card and calls an interface sync and async; the task ID is the run ID; cancelling the task cancels the run; the same caller checks apply as over HTTP. |
| MCP adapter | v0.5 | An MCP client lists the interfaces as tools and calls one; input and output are validated against the interface's schemas. |
| Outside callers | v0.5 | A client with a token of an issuer named in `allowedCallers.issuer` (and a listed group) is admitted and is a verified user; a token of another audience, issuer, or group is refused; protected resource metadata names the issuer. |
| Artifacts | v0.5 | A runner writes an artifact through the gate and returns its reference; the caller downloads it through the gate; another caller cannot; the runner cannot read a reference outside its run; artifacts expire with the run. |
| Memory on Redis | v0.5 | Memory isolation and hygiene hold on a Redis 8 store; a Redis user that can list or inspect another namespace's indexes is refused (`StoreNotIsolated`); a filled memory's `embedding` cannot change. |
| Dashboard | v0.5 | `kubectl crewkube dashboard` shows the agents, skills, Flows, and run timelines the viewer may read, never a payload. |

## 14. Open decisions

1. Runtime contract details: specified for v0.1 in [0002](0002-runtime-contract.md) (routes, payloads, execution token, provider type to API path, capabilities, health, shutdown); later parts are reserved there; providers with cloud request signing (for example Bedrock): decided (2026-12-27), through an existing gateway, no own type in v1beta1 (§14.5 B1).
2. Decided (2026-12-22): the gate speaks MCP 2026-07-28 (stateless) and falls back to 2025-11-25 for older servers, on `ToolProvider` (0003 §3) and on the tool route over MCP (§4.2).
3. Token verification: local verification against the cluster OIDC issuer is the default (§7.2), `TokenReview` the fallback in v0.1 (§14.1); clusters whose issuer keys are not reachable from Pods: decided (2026-12-27), the gate reads the keys from the API server (§14.5 B2).
4. Decided (2026-12-23): trusted issuers for verified user tokens are set cluster-wide in the Helm chart's values (§7.3, §14.2 D4).
5. Decided (2026-12-22): the Agent Skills OCI draft format, delivered by an init container (§5, Skills). Following the format until it is final: decided (2026-12-27, §14.5 B3).
6. Decided (2026-12-25): Flow details per proposal 0005, all six as recommended: approvals in `spec.approvals` checked by the webhook, the HTTP endpoint served by the flow engine, user context from trusted callers or the requesting Kubernetes user, the Argo adapter through the gate's step mode, no `AgentTrigger` with a Flow target in v0.3, step 16 in two parts. (Whether routes share an output schema: decided, through `InterfaceContract`, §3.)
7. Decided (2026-12-22): `Crewkube-Budget-Used` on every response of a child's gate (§6.4).
8. Decided (2026-12-27): artifact references per §14.4 P1–P3 (§6.5).
9. Decided (2026-12-24): `AgentEvaluation` per proposal 0004, all six of its decisions as recommended (§14.2 D11).
10. Gate resource overhead per Pod, measured in the demo spike. (Language decided: Go, §14.1.)
11. Decided: the default `ask` interface takes `{prompt: string}` and returns `{text: string}` (§14.1).
12. Decided (2026-12-23): Redis first for sessions in v0.3, PostgreSQL together with the run store in v0.4 (§14.2 D3). (Where stores are declared and whether one PostgreSQL may serve sessions and runs: decided, `StateStore` per namespace with `serves`, 0003 §4.) Long-term memory needs PostgreSQL or Redis 8 or later with the Query Engine (§6.9).
13. Session history and state format in the runtime contract (the built-in runner's mapping is fixed in §6.8), and how other runners map it. Specified in contract `0.3` (v0.3 step 1).
14. Decided (2026-12-26): `kubectl crewkube user erase|export` runs a Job per namespace that deletes or exports one user's sessions, memory records, and stored run payloads; it reports counts, never contents (§14.3 D8).
15. Runner protocol details beyond §14.1 (token, probes, and schema handling are decided there). (An MCP facade for harnesses that take tools only from MCP servers: decided, the tool route over MCP, §4.2, v0.3.)
16. Decided (2026-12-23): event systems authenticate with ServiceAccount tokens, Knative Eventing through its OIDC sender identity and Argo Events through a projected token, mapped onto `allowedCallers` (§6.3, §14.2 D6).
17. Decided (2026-12-27): a local read-only dashboard in the kubectl plugin, run timelines without payloads; an in-cluster mode with OIDC login and a Headlamp plugin later (§14.4 P4, P5).
18. Decided: the built-in catalog for v0.2 (2026-12-22, §3: universal patterns; national identifiers later, per country), and for v0.3 (2026-12-23) the guard interface `{allow, reason}` without redaction by model-based checks (§14.2 D8). Extending it: decided (2026-12-27), additions only as optional fields and catalog entries (§14.5 B4).
19. Decided (2026-12-27) per §14.4 P6–P10; the Redis index test (2026-12-28, Redis 8.2): per-index commands are refused across prefixes, `FT._LIST` and the shared `FT.DICT*` and `FT.CONFIG` are not, so the ACL denies them (§14.6 V11). Original question: long-term memory details: search ranking and result format, quotas per namespace, changing the embedding model of a filled memory (re-embedding), whether records get structured fields beyond text and kind, whether a Redis ACL user restricted to one key prefix can learn anything about other namespaces' indexes (`FT.INFO`, `FT._LIST`), and whether Valkey's search module is supported. For knowledge: a bulk import format and whether records get tags to filter searches.
20. Decided (2026-12-22): confidence is the joint probability of the option's tokens (§3); providers declare token probabilities (§5); examples stay inline, at most 20.
21. Nano runner: decided (§14.1): Go, the only built-in runner and the default from v0.1. Scores each release must reach: decided (2026-12-27, §14.5 B5).
22. Decided (2026-12-27, §14.5 B6): nano speaks the Anthropic Messages API natively (§14.1); the docs name no gateway product; one gateway size for all namespaces. Original question: model providers and gateways: how nano reaches Anthropic. Checked 2026-12-15 in the providers' documentation: Anthropic's OpenAI-compatible endpoint accepts `response_format` only as `json_schema` with `strict: true`, ignores `logprobs` and tool `strict`, rejects any temperature below 1 on newer models, and is "not considered a long-term or production-ready solution for most use cases"; Gemini's (`/v1beta/openai/`) supports structured output and tools, is in beta, and does not mention token probabilities; Azure OpenAI's v1 API (`/openai/v1/`) is GA, takes the deployment name as `model`, and the key in `api-key`. Further: the provider types and key headers, verified against each provider's API documentation; which existing gateways the documentation shows, after checking each against the gateway contract (token authentication, cost reporting, passing token probabilities through, honouring deadlines); and whether the generated gateway's replicas and resources can be set per namespace.
23. Decided (2026-12-23): the operator checks a StateStore on every change and every 10 minutes; no in-memory development store (§6.8, §14.2 D9).
24. `AgentTrigger` event sources: which event systems (authentication decided with #16). Event integrations in v0.3 are Knative Eventing and Argo Events posting to interfaces (§6.3); event sources on `AgentTrigger` stay a later candidate (§10).
25. Decided (2026-12-26): no implicit default profile; an Agent uses a profile only when it names one (§14.3 D6).
26. Decided (2026-12-22): a gate reports failing dependencies as Kubernetes Events on its Agent; the operator sets `Degraded` from recent Events (§8).

### 14.1 Decided for the internal demo (2026-12-15)

| # | Decision | Answers |
|---|---|---|
| 1 | Everything CrewKube ships is Go: operator, gate (also as model gateway), built-in runner (nano), Flow engine, kubectl plugin. Exceptions, each outside the request path: the Python client (`sdk/python`), the contract-proof runner in Python (§14.2 D1). (A Headlamp plugin in TypeScript would be a further exception; not planned, §14.4 P4.) | §14 #10, #21 |
| 2 | The operator uses the Kubebuilder layout on controller-runtime; controller-gen writes CRDs and RBAC; envtest and kind for tests. | |
| 3 | Gate and runner: the runner serves the four mandatory routes `/health/live`, `/health/ready`, `/v1/capabilities`, and `POST /v1/execute` on `127.0.0.1:8081`; the gate serves `/internal/models/{provider}/…` on `127.0.0.1:8082`. The tool route follows after the demo. | §14 #1 |
| 4 | Execution token: 256 random bits, opaque, held only in the gate's memory, valid while its run is active. | §14 #15 |
| 5 | Probes (amended): gate readiness = the gate is ready and the runner answers `/health/ready`; gate liveness checks the gate; the runner container's liveness probe goes through a gate path to the runner's `/health/live`, so a hung runner is restarted. | §14 #15, R15 |
| 6 | Schemas: the gate validates full JSON Schema 2020-12 with a Go library; the runner sends the schema as `response_format: json_schema` and repairs once. | §14 #15 |
| 7 | Default `ask`: `{prompt: string}` in, `{text: string}` out. | §14 #11, C04 |
| 8 | Caller tokens are verified locally against the cluster's issuer keys, audience `crewkube.com/<ns>`; the `TokenReview` fallback (one extra permission) comes with v0.1, not the demo. | §14 #3, R20, C07 |
| 9 | The operator creates and owns each agent's ServiceAccount; in v0.1 no Agent can choose another one. | R03 |
| 10 | Three guarantees, named separately: credential isolation, network containment (only the gate is reachable), runner sandboxing. The demo claims the first two; sandboxing is not claimed before a later release. | R01 |
| 11 | Demo provider: `openai-compatible`, a model in the cluster without a key, so the demo needs no model gateway; OpenAI with a key through the gateway follows in v0.1. Passthrough contracts are added per provider type. | §14 #22, R07 |
| 12 | CRD schema: interface schemas are stored as opaque JSON (`x-kubernetes-preserve-unknown-fields`) and checked by the operator with a status condition; `interfaces` is a list map keyed by `name` and `version`; defaults live only in the operator's effective configuration, never written back; no admission webhook in the demo. | R21 |
| 13 | Defaults: concurrency 4, timeout 60 s, request body 1 MiB, 1 replica; gate 50m CPU and 64Mi memory, runner 100m CPU and 128Mi memory for the demo; the final memory defaults come from the spike's measurements, against the §9 target. | R23 |
| 14 | Images and the Helm chart go to `ghcr.io/crewkube` (chart as OCI); while the repository is private, the demo loads images with `kind load`. The chart source lives in `charts/crewkube`. | |
| 15 | Go module `github.com/crewkube/crewkube`, latest stable Go. | |
| 16 | Nano speaks the Anthropic Messages API natively (official Go SDK) next to the OpenAI-compatible API; not needed for the demo, required for v0.1. | §14 #22 |
| 17 | Ports: `8080` serves interfaces, runs, discovery, and the token-free `/health/*`; metrics on `9090` `/metrics` (Service port `metrics`), admitted by the NetworkPolicy only from the monitoring namespaces set in the Helm chart. | §4.2, §7.1 |

### 14.2 Decided for v0.3 (2026-12-23)

Taken from the review of v0.2 and the v0.3 plan ([implementation-v0.3.md](implementation-v0.3.md)).

| # | Decision | Answers |
|---|---|---|
| D1 | The runner that proves the contract is a Pydantic AI runner in Python, in this repository under `runners/pydantic-ai/`, published as `ghcr.io/crewkube/runner-pydantic-ai` and tested with `make contract` in CI. It is an example for runner authors, not a CrewKube component; nano stays the default (§4.3, §5). | §13 Portability, §14.1 #1 |
| D2 | From contract `0.3` the gate accepts runners of its own minor version and the previous one; what a minor version adds is a capability the runner declares (0002 §6). | 0002 §6 |
| D3 | Sessions are stored in Redis in v0.3; PostgreSQL follows with the run store in v0.4 (§6.8). | §14 #12 |
| D4 | Trusted OIDC issuers for verified user tokens are set cluster-wide in the Helm chart's values (issuer URL, audience, username claim); interfaces opt in with `requireVerifiedUser` (§7.3). | §14 #4 |
| D5 | `OnDemand` scales to zero with KEDA: the HTTP add-on for synchronous calls, a metric of queued `AgentRun`s per agent from the operator for asynchronous runs. Knative Serving only on demand (§9). | §9 Execution modes |
| D6 | Event systems call with ServiceAccount tokens: Knative Eventing's OIDC sender identity, Argo Events with a projected token; the CloudEvent (`source`, `id`) pair is the idempotency key (§6.3). | §14 #16, #24 |
| D7 | The read-only Headlamp dashboard moves to v0.4; Grafana dashboards and `kubectl` columns cover v0.3 (§9). | §14 #17 |
| D8 | Guard agents answer `{allow, reason}`; model-based checks block or flag, never redact (§3). | §14 #18 |
| D9 | The operator checks a StateStore on every change and every 10 minutes; no in-memory development store (§6.8). | §14 #23 |
| D10 | Settings per model on the ModelProvider: `models[]` with `temperature` and `maxOutputTokens`, capped by the Agent's limits (§5). | Open since v0.1 step 10 |
| D11 | `AgentEvaluation` gets its own proposal 0004, drafted before v0.3 step 15 and decided by the user. | §14 #9 |
| D12 | When v0.3 runs late, `Flow` with the Argo adapter slips first, then `OnDemand` (§12). | §12 |

The example manifests are design illustrations and have not been validated against an implemented CRD.

### 14.3 Decided for v0.4 (2026-12-26)

The user took all twelve as recommended in `implementation-v0.4.md`.

| # | Decision | Settles |
|---|---|---|
| D1 | v0.4 is state and governance; the egress gateway, outside ToolProviders, egress in `AgentPolicy`, A2A, the gate's MCP and A2A adapters, artifacts, and the dashboard move to v0.5, each with a design pass (§12). | Scope |
| D2 | PostgreSQL through pgx v5, PostgreSQL 16 or later; schema `crewkube_<namespace>` and its role created by the database owner; the gate creates and migrates its tables; the operator refuses a role that reads another schema or creates schemas (`StoreNotIsolated`). | 0003 §4 |
| D3 | A StateStore of type `postgresql` serving `runs` moves new async runs there, without `AgentRun` objects; claims with `SKIP LOCKED`, events through `LISTEN/NOTIFY`; `kubectl crewkube runs` lists them through the gate; the operator counts queued runs with the store credential (§6.2). | §6.2 |
| D4 | Contract `0.4` specifies checkpoints; the gate implements them on the PostgreSQL run store; a test runner proves them; no shipped runner has the capability. | §6.1 |
| D5 | Long-term memory and knowledge on PostgreSQL (full-text, pgvector) first; Redis 8 after §14 #19; embeddings through a ModelProvider with the OpenAI embeddings API. | §6.9, #12, #19 |
| D6 | No implicit default `AgentProfile`. | #25 |
| D7 | One cost currency per cluster (Helm value); prices per million tokens on `ModelProvider.spec.models[].pricing`; `limits.budget.maxCost`; gateway-reported cost wins over the estimate. | §5, §6.4 |
| D8 | User erasure and export per namespace with `kubectl crewkube user erase|export` (a Job in gate `-erase` mode). | #14 |
| D9 | `Job` mode: one Job per async run, the gate in single-run mode; sync calls `405 SyncNotSupported`; concurrency = parallel Jobs; Jobs deleted after an hour. | §9 |
| D10 | `workload.runtimeClassName`, `RuntimeClassNotFound`, and an `AgentPolicy` rule `runtime.runtimeClassNames`; no sandbox installed by CrewKube. | §7.2 |
| D11 | Evaluation: OCI datasets and promotion gating by an `AgentPolicy` rule `evaluations.required`. | 0004 #3, #4 |
| D12 | Slip order: evaluation gating, then `Job` mode, then checkpoints. | Scope |

### 14.4 Decided for v0.5 (2026-12-27)

The user took all as recommended, with the dashboard changed to a local one.

| # | Decision | Settles |
|---|---|---|
| P1 | An interface schema marks an artifact field with an annotation (`format: crewkube-artifact`); the value is an object `{uri, mediaType, size, digest}`. The gate checks the digest and policies can cap the size. | §14 #8 |
| P2 | Artifact storage is a `StateStore` of type `s3` serving `artifacts`; no new kind. Artifacts expire with their run's retention. | §14 #8 |
| P3 | Callers download artifacts through the gate (`GET /v1/runs/{id}/artifacts/{name}`, same caller check and audit as the run); presigned URLs are opt-in. | §14 #8 |
| P4 | The dashboard is local: `kubectl crewkube dashboard` serves read-only, server-rendered Go pages on `localhost` with the viewer's kubeconfig (viewer's RBAC, no login, no in-cluster part, no new dependency). An in-cluster mode with OIDC login (impersonation) and a Headlamp plugin come later, on demand. | §14 #17 |
| P5 | The dashboard shows run timelines (status, tool calls, approvals, durations, cost), never payloads. | §14 #17 |
| P6 | Memory and knowledge search return `{text, kind, created, score}` the same way on every store, with an optional `minScore`. | §14 #19 |
| P7 | An optional `maxRecords` per AgentMemory, capped by an `AgentPolicy` rule; a full memory refuses saves with a clear error instead of dropping records. | §14 #19 |
| P8 | A memory's or knowledge's `embedding` cannot change once it holds records; change it by creating a new one. Re-embedding (`kubectl crewkube memory reembed`) later, on demand. | §14 #19 |
| P9 | No structured record fields beyond text and kind yet; knowledge records get `tags` to filter searches, and a JSON Lines bulk import (`{key, text, tags}` per line, upsert by key) through the editor API and `kubectl crewkube knowledge import`. | §14 #19 |
| P10 | Valkey is not supported for memory for now; revisit on demand. | §14 #19 |

### 14.5 Decided for v0.6, the v1beta1 API (2026-12-27)

The user took all six as recommended. Each can grow later without breaking the API.

| # | Decision | Settles |
|---|---|---|
| B1 | No `bedrock` or `vertex` provider type in v1beta1: providers that need signed requests are reached through an existing gateway with a `ModelProvider` of type `openai-compatible`, checked with the gateway contract tests (§5). Native types may come later as new enum values. | §14 #1 |
| B2 | Caller tokens are verified with the keys the gate reads from the API server (`/openid/v1/jwks`), which every Pod with API access reaches, and `TokenReview` when that fails; agent Pods must reach the API server. Verified on one managed cluster in the v0.6 security step (still open: [0008](0008-threat-model.md) S6). | §14 #3 |
| B3 | v1beta1 freezes the `source.oci` field (digest, `pullSecretRef`), not the artifact's media type. The gate accepts the draft type and a plain tar+gzip; once the format is final, it accepts both the draft and the final type for one release. | §14 #5 |
| B4 | The guard reply stays `{allow, reason}`; additions only as optional fields. National identifiers come as new catalog entries per country. | §14 #18 |
| B5 | A fixed CrewKube evaluation set as an `AgentEvaluation` (about 20 cases each for structured output, tool use, decisions, skills) runs before every release with a small local model and one hosted model. A release needs a pass rate of at least 0.9 on the hosted model and 0.7 on the local model, and at most 5 points below the previous release; first values set from the first run. | §14 #21 |
| B6 | nano speaks the Anthropic Messages API natively (§14.1). Provider types and key headers are checked against each provider's documentation and by the hosted-provider smoke before launch. The docs name no gateway product: they describe the gateway contract and its test suite. The generated model gateway's replicas and resources are one Helm setting for all namespaces; per namespace later, on demand. | §14 #22 |

### 14.6 Decided for the v0.5 implementation (2026-12-27)

The user took all twelve as recommended in `implementation-v0.5.md`.

| # | Decision | Settles |
|---|---|---|
| V1 | Slip order: the coding agent runner, then the dashboard, then the A2A adapter; the egress gateway, outside ToolProviders, and outside callers never slip (v1beta1 freezes their API). | Scope |
| V2 | The operator generates an egress gateway per namespace with an outside ToolProvider (the gate binary in egress mode, two replicas, audience `crewkube.com/<ns>/egress-gateway`); the gate names the ToolProvider, never a URL; the gateway holds the credential, refuses private, link-local, loopback, metadata, and cluster addresses after resolution, connects to the checked address, HTTPS only. OCI registries and StateStores outside the cluster stay out of v0.5. | §7.1 |
| V3 | `AgentPolicy` rule `egress.allowedHosts` (host patterns, optional ports, `enforcement`), checked by the operator against the ToolProviders an Agent uses and by the egress gateway at call time. Without a policy, any host an outside ToolProvider names. | §7.4 |
| V4 | The gate refuses model requests with provider-run or unknown tool types (`ServerToolNotAllowed`); an Agent opts in with `model.serverTools`; an `AgentPolicy` rule `models.serverTools` caps the list. | §5, §7.4 |
| V5 | A2A 1.0, JSON-RPC binding, `A2A-Version` sent; the Go SDK `a2aproject/a2a-go/v2`; run ID = task ID, context ID = session ID; the agent card only to authenticated callers. | §3, §4.2 |
| V6 | Interfaces as MCP tools at `/mcp`, MCP 2026-07-28 stateless, tool name `<interface>_<version>`, sync only, no sessions. | §4.2 |
| V7 | Callers outside the cluster: through an API gateway as a trusted caller, or directly with an OAuth 2.1 bearer token of a Helm-configured issuer (protected resource metadata, audience `crewkube.com/<ns>/<agent>`), admitted by `allowedCallers.issuer` with optional `groups`; the token's subject is the caller and a verified user. CrewKube creates no Ingress. | §7.3 |
| V8 | Artifacts with `minio-go` v7; `PUT /internal/artifacts/{name}`, `limits.maxArtifactBytes` (default 100 MiB), reads only of references in the run; object keys `<namespace>/<agent>/<runId>/<name>`. | §6.5, §14.4 P1–P3 |
| V9 | A Responses passthrough route for OpenAI-native runners (unless Codex still offers Chat Completions); Codex as an example runner; a guide only for a Claude Code runner. | §4.3 |
| V10 | The dashboard reads runs of a PostgreSQL run store through the gate, as a caller the viewer may request a token for; approvals are shown, not answered. | §9, §14.4 P4 |
| V11 | Memory on Redis only after a test shows that a prefix-limited user learns nothing of other namespaces' indexes; otherwise the ACL denies `FT._LIST` and `FT.INFO`, the gate keeps its own index list, and the StateStore check refuses a user that may call them. | §6.9, §14 #19 |
| V12 | Contract `0.5`: artifacts, the refusal of provider-run tools, the Responses route if V9 takes it; the gate runs `0.4` runners. | 0002 |

### 14.7 Decided for the v0.6 implementation (2026-12-29)

The user took all eight as recommended in `implementation-v0.6.md` (API review of 2026-12-29).

| # | Decision | Changes |
|---|---|---|
| W1 | `spec.callers` stays: the shorthand of the minimal Agent, not a compatibility field. | §2, implementation-v0.6.md outline |
| W2 | `spec.runner.harness` is removed; a custom runner is chosen by `runner.image`. A second built-in runner may add a field later. | §4.3 |
| W3 | The runtime contract becomes `1.0` with v1beta1; the gate runs runners one minor older, additions are capabilities, a breaking change needs `2.0`. | 0002 |
| W4 | The 1,000-agent benchmark: control plane on kind with KWOK-simulated nodes and Pods, data plane with 10 and 100 real agents; a real-Pod run on a rented cluster only on request. | §13 |
| W5 | The hosted-provider smoke and the evaluation set's hosted model: one provider's cheapest small model, on the release candidate only, with a key the user provides. | §13, §14.5 B5 |
| W6 | No outside security review before the first public release; own threat model, fuzzing, and scans first. | §7 |
| W7 | Slip order of phase 2: the real-Pod benchmark, then the backup and recovery e2e (its docs stay), then the gateway size setting. | implementation-v0.6.md |
| W8 | The operator and the flow engine run two replicas with leader election; the generated gateways already run two stateless replicas. | §8 |
