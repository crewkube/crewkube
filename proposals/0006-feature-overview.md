# CrewKube feature overview

Simple list of everything in the design. A version in parentheses names the release that added the feature; what each release built is in its implementation plan's Results.
Details: [0001-architecture.md](0001-architecture.md) and, for the kinds 4e–4i, [0003-resource-kinds.md](0003-resource-kinds.md). Kept current with each release.

Category: **agentic microservices**, task-focused AI agents behind versioned, typed service interfaces, next to ordinary microservices.

Rule: one agent needs no database, broker, workflow engine, or gateway. Levels: 1 core (nothing extra), 2 distributed (still nothing extra), 3 optional integrations. A lower level never requires a higher one. Target: first agent in five minutes on a cluster with model credentials and caller permissions prepared.

## Resources

1. `Agent`: one deployable agent (instructions, model, runner, skills, interfaces, tools, limits, workload).
2. `Skill`: a reusable skill; its content inline (description, instructions, files) or a digest-pinned OCI artifact (v0.2).
3. `Flow`: steps that call agents and services in order, in parallel, or after approval.
4. `FlowRun`: one execution of a Flow, with status and agent revision per step.
4a. `AgentPolicy` (v0.3): namespaced governance for agents (allowed models, limit ceilings, required guardrails); see 66a.
4b. `AgentMemory` (v0.4): long-term memory shared by the agents it grants access, partitioned per user or caller; see 31b.
4d. `ModelProvider` (v0.1): one connection to a model service per namespace; settings per model (`models[]`: `temperature`, `maxOutputTokens`) from v0.3; see 12g.
4c. `AgentKnowledge` (v0.4): shared knowledge, curated facts the same for every user, written by editors and read-only for agents; see 31c.
4e. `ToolProvider` (v0.2): one connection to an MCP server (A2A from v0.5): Service or URL, optional credential, `access`; agent tools pick one tool from it; see 34.
4f. `StateStore` (v0.3): one Redis (v0.3), PostgreSQL (v0.4), or S3 (v0.5) connection per namespace and purpose (`serves`: sessions, memory, runs, artifacts), own credential, checked by the operator for reachability and isolation on every change and every 10 minutes; see 31.
4g. `AgentTrigger` (v0.3): calls one agent interface on a cron schedule as its own caller, through a generated CronJob; see 30a.
4h. `InterfaceContract` (v0.3): a named interface with schemas per version, implemented by several Agents or Services; see 20.
4i. `AgentProfile` (v0.4): shared defaults for `model`, `runner`, `limits`, `workload`; an Agent names at most one; see 66.
5. `Application`: optional grouping of agents, only for combined status.
6. `AgentRun`: how the default run store keeps async runs (status, input, and output; low volume, numeric limits); the API is HTTP. The gate may access only its namespace's `AgentRun` objects, never Secrets.

## Run

