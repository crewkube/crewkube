# Implementation plan: v0.6

How CrewKube gets from v0.5 to **v0.6, the stable platform**: the API checked once more and frozen as `crewkube.com/v1beta1`, high availability, security verification, benchmarks, a release evaluation set, and backup and recovery. The scope is the outline below, with the decisions of 0001 §14.5 (B1–B6); every acceptance row of 0001 §13 is the definition of done.

The [development cycle, test levels, and definition of done of v0.1](implementation-v0.1.md) apply unchanged: every step passes `make check` and a full e2e (`make e2e-parallel`) before it is pushed.

## Outline (2026-12-27)

The outline this plan started from (about 8–10 steps; it needs a cluster large enough for 1,000 agents, see D4), step 1 as corrected by D1.

| # | Step | Builds |
|---|---|---|
| 0 | API review | Every kind and field once more: names, defaults, CEL rules, status conditions and reasons; the list of breaking changes, settled before any code |
| 1 | `crewkube.com/v1beta1` | Rename the API version everywhere (types, CRDs, webhook, chart, samples, blueprints, tests, docs, assistant skill); drop `v1alpha1` completely: nothing to convert without outside users, so no conversion webhook and no served or stored `v1alpha1`; remove fields and behavior kept only for compatibility with earlier internal versions (for example `runner.harness`, which accepts only `nano`; `spec.callers` stays as the shorthand of the minimal Agent, 0001 §14.7 W1). `v1beta1` is the CRDs' API version, separate from the product's release version |
| 2 | Breaking changes from step 0 | One commit per change, each with its tests |
| 3 | High availability | Operator, flow engine, and model gateway with several replicas; e2e: one replica killed during calls and runs |
| 4 | Security verification | Threat model, review of the gate, tokens, NetworkPolicies, RBAC; fuzz tests on the gate's inputs; govulncheck and image scans in the release; caller token verification on one managed cluster (B2); decide on an outside review |
| 5 | Benchmarks | 0001 §13 row **1,000 agents**: 10, 100, 1,000 agents idle and loaded; operator CPU and RSS, API reads and writes, reconcile lag, gate CPU and RSS, p95/p99 gate-added latency, startup, configuration fan-out, provider outage, rolling updates; measured usage separate from requests. Needs a real cluster, not kind on WSL |
| 6 | Fixes from the benchmarks | Whatever step 5 finds |
| 6b | Release evaluation set | The CrewKube `AgentEvaluation` set of 0001 §14.5 B5 (structured output, tool use, decisions, skills), run with a small local and one hosted model; first thresholds set from the first run; the release workflow refuses a release below them |
| 6c | Model gateway size | Replicas and resources of the generated model gateway as one Helm setting (B6) |
| 7 | Backup and recovery | Docs: CRs through GitOps, PostgreSQL and Redis stores, restore order; e2e: restore a store and resume |
| 8 | Release v0.6 | All of 0001 §13 green, docs, full `make check e2e smoke` plus a hosted-provider smoke, tag after the user's OK |

## API review (2026-12-29)

What was checked: every kind in `api/v1alpha1/` (16 kinds, every field, default, CEL rule, list type, status field and condition), the operator's checks behind them, the open decisions of 0001 §14, and what 0001 §9 says about v1beta1 (it replaces v1alpha1 without conversion; fields kept only for compatibility are removed).

**Quality.** v0.5.0 is released (draft). The release candidate passed `make check`, the full e2e (55/55 and 77/77 in two clusters), and the smoke test. The API holds up: every kind has a clear owner, every reference is by name in the namespace, CEL rules cover the one-of choices and cross-field rules, and defaults live in the operator's effective configuration rather than in the stored objects. The review found no design gap, only the cleanups below and eight choices for the user.

**Findings to fix (no decision needed).** Each lands in step 2.