7. Each agent becomes its own Deployment, Service, and ServiceAccount. Each workload revision mounts immutable effective configuration.
8. Every agent Pod has two containers: the runner and the CrewKube gate.
9. One runner per agent; agents with different runners can be mixed.
10. Default: the built-in runner nano (Go, no agent framework); you only name the model.
11. Bring your own model: Anthropic, OpenAI, Gemini, Azure OpenAI, and OpenAI-compatible servers (local models, gateways); bring your own agent: other frameworks as runner images.
12. Harness-agnostic: another harness needs only an adapter, packaged as a runner image (supported from v0.3, after contract tests). The runner that proves the contract is a Pydantic AI runner in Python (`runners/pydantic-ai/`, v0.3), an example for runner authors; later candidates: LangGraph, CrewAI, OpenAI Agents SDK, or Claude Agent SDK. From contract 0.3 the gate also accepts runners one minor version older; contract `1.0` froze with the v1beta1 API in v0.6, and the gate runs `1.x` runners only (0001 §14.7 W3).
12a. Runner protocol on `127.0.0.1:8081`: mandatory `GET /health/live`, `GET /health/ready`, `GET /v1/capabilities`, `POST /v1/execute`; optional `POST /v1/execute/stream`, `POST /v1/executions/resume`. Probes reach the runner through the gate.
12b. Per-run execution token: the runner sends it on every model and tool call; the gate attributes calls to the run and refuses calls without a live token.
12c. Gate internal endpoints on a separate loopback port: provider-specific model passthrough (token swapped for the real key) and one tool route for MCP, HTTP, and peer tools, with argument validation in the gate.
12h. Tool route over MCP (v0.3): the gate also offers the tool route as an MCP server on its loopback port (`/internal/mcp`, tools only, no session ID), for harnesses that take tools only from MCP servers; same tools, token, checks, budget, and audit as the HTTP route; one connection per execution with its token.
12d. Built-in runner is generic (YAML only, no code): one static Go binary, many concurrent runs per container; output schema sent as the response format with one repair, gate validation authoritative.
12e. Gate = infrastructure runtime, runner = intelligence runtime; the runner has no database, session manager, credential store, authorization, scheduler, or workflow engine.
12g. Model providers and gateway (v0.1): Agents hold no model endpoint or key; `model.provider` names a namespaced `ModelProvider` (type, optional URL, credential, optional `access`; no cluster-scoped variant). The operator generates a minimal model gateway per namespace (gate binary in gateway mode: checks the gate's SA token, swaps in the key, forwards unchanged, streams, metrics); in-cluster providers without a key are called directly. Only the gateway has internet egress. Advanced gateways through `type: openai-compatible` and a gateway contract (served model recorded v0.2, one retry owner, logprobs, `no-store` for user runs, cost v0.4).
12f. Nano runner (v0.1): the framework-free built-in runner, used when the Agent names no `runner.image` (`runner.harness` was removed in v0.6, 0001 §14.7 W2); two model protocols (OpenAI-compatible and Anthropic Messages), JSON Schema output with one repair attempt, a tool loop through the gate, decisions with token probabilities, sessions and skills; never native provider APIs, planning, local tools, code execution, or checkpoints. Reference implementation of the runtime contract; the default and only built-in runner from v0.1 (the Pydantic AI runner of item 12 is an example custom runner, not built in).
13. Decision interfaces: `decision.options` (with descriptions) instead of `outputSchema`; generated schema with `decision`, optional `reason`, `confidence`, `unsure`; one model call without tools; few-shot `examples`. From v0.2: confidence only from token probabilities from verified provider, model, and output-mode combinations using native JSON output; `minConfidence` + `whenUnsure`, refused on models without token probabilities (`ConfidenceUnsupported`); per-option metrics; Flow routes checked against the options; adding an option needs a new version. Small local models (e.g. Qwen3 4B on Ollama or vLLM) through a `ModelProvider` of type `openai-compatible`; model requests go to the configured server.
14. Execution modes: `Deployment` (default), `OnDemand` with scale to zero through KEDA (v0.3: HTTP add-on for synchronous calls, queued `AgentRun`s from the operator for asynchronous runs), `Job` per run (v0.4).
15. Scaling on active runs and queue depth, not only CPU.
16. Immutable revisions: spec hash, image digests, model, skill digests, tool versions; every run records its revision.
17. A configuration change (including a used Skill) restarts only the affected agents.
18. An invalid configuration keeps the running agent unchanged.
18a. Minimal Agent: instructions, model, callers; default interface `ask`/`v1` when none is declared. `callers` is refused when `interfaces` is set.
18b. Graceful shutdown: drain within a grace period; unfinished async runs end `Interrupted`.
18c. Conditions add `Degraded`; liveness and readiness never depend on model providers.
18d. Backpressure: max concurrency, bounded async queue, `503`/`429` with `Retry-After`, retries with jitter, circuit breaker per model endpoint.
18e. Runner capabilities split into required and optional; an unsupported required capability blocks rollout.

## Call

19. Plain HTTP and JSON: `POST /v1/interfaces/{name}/{version}`; the body is the input, the response the output; caller token, user context (`Crewkube-User`), budget, and call chain in headers; errors as RFC 9457 problem details.
20. Named, versioned interfaces with input and output JSON Schema (2020-12), inline in the Agent or from an `InterfaceContract` (v0.3); every implementing Agent checks compatibility against its own last applied schemas; Flow routes over one contract share its output schema.
21. Incompatible changes to an existing interface version are refused; publish a new version instead.
22. Discovery: `GET /v1/interfaces` and a generated OpenAPI document.
22a. Interface catalog (v0.2): the operator keeps an OpenAPI document of every Agent's interfaces (one ConfigMap `crewkube-catalog-<agent>` per Agent); `kubectl crewkube catalog` merges them into one document and prints it, optionally per Application, for a developer portal such as Backstage. No callers or payloads.
23. Stable error codes (for example `InvalidInput`, `Forbidden`, `BudgetExceeded`, `DeadlineExceeded`).
24. Optional instructions per interface.
25. Schemas guarantee structure, not correctness; evaluation measures correctness.
25a. Guardrails per interface, enforced by the gate: built-in checks (secrets, PII, size) and CEL rules on input and output (v0.2); guard agents (`{allow, reason}`, never redacting) for model-based checks and tool-result checks (v0.3); `block`, `redact`, `flag`; no `Guardrail` kind, required sets come from `AgentPolicy`.
26. Every call is a run with an ID (`Crewkube-Run-Id`).
27. Sync (v0.1) and async (v0.2): `Prefer: respond-async` returns `202` and a run; status, output, and cancel under `/v1/runs/{id}`.
28. Idempotency keys deduplicate async runs.
28a. Run timeline: status changes, tool calls (no payloads), approvals, and peer run IDs in order with times; stored with async runs, in traces for sync runs.
28b. Run events (v0.3): `GET /v1/runs/{id}/events` streams an async run's timeline (SSE) and then its result; `Last-Event-ID` resumes; served by any replica from the run store.
29. A started async run that loses its worker is marked `Interrupted` with its recorded tool calls. Sync runs have no stored outcome. Resuming requires runner checkpoints or an external durable engine.
30. Events: CloudEvents over HTTP from Knative Eventing (OIDC sender identity), Argo Events (projected token), or KEDA consumers, each calling as a ServiceAccount named in `allowedCallers`; the event source and ID deduplicate within the caller, interface version, and run retention window. No own broker.
30a. Schedules (v0.3): `AgentTrigger` with `schedule`, `timeZone`, target interface, input (literal or `"${expr}"` over `trigger.scheduledTime`), `overlap: Skip|Allow`; idempotency key per scheduled time; callers allow it with `trigger: <name>`; event sources and Flow targets later.
31. Sessions (v0.3): per-interface `session` settings; the gate keeps history in the namespace's `StateStore` serving `sessions` (Redis in v0.3, PostgreSQL from v0.4), the runner stays stateless; owner = user from the user context or the calling service; `SessionNotFound` for others; one turn at a time (`SessionBusy`); `If-Match` against duplicate turns; only successful turns appended; tool results not kept; TTL, `maxTurns`, `maxHistoryTokens`; `/v1/sessions` to read and delete; one interface version per session; not passed to peers or Flow steps.
31a. Session additions (v0.3): `owner: caller` for group conversations (a trusted front end owns the session, each turn carries the speaking user); optional `stateSchema` for up to 8 KiB of validated state carried between turns, omitted from invocation responses and available to the owner through the session API.
31b. Long-term memory (v0.4): `AgentMemory` with `partition` (user, or caller only in runs without a user context), `search` (fulltext or vector), retention, and guardrails on every save; access needs both the memory's `access` and the Agent's `memory`; the gate serves `<name>_search`, `_save`, `_forget` as tools and sets the partition itself, so the model can never name another user; records carry provenance; owners read and delete their records under `/v1/memory/{name}`; store: the `StateStore` serving `memory`, PostgreSQL or Redis 8+ (Query Engine, persistence, `noeviction`, checked by the operator). No shared partition, auto-recall, or extraction yet.
31c. Shared knowledge (v0.4): `AgentKnowledge` with `editors` (ServiceAccounts of a sync job or editing tool) and `access`; agents get only `<name>_search`; editors write records by stable `key` (idempotent imports) at `/v1/knowledge/{name}/records/{key}` through any using agent's gate; guardrails and provenance on every write; `maxRecords`, optional TTL; same store and search as memory. Four layers: working memory (run), session (conversation), memory (user or caller, agent-written), knowledge (everyone, curated). No document ingestion; agent proposals with approval later.
31d. Streaming (v0.3) with sessions: text deltas, then the validated output.
32. Flows: always asynchronous.
33. Callable from services, CronJobs, CI, event systems, and any workflow engine.

## Tools

34. A tool points to exactly one target: another agent, one HTTP operation of a Service (inline `serviceRef`, `method`, `path`, `inputSchema`, optional `outputSchema`), one tool of a `ToolProvider` (MCP from v0.2, A2A from v0.5), or a local function. MCP servers are never written inline in the Agent.
35. The agent sees only the tools it declares; the gate forwards every non-local call.
35a. Tool search (v0.3): above `toolSearch.threshold` declared tools, the model sees only pinned tools plus gate-served `tools_search` and `tools_call`; search covers declared tools only; works with every runner.
35b. Tool approval (v0.4): `tools[].approval` (`approvers`, `timeout`); the gate holds the call and sets the run `AwaitingApproval`; approvers answer through `/v1/runs/{id}:approve` or `:reject`; a rejection or timeout reaches the runner as a tool result; async runs only; long waits belong in Flow approval steps.
35c. A2A tools (v0.5): a `ToolProvider` with `protocol: a2a`; a tool picks one skill, with required `inputSchema` and optional `outputSchema`; the credential is the ToolProvider's; outside URLs only through the egress gateway.
36. Large data moves as artifact references (object storage), not inline JSON (v0.5).

## Skills

37. Open Agent Skills format (`SKILL.md` plus reference files).
38. Shared across agents; runners declare the skill formats and capabilities they support.
39. Operator validates the skill on apply, records a content digest and its users, checks `requires.tools` against each Agent, and mounts skills read-only.
40. Built-in runner loads instructions and reference files on demand (`load_skill`); a skill with scripts needs `ignoreScripts: true` on the Agent.

## Flows (v0.3)

41. Steps: agent call, service call, or approval.
41a. Patterns: chaining (`dependsOn`, `when` as check), routing (`route` step: CEL `on`, `cases`, `default`; one target called, its output is the step's), parallel (independent steps; votes via `forEach`), orchestrator-workers (`forEach` over a planner's list with `maxItems`, `maxParallel`, `continueOnError`; combinable with `route`), evaluator-optimizer (`evaluate`: evaluator call or CEL-only `accept`, `feedback`, `maxAttempts`, `onExhausted: fail|useLast`). All bounded; failure reasons `NoRoute`, `TooManyItems`, `NotAccepted`. Model-decided orchestration stays an agent with peer agents as tools.
42. `dependsOn` for order and parallelism; `when` conditions and inputs in CEL: conditions are plain CEL, an input value written exactly `"${expr}"` is evaluated and keeps its JSON type, other values are literals.
43. Timeouts, retries, and a stable idempotency key per step (prevents duplicates only where the receiver deduplicates).
44. Approval pauses a run (for days if needed); approvers controlled by Kubernetes RBAC.
45. Start with `kubectl` (FlowRun) or over HTTP.
46. Default engine for small DAGs only, with hard limits (20 steps, 100 active runs per namespace, 256 KiB output, 7 days retention); no database.
47. Engine replaceable through an adapter: Argo Workflows (v0.3), Temporal and Dapr Workflow later.
48. Only bounded repetition (`forEach`, `evaluate`); no open loops, sub-flows, or compensation in the default engine. Engines refuse step fields they cannot map (`UnsupportedStep`).

## Security

49. Enforcement independent of the runner: the gate owns the Service port; the runner listens on loopback only; an ingress NetworkPolicy admits only the gate's ports.
50. Credentials (model keys, tokens) only in the gate container; direct network reachability is governed by Pod-level network policy and destination authentication.
51. Each agent and each flow has its own identity (ServiceAccount).
52. Callers must be on an allowlist (`allowedCallers`: ServiceAccount, peer agent, agent selector, flow, or trigger; selectors, Flows, and triggers arrive with governance, Flows, and `AgentTrigger`), checked by the receiving gate. Callers send a projected ServiceAccount token with the namespace audience `crewkube.com/<namespace>`; `kubectl crewkube call` (v0.1) calls an agent by hand.
53. End-user identity: user context (`Crewkube-User`, optional issuer and token headers) with the username, trusted only from callers with `assertsUser` (v0.2); verified OIDC tokens against issuers set in the Helm chart's values, required per interface with `requireVerifiedUser` (v0.3).
54. User context passed unchanged to tools and peer agents; never in the prompt or default telemetry. Service and MCP targets receive a token with their own audience, so they can verify the calling agent before checking whether that agent is trusted to assert users.
55. Distributed budgets over the whole call tree (duration, depth, agent calls, tool calls, model calls, tokens), carved out per child call (by default an equal share of what remains, subject to rounding and remaining capacity; a tool can declare a fixed share); a call back to an agent already in the chain is refused (`CallCycle`).
56. Request isolation: no data carries over between requests; parallel requests cannot see each other; no per-request state in global variables.
57. Default-deny egress NetworkPolicy; agent Pods never reach the internet; only the generated model gateway gets HTTPS, for providers outside the cluster; a generated egress gateway per namespace for ToolProviders outside the cluster, holding their credentials, enforcing allowed hosts, and refusing private and cluster addresses (v0.5, 0001 §14.6 V2).
58. Restricted Pods (non-root, read-only filesystem); skills mounted read-only; optional sandbox runtime class.
59. Audit trail from runs: caller, user hash, revision, tool calls.
59a. Runner trust tiers; generated code needs a sandbox runtime class.
59b. A Secret is usable only if its annotation `crewkube.com/usable-by` names the ModelProvider, ToolProvider, StateStore, or Skill that uses it as a pull secret (same under `kubectl` and GitOps); direct applies are also checked against the author's own permissions.
59c. SSRF protection in the gate; call chain against confused deputies; per-namespace quotas.

## Operations

60. Status conditions: `ResolvedRefs`, `WorkloadReady`, `Ready`, `Degraded`, and `PolicyCompliant` (v0.3).
61. OpenTelemetry traces and metrics (GenAI conventions); usernames at most hashed.
62. GitOps-ready: files can be applied in any order.
63. Helm chart from v0.1.
64. Standard gate metrics; no run IDs or usernames as Prometheus labels; gate memory target ≤ 32 MiB.
65. `AgentEvaluation` in v0.3 as Job or CI step, using existing evaluation libraries.
66. Configuration precedence: platform defaults < `AgentProfile` (v0.4) < Agent, field by field, lists and schemas never merged; an `AgentPolicy` is a ceiling. One chart role for now, `crewkube-author` (every kind, no `AgentRun` reads); a separate policy admin role later, if needed.
66a. `AgentPolicy` (v0.3, namespaced): model allowlist, limit ceilings, required guardrails, session TTL ceiling; tool approval in v0.4, egress in v0.5. Evaluated by the operator, enforced by the gate; most restrictive wins; each static rule declares `enforcement: Hard` (refuse changes, suspend violating agents) or `Soft` (report only); policy changes hot-reload into the gate without restarts; never grants access. `ClusterAgentPolicy` later.
67. Application: grouping, organizational ownership labels, and dependencies. Metrics and cost summaries depend on available source data. The Application owns no Kubernetes objects.
68. Catalog via labels (`crewkube.com/domain`, `team`, `owner`).
69. `kubectl get` columns (ready, revision, endpoint, users) and ready-made Grafana dashboards for gate metrics (v0.2).
70. Optional read-only dashboard, `kubectl crewkube dashboard` (v0.5; Go, served on `localhost` with the viewer's kubeconfig): agent graph, agent detail, skills, Flows with pending approvals, and run timelines; uses the viewer's RBAC, shows no payloads, has no state of its own. An in-cluster mode with OIDC login and a Headlamp plugin later, on demand.

## Not built by CrewKube

LLM gateway, vector database, message broker, advanced workflow engine, secrets management, service mesh, monitoring backend, dashboard platform, reasoning framework, sandbox infrastructure, visual editor. CrewKube integrates them.

## Roadmap

The releases and their scope: [0001 §12](0001-architecture.md#12-roadmap); one plan per release: [index](index.md#implementation-plans).

## Open decisions

See [0001 §14](0001-architecture.md#14-open-decisions), the one numbered list.