| # | Finding | Where |
|---|---|---|
| F1 | An Agent's name is not bounded. Its Service is named after it and OnDemand adds `<agent>-pods`, so a name over 58 characters, or one starting with a digit (Services need a DNS-1035 label), passes admission and then fails in reconcile. Flow (58), AgentTrigger (52), and AgentEvaluation (40) already have such a rule | CEL on `Agent.metadata.name`: at most 58, DNS-1035 label |
| F2 | `AgentRun.status.revision` holds the configuration digest, while `Agent.status.revision` is the revision number and the digest is `Agent.status.configDigest` | Rename to `AgentRun.status.configDigest`; `FlowRun` step `revisions` likewise if it holds digests |
| F3 | Release history in field docs, which `kubectl explain` and the API reference show: `redis (v0.3), postgresql (v0.4)`, `a2a from v0.5`, and similar | Remove every release number from `api/` docs |
| F4 | Stale or misplaced docs: the `SessionsRule` comment sits on `ApprovalsRule`; `PolicyViolation.rule` lists three of the seven rules; `ApplicationSpec` says "empty on purpose" but has `description` | Fix the comments |
| F5 | A Service tool's `serviceRef.port` takes a number only; a ToolProvider's `serviceRef.port` and a Flow step's `port` take a number or a name | `IntOrString` on the tool target too (a widening: every valid object stays valid) |
| F6 | Lists without a list type (`skills.requires.tools`, `steps[].dependsOn`, `Application.status.unresolved`, the approvals rule's lists use `set` but most string lists do not). The list type decides how server-side apply merges two writers' lists, and it cannot change compatibly once frozen | `listType=set` on every string list of unique names, `atomic` on the rest, chosen field by field |
| F7 | Strings without a length bound (`Skill.instructions`, the memory and knowledge `embedding` provider and model). CEL cost estimates and etcd size depend on bounds | A `MaxLength` on each |
| F8 | A guard agent's `interface` and `version` have only a length limit; every other interface reference has the name and version patterns | The patterns |
| F9 | The Helm chart's values are API too (`userIssuers`, `egressGateway.*`, `clusterDomain`, gateway sizes), and the annotations (`crewkube.com/usable-by`, `crewkube.com/run-requested`) and `Crewkube-*` headers are frozen with it | Checked in step 0 and named in the reference as stable; no change found |

**Found and kept.** These follow common Kubernetes API advice only loosely, and each was weighed against the churn of changing it:

- Floating-point fields (`minConfidence`, `minScore`, `temperature`, the evaluation shares) need `allowDangerousTypes`. They are bounded fractions that users write as numbers; strings or per-mille integers would make every example harder to read.
- Maps keyed by name (`decision.options`, `route.cases`, `Skill.files`, `AgentRun.status.approvals`): the key is the identity, order does not matter, and server-side apply merges maps by key.
- Two approval shapes: a Flow's approvers are Kubernetes users and groups who edit the FlowRun, a tool's approvers are callers who answer through the gate's run API. They reach different APIs, so they name different identities.
- Status without conditions on AgentMemory, AgentKnowledge, AgentPolicy, and AgentProfile: their problems show on the Agents that use them. A `Ready` condition can be added later without breaking anything.

## Before step 1: decisions

All eight were decided by the user on 2026-12-29 as recommended here; they are recorded in 0001 §14.7 (W1–W8).

| # | Decision | Recommendation |
|---|---|---|
| D1 | `spec.callers`: the outline named it as a compatibility field to remove | **Keep it.** It is not a leftover: it is the shorthand that makes the minimal Agent three fields (instructions, model, callers; Review 2), and blueprints and the getting-started pages use it in 11 places. The CEL rule against using it with `interfaces` stays. The outline's step 1 text is corrected |
| D2 | `spec.runner.harness` accepts only `nano` (any other value is `UnsupportedRunner`), and a custom runner is chosen by `runner.image` | **Remove `harness`**: `runner: {image}`. A second built-in runner later can add a field then, compatibly |
| D3 | Runtime contract version with v1beta1 | **Contract `1.0`**: the contract freezes with the API, so runner authors outside the project get the same promise. The rule stays: the gate runs runners one minor older, additions are capabilities; a breaking change needs `2.0`. A new major version has no older minor, so the `1.0` gate runs `1.x` runners only; the example runners move to `1.0` |
| D4 | The 1,000 agents benchmark (step 5) needs about 125 GiB of Pod memory at today's requests: far beyond kind on WSL, and you did not want your K3s used for tests | **Split it.** Control plane at 1,000 agents on kind with [KWOK](https://kwok.sigs.k8s.io/) (simulated nodes and Pods: the operator, the API server, reconcile lag, fan-out are real; fits on WSL); data plane (gate CPU, memory, added latency, cold starts) with 10 and 100 real agents on kind. A run with 1,000 real Pods on a rented cluster for a few hours only if you want the number before the launch |
| D5 | The hosted-provider smoke (step 8) and the release evaluation set's hosted model (step 6b) need an API key and cost money | **One provider, the cheapest current small model, run only on the release candidate**: a few cents per run. You provide the key as a repository secret or locally; nothing runs without it |
| D6 | An outside security review (step 4) | **Not before the first public release.** Our own threat model, fuzzing, and scans in step 4; an outside review once there are users who depend on it |
| D7 | What slips first if v0.6 runs long | The real-Pod 1,000-agent run (D4), then backup and recovery e2e (docs stay), then the model gateway size setting. The API steps (1, 2) and security (4) never slip |
| D8 | The flow engine and the egress gateway under high availability (step 3) | **Operator and flow engine with leader election and two replicas** (the flow engine already elects a leader); the model and egress gateways are stateless and already run two replicas; e2e kills one replica of each during calls |

## Steps

| # | Step | Builds | Tests it adds |
|---|---|---|---|
| 0 | API review and plan | This plan; the decisions recorded in 0001 §14.7 (W1–W8); outline step 1 corrected per D1 | — |
| 1 | `crewkube.com/v1beta1` | `api/v1beta1/` replaces `api/v1alpha1/` (types, CRDs, webhook paths, chart, samples, blueprints, tests, docs, assistant skill, golden files); no `v1alpha1` served or stored; D2 | Every existing test on the new version; e2e: a `v1alpha1` object is refused (no such version) |
| 2 | Breaking changes and fixes from step 0 | F1–F8 and D3 (0002 at `1.0`), in two commits: the API fixes, the contract | envtest per CEL rule; unit: `RunsRunner`, a `0.5` runner refused; contract tests: nano and the Pydantic AI example at `1.0` |
| 3 | High availability | Per D8 | e2e **High availability**: a replica of the operator, flow engine, model gateway, and egress gateway killed during calls and runs; no call lost beyond its retry, no run stuck |
| 4 | Security verification | Threat model ([0008](0008-threat-model.md)), review of the gate, tokens, NetworkPolicies, RBAC; Go fuzz tests on the gate's inputs (JSON bodies, headers, schemas, artifact references, MCP and A2A messages); govulncheck and an image scan in the release workflow; caller token verification on one managed cluster (B2) | Fuzz targets kept in the repo; release workflow fails on a known high vulnerability |
| 5 | Benchmarks | Per D4: a benchmark harness under `test/bench/`, results and bounds in the docs | The harness, repeatable with one make target |
| 6 | Fixes from the benchmarks | Whatever step 5 finds | As each fix needs |
| 6b | Release evaluation set | B5: about 80 cases as `AgentEvaluation`s, a small local and one hosted model (D5), thresholds from the first run; the release workflow refuses a release below them | The set itself, run in the release workflow |
| 6c | Model gateway size | B6: replicas and resources of the generated model gateway as one Helm setting | envtest: the setting reaches the Deployment |
| 7 | Backup and recovery | Docs: resources through GitOps, PostgreSQL and Redis stores, restore order | e2e: a store restored, runs and memory readable again |
| 8 | Release v0.6 | Docs, upgrade notes (reapply with `crewkube.com/v1beta1`, the changes of step 2; an existing cluster's CRDs keep `v1alpha1` in `status.storedVersions`, which the API server will not drop by a CRD update, so the notes give the order: export, delete the CrewKube resources and CRDs, install, reapply), full `make check e2e smoke` plus the hosted-provider smoke, tag after the user's OK | Full test suite on the release candidate |

Step 1 comes first, then 2; 3, 4, 5, 6b, 6c, and 7 are independent of each other; 6 needs 5. Per D7, the real-Pod benchmark slips first.

## Risks

| Risk | Mitigation |
|---|---|
| The rename touches nearly every file; a missed `v1alpha1` shows only at runtime | One mechanical commit, then `grep -r v1alpha1` must be empty outside the history; full e2e |
| A frozen API with a mistake in it | Step 0's review; after v1beta1, changes follow the deprecation policy (0001 §9) |
| KWOK numbers differ from a real cluster | KWOK measures the control plane only; the data plane is measured on real Pods; the docs say which is which |
| Fuzzing finds more than one step can fix | Findings ranked; security fixes before the release, the rest as issues |

## Results

| Step | Result | Tests |
|---|---|---|
| 0 | This plan: F1–F9, D1–D8 decided and recorded (0001 §14.7 W1–W8), outline step 1 corrected (D1). | — |
| 1 | `api/v1alpha1` moved to `api/v1beta1`, every reference renamed (types, CRDs, webhook paths, chart, samples, blueprints, tests, docs, assistant skill); no `v1alpha1` served. Third-party groups keep their versions (Argo `argoproj.io/v1alpha1`, KEDA `keda.sh/v1alpha1`): a blind rename had changed them too. D2: `runner` is `{image}` (required), `UnsupportedRunner` gone. Upgrade note for step 8: existing CRDs keep `v1alpha1` in `storedVersions`. | envtest **API version** (`v1alpha1` refused, `v1beta1` accepted); make check 0 issues; full e2e a 55/55, b 77/77 |
| 2 | F1: CEL on `Agent.metadata.name` (at most 58, DNS-1035 label). F2 changed to a docs fix: `revision` means the configuration digest in every run record (AgentRun, the HTTP run view, audit, memory and session provenance, flow steps), and only the Agent's status has a number beside its `configDigest`; renaming it everywhere would touch stored data for nothing, so the field docs now say what it holds. F3: no release numbers or private proposal references in `api/` docs (`kubectl explain` showed them). F4 comments. F5: a Service tool's `serviceRef.port` takes a number or a name (`servicePort`, shared with the ToolProvider). F6: `listType=set` on the string lists of unique names (guardrail words and patterns, issuer groups, allowed hosts, RuntimeClasses, `dependsOn`, skill tools and files, Application `unresolved`); lists of objects stay atomic, the default. F7: bounds on skill instructions (128 KiB) and the embedding's provider and model. F8: name and version patterns on a guard's interface. D3: contract `1.0`, `protocol.RunsRunner` (same major, own or previous minor), the Pydantic AI example ends an execution with `ServerToolNotAllowed` like nano. | make check 0 issues; contract: nano, and the Pydantic AI example as a process (`make contract COMMAND=…`; the image test needs a Linux Docker host, CI runs it) |
| 3 | Operator and flow engine default to two replicas with leader election and `LeaderElectionReleaseOnCancel` (the next leader takes over at once, not after the lease), a 3 s `preStop` sleep so no call reaches a stopping Pod, and chart PodDisruptionBudgets (with two replicas or more); the model and egress gateways (already two replicas, in-process drain) get PodDisruptionBudgets. Found: after a chart upgrade the old leader keeps reconciling with the old flags for a few seconds; it converges once the new leader resyncs, so e2e waits for a new leader after each redeploy (`redeploy`). The operator writes issuer keys only once the issuer answers, and the kubelet brings them to the gate within about a minute. | e2e: operator leader stopped during a webhook-checked change and an Agent change; flow engine leader stopped while its endpoint is read, then a new run started and approved; model and egress gateway replica stopped during four calls each; all succeed |
| 4 | Threat model `proposals/0008-threat-model.md` (assets, actors, boundaries with their controls and tests, what is left to the cluster operator). Review of the gate, tokens, NetworkPolicies, and RBAC; findings S1–S6 there (S1–S3 fixed, S4 and S5 accepted and documented, S6 open: it needs a managed cluster). The release runs govulncheck and a Trivy scan of the three images before it pushes anything (`make image-scan`); the install page says NetworkPolicy must be enforced. The step's e2e found a race the second operator replica made likely: the Job dispatcher counted running Jobs from the cache and, when it lagged a tick, started a run over the agent's concurrency; it now reads them uncached. | Fuzz targets `FuzzPublic`, `FuzzBudget`, `FuzzCallChain`, `FuzzArtifactReference` (seeds and found inputs run in make check; 5 min on the public routes and 1 min each on the others found S1 and S2, then nothing); schema unit cases for trailing data; unit: the Job dispatcher with a lagging cache |
| 5 | `make bench` (`test/bench/`, own kind cluster with maxPods 250, metrics-server, KWOK): 10 and 100 real agents with the fake model (latency against the model directly, gate and runner usage, time to Ready) and 1,000 Agents on KWOK nodes (time to Ready, one change's reconcile lag, generated objects, operator peak memory). Found: the shared catalog ConfigMap filled the 1 MiB limit at about 680 Agents (now one per Agent, owned by it), and the operator ran out of its 128Mi at 1,000 Agents (cache now restricted to generated objects without managedFields; limit 512Mi, peak measured 179 MiB). Results in install.md (Sizing). |
| 6b | `make release-eval` (`test/releaseeval/`): 80 cases (20 each for structured output, tool use, decisions, skills) in their own kind cluster, one evaluation at a time. First runs: hosted `gpt-6-luna` (OpenAI) 80/80 = 1.0; local Qwen3 1.7B on Ollama, CPU, 70/80 = 0.875 in 25 min (4B timed out on CPU). Baselines in `baseline.json`; a release needs B5's 0.9/0.7 and at most 5 points (hosted) or 10 points (local) below them: three local runs of the same code scored 0.875, 0.812, and 0.887. The first hosted run found nano failing every tool, skill, and decision call on OpenAI's reasoning models (they refuse `logprobs`, and tools at the default `reasoning_effort` in Chat Completions): nano now calls again without logprobs, and with `reasoning_effort: none` for tools. Both halves run in the release workflow before anything is pushed (secret `RELEASE_EVAL_API_KEY`). |
| 6c | Helm value `modelGateway` (`replicas`, `resources`) as the operator flag `--model-gateway` (JSON); zero values keep 2 replicas, 50m, 64Mi. Envtest: the suite sets resources and the gateway Deployment carries them. Documented in the ModelProvider reference. |
| 7 | Docs page getting-started/backup.md: resources through GitOps, Secrets their own way, PostgreSQL per-namespace `pg_dump -n`/`pg_restore`, Redis persistence (whole server), artifacts by bucket versioning, restore order. e2e **Backup and recovery** (StateStore group): the namespace's schema dumped, dropped, restored; the run, a memory record, and a knowledge record are served again without a restart. |
| 8 | Release number v0.6.0 (user: tags stay independent of the API version; `v1beta1` ships in v0.6, v0.7, … until `v1`). Upgrade notes and the guide's "From v0.5 to v0.6": export, convert with sed, `helm uninstall`, delete the CRDs (their `storedVersions` keep `v1alpha1`), install, reapply; what survives (StateStore data, own Secrets) and what does not (AgentRun, FlowRun). The plugin refuses a cluster serving another API version and names both. Install commands, README, home, roadmap, assistant skill at 0.6.0 (the skill's stale "release v0.2" and Windows arm64 claim fixed). | Upgrade test on kind: 0.5.0 from ghcr.io with v1alpha1 resources, the documented commands, Agent Ready and answering on v0.6 (two runs found the `uid` and empty `runner:` in the export; fixed); unit: plugin version check; make check; smoke 2/2; full e2e a 55/55, b 81/81; hosted model via the release evaluation 80/80 |

## After the release: docs, diagrams, and site

After the v0.6.0 tag and before going public, the docs were rewritten once for the `crewkube.com/v1beta1` API, so they describe the final API once. No shipped code changed, so the work belongs to v0.6 and has no release of its own. Requirements R1–R12 and the design are in [0009](0009-docs-and-site.md).

The [development cycle, test levels, and definition of done of v0.1](implementation-v0.1.md) apply unchanged; docs steps also pass `zensical build --strict` and `hack/check-site.py`. The user reviews the outcome of steps 0 and 4 before the work behind them starts, and the whole phase at its end. Each requirement is checked in step 7.

Until this phase, version notes were written in the same pattern ("From v0.x", "Planned …") so the grep in step 1 finds them.

### Docs steps

About 7–9 steps, estimated 2026-12-27.

| # | Step | Builds |
|---|---|---|
| 0 | Docs audit | Each page read as a new developer would: what they want to do on it, what is missing, repeated, or too long; the reader paths (try it in five minutes, build a first application, operate it in production, look up a field); the core and optional split of every kind and feature (R1); the concept-to-reference map (R5); a proposed navigation, for the user to review |
| 1 | Restructure | The new navigation (R1, R4, R5): getting started as one page per step (R6), concepts rewritten in an order that builds up, each page leading to the next (R2), core and optional marked on every page (R1); guides by task (how-tos with complete, copy-paste YAML and commands), concepts, reference, blueprints; pages split or merged; redirects for moved pages; every version note removed from `docs/`, the README, and the blueprints ("From v0.x", "Planned for v0.x", "Planned: … in v0.x", "(v0.x)", `!!! info "Planned…"` banners; `grep -rn "From v0\.\|Planned\|(v0\." docs`): the docs describe what exists, anything still planned moves to the public roadmap page or is left out; the upgrade guides between internal versions removed (the first public release has an install guide only); `make generate` so the assistant skill's `references/api.md` has none either |
| 2 | Reference from the code | API reference generated from the CRD types for every field (the current `make generate` reference extended), error codes and conditions in one place, the HTTP API as OpenAPI |
| 3 | Diagrams | A top-level diagram at the start of every concept page, deeper diagrams after it (R3); every diagram reviewed against its page: one message each, fewer boxes, the same layout grammar; overview diagrams redrawn where the new structure changes them; the style rules (0001 decisions) kept unless the user changes them |
| 4 | Site design | A design proposal for the user: landing page (value, a short example, the architecture at a glance, blueprints), typography, colors in the brand palette, code blocks, tables, admonitions, navigation and search, light and dark mode; then built as Zensical theme overrides and CSS |
| 5 | Developer experience | Copy buttons and tabs for kubectl, Helm, and YAML; a "what you need" box on every guide; consistent examples (one namespace and naming scheme throughout); search tuned; a 404 page |
| 6 | Release docs | A changelog and release notes that start at the public version; versioned docs (one docs version per release) from the public release on |
| 7 | Checks | Link checker and a check that every page and diagram renders in light and dark mode, both in CI; a last read of every page against R1–R12 (R10–R12 at mobile, tablet, and desktop widths in both modes) |

### Docs audit (step 0)

The docs as of v0.6.0 (53 pages, about 5,500 lines), read as a new developer would. The tiers, the concept-to-reference map, and the reader paths it proposed are in [0009](0009-docs-and-site.md#structure).

#### What works

- The tone is plain and concrete; pages show complete YAML and the answer the reader should see.
- Getting started already builds one agent (`hello`) step by step, with `# new` and `# changed` markers.
- Every concept page opens with a numbered overview figure (R3 is mostly met).
- Reference pages are field tables that match the CRDs; `kubectl explain` is named.

#### What is missing, repeated, or misleading

| # | Where | Finding | Requirement |
|---|---|---|---|
| A1 | Everywhere | 170+ version notes ("v0.3", "From v0.4", "Runs on v0.1", status tables by version). A first-time reader cannot tell what works now. | Step 1 |
| A2 | Reference index | The first table lists each kind with the version that added it; it says nothing a reader needs. | R5 |
| A3 | Home | "A quick look" names `provider: anthropic` with no ModelProvider, says "Illustrative only, the API is a draft", and leaves `$TOKEN` unexplained. No prerequisite line near "Get started". | R7 |
| A4 | Home, concepts | No page answers "why not a FastAPI service or a Python agent framework?" | R7 |
| A5 | Getting started | Mixes the tutorial (steps 1–12) with operations pages (backup, upgrade, uninstall). There is no "add a tool" step, though tools are the core of most use cases. Sizing sits in the install step. | R6, R4 |
| A6 | Getting started | Step 9 onwards needs a paid key; a reader without one stops there. Skills and the hosted model are guides, not tutorial steps. | R6 |
| A7 | Getting started | Every step repeats the whole `hello.yaml` (up to 70 lines); the change is easy to miss. | R6 |
| A8 | Concepts | The order (Agent, Interfaces, Tools, Skills, Flows, Gate, Runner, Models, Security, Policies, Memory) puts Flows before the gate and runner, and Models last, though every agent needs a model first. No page leads to the next. | R2 |
| A9 | Concepts | Five kinds have reference pages but no concept: StateStore (inside Memory), AgentTrigger, AgentEvaluation, InterfaceContract, AgentProfile (inside Agent). Events and asynchronous runs hide inside Interfaces (313 lines, the longest page). | R5 |
| A10 | Concepts index | 163 lines: architecture, a table of 23 building blocks, integrations, 22 design principles, the legend. Too much for an entry page. | R2 |
| A11 | Concepts and reference | Core and optional are only in the integrations table of the concepts index; pages do not say which side they are on. | R1 |
| A12 | Reference | Grouped by the order kinds were added, not by concept. Custom runners sits between ModelProvider and ToolProvider. Error codes are on the HTTP API page, condition reasons on their own page. | R5, step 2 |
| A13 | Blueprints | 24 blueprints in the repository, 4 with a docs page. The index table repeats the repository README. Pages differ in structure (some have "Adapt it", some not; no prerequisites or test command). | R9 |
| A14 | Operations | No troubleshooting page; the "When something goes wrong" section in Operate is the only help. | R9 |
| A15 | Community | Says "v0.4 is an alpha release". No contributing guide, security policy, issues, or discussions on the site; no `NOTICE` file. | R8 |
| A16 | Upgrade, versioning | Upgrade notes for every internal release (v0.2–v0.6). The first public release needs an install guide only. | Step 1 |
| A17 | Small errors | Operate links "every field of the v0.2 API"; the design principles call the existing dashboard "planned". | Step 1 |

#### What is missing, repeated, or misleading

| # | Where | Finding | Requirement |
|---|---|---|---|
| A1 | Everywhere | 170+ version notes ("v0.3", "From v0.4", "Runs on v0.1", status tables by version). A first-time reader cannot tell what works now. | Step 1 |
| A2 | Reference index | The first table lists each kind with the version that added it; it says nothing a reader needs. | R5 |
| A3 | Home | "A quick look" names `provider: anthropic` with no ModelProvider, says "Illustrative only, the API is a draft", and leaves `$TOKEN` unexplained. No prerequisite line near "Get started". | R7 |
| A4 | Home, concepts | No page answers "why not a FastAPI service or a Python agent framework?" | R7 |
| A5 | Getting started | Mixes the tutorial (steps 1–12) with operations pages (backup, upgrade, uninstall). There is no "add a tool" step, though tools are the core of most use cases. Sizing sits in the install step. | R6, R4 |
| A6 | Getting started | Step 9 onwards needs a paid key; a reader without one stops there. Skills and the hosted model are guides, not tutorial steps. | R6 |
| A7 | Getting started | Every step repeats the whole `hello.yaml` (up to 70 lines); the change is easy to miss. | R6 |
| A8 | Concepts | The order (Agent, Interfaces, Tools, Skills, Flows, Gate, Runner, Models, Security, Policies, Memory) puts Flows before the gate and runner, and Models last, though every agent needs a model first. No page leads to the next. | R2 |
| A9 | Concepts | Five kinds have reference pages but no concept: StateStore (inside Memory), AgentTrigger, AgentEvaluation, InterfaceContract, AgentProfile (inside Agent). Events and asynchronous runs hide inside Interfaces (313 lines, the longest page). | R5 |
| A10 | Concepts index | 163 lines: architecture, a table of 23 building blocks, integrations, 22 design principles, the legend. Too much for an entry page. | R2 |
| A11 | Concepts and reference | Core and optional are only in the integrations table of the concepts index; pages do not say which side they are on. | R1 |
| A12 | Reference | Grouped by the order kinds were added, not by concept. Custom runners sits between ModelProvider and ToolProvider. Error codes are on the HTTP API page, condition reasons on their own page. | R5, step 2 |
| A13 | Blueprints | 24 blueprints in the repository, 4 with a docs page. The index table repeats the repository README. Pages differ in structure (some have "Adapt it", some not; no prerequisites or test command). | R9 |
| A14 | Operations | No troubleshooting page; the "When something goes wrong" section in Operate is the only help. | R9 |
| A15 | Community | Says "v0.4 is an alpha release". No contributing guide, security policy, issues, or discussions on the site; no `NOTICE` file. | R8 |
| A16 | Upgrade, versioning | Upgrade notes for every internal release (v0.2–v0.6). The first public release needs an install guide only. | Step 1 |
| A17 | Small errors | Operate links "every field of the v0.2 API"; the design principles call the existing dashboard "planned". | Step 1 |

#### Proposed navigation

```text
Home
Getting started
  Why CrewKube             (new, R7)
  1 Prerequisites          (new: what you need, a kind cluster in one command)
  2 Install                (chart, plugin, namespace)
  3 First agent            (local model, ModelProvider, Agent)
  4 Call it                (plugin, a refused caller, a call from a Pod with its token)
  5 Typed interface        (schemas, a decision)
  6 Add a tool             (new: a small in-cluster service as a tool, busybox like the blueprints)
  7 Next steps             (guides, blueprints, concepts)
Guides
  Use a hosted model       (was getting-started/hosted-model)
  Add a skill              (was getting-started/skills)
  Connect an MCP server    (new, from concepts/tools)
  Sessions and memory      (new, from concepts/memory; needs a StateStore)
  Run on a schedule        (new, from reference/agenttrigger)
  Evaluate an agent        (new, from reference/agentevaluation)
  Production checklist     (was operate + sizing from install: limits, scaling, HA, sizing)
  Monitoring               (from reference/telemetry: metrics, dashboards, traces, audit)
  Troubleshooting          (new, R9)
  Back up and restore      (was getting-started/backup)
  Uninstall                (was getting-started/uninstall)
Concepts
  Overview                 (shorter: architecture, tiers, building blocks; principles and legend move to their own pages)
  Agent
  Models
  Interfaces
  Tools
  Skills
  Gate
  Runner
  Security
  Policies and profiles
  Runs and events          (new: asynchronous runs, timeline, events, triggers; from interfaces)
  State and memory         (sessions, streaming, memory, knowledge, StateStore)
  Flows
  Evaluation               (new)
  Design principles        (from the overview)
Blueprints
  Overview                 (one card per blueprint, grouped by what it shows)
  24 pages, one per blueprint, same structure: use case, diagram, prerequisites, YAML, run and test, adapt it
Reference
  Core: Agent, ModelProvider
  Built in: Skill, ToolProvider, InterfaceContract, AgentPolicy, AgentProfile, AgentTrigger, AgentEvaluation, Flow and FlowRun, Application, AgentRun
  Integrations: StateStore, AgentMemory, AgentKnowledge
  APIs: HTTP API, Runtime contract and custom runners, Status and errors (conditions and error codes in one place), Telemetry, kubectl crewkube, API versioning, Coding assistants
Community
  Overview                 (contributing, security, issues, discussions, license)
  Roadmap
```

The upgrade page is removed with the internal version notes (A16); its v0.5-to-v0.6 steps stay in the git history (`d45f1ef`) for the one existing install.

#### Effort and order

Step 1 (restructure) is the largest: about 15 new or rewritten pages and 20 blueprint pages. Diagrams for 20 more blueprints (R9) and new overview diagrams for the new concept pages (R3) come in step 3. Steps 4 (site design proposal) and 5 (developer experience) build on the new structure.

### Site design (step 4)

The visual design is the redesign merged on 2026-12-27 (`1600980`), which the user reviewed; step 4 kept it and fixed what the new structure and R10–R12 needed. Step 4 listed blueprints among the landing page's parts.

### Docs results

| Step | Result | Commits |
|---|---|---|
| 0 | Audit A1–A17, tiers, concept-to-reference map, proposed navigation ([0009](0009-docs-and-site.md)) | `321cf4a` |
| 1 | Getting started as Why CrewKube plus steps 1–7 (verified on kind with the 0.6.0 chart; step 6 needs a hosted model: Qwen3 0.6B and 1.7B made no tool call behind nano's JSON instruction, `gpt-4.1-mini` 6 of 6); Guides; concepts in reading order with tier, Reference, and Next lines; reference by tier; version notes removed; 26 blueprint pages included from their READMEs; `make e2e E2E_FOCUS=<name>`; Community pages, `NOTICE`, DCO sign-off | `da81cf7`, `7aae2af` |
| 2 | `hack/crdref`: every field from the CRDs on each kind's page; errors and condition reasons on one page; `docs/reference/openapi.yaml` with a test against the gate's routes | `e3b0548` |
| 3 | 22 blueprint diagrams, overviews for evaluation, principles, and Why CrewKube | `94e60a2` |
| 4 | Solid header (R12), phone header (R11), tier badges, blueprints on the home page | `d40fe57` |
| 5 | "What you need" on every guide, one namespace in examples, a 404 page, search suggestions | `faa3162` |
| 6 | `CHANGELOG.md` from the public release on, release notes from it; versioned-docs plan in [0009](0009-docs-and-site.md) | `238137c` |
| 7 | Docs workflow with `--strict` and `hack/check-site.py` (crewkube.com links and anchors, diagram light/dark rules; found one moved anchor); reference pages link back to their concepts (R5) | `5d99d68` |
