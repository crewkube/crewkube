# 0005: Flow details

| | |
|---|---|
| **Status** | Decided 2026-12-25 (all six recommendations, §4); 16a implemented in v0.3 step 16 |
| **API version** | v1beta1 (`crewkube.com/v1beta1`) |
| **Created** | 2026-12-25 |
| **Depends on** | [0001 Architecture](0001-architecture.md) §3 (Flows), §7.2, §7.3, §8; [0003 Resource kinds](0003-resource-kinds.md) §5 |
| **Changes** | 0001 §3 (Flows), §7.2, §13, §14 #6; applied once decided |

## 1. Summary

0001 §3 defines `Flow` and `FlowRun` but leaves four details open (§14 #6): how an approval is given, where a Flow is called over HTTP, how a `FlowRun` made with `kubectl` carries a user, and whether the Argo adapter can map `evaluate`. This proposal settles them, plus two scope questions for v0.3 step 16. Nothing here changes the step model, the expressions, or the limits of 0001 §3.

## 2. Design

### 2.1 Approval: a field on the FlowRun, checked by the webhook

0001 §3 says approval goes "through a `FlowRun` subresource guarded by Kubernetes RBAC". Custom resources have only two subresources, `status` and `scale`; any other needs an aggregated API server, which is extra infrastructure at capability level 2. Instead, an approver writes their decision into the run:

```yaml
spec:
  approvals:
    - step: approve
      decision: Approve          # or Reject
      reason: "checked with the customer"
      user: alice                # must equal the requesting Kubernetes user
```

- The validating webhook (it exists already; it does not mutate) accepts a new or changed entry only if `user` equals the Kubernetes username of the request, the user or one of its groups is in the step's `approvers`, the step is waiting, and the entry did not exist before. Entries cannot be changed or removed. Everyone else's changes to `spec` are refused: `spec.input` and `spec.user` are fixed at creation.
- RBAC: approvers need `update` (or `patch`) on `flowruns`; the webhook makes `approvers` the real boundary. `approvers` takes `user` and `group` (Kubernetes identities) and, for HTTP approvals later, the `allowedCallers` entries.
- `kubectl crewkube flow approve <run> <step> [--reject] [--reason ...]` fills in `user` (from `SelfSubjectReview`) and patches.
- The engine sees the entry, records approver and time in the step status, and continues or fails the step (`Rejected`). Approval `timeout` (default none, at most the retention) fails the step with `ApprovalTimeout`.
- Over HTTP (`POST .../runs/{id}:approve`) for consoles acting for a user: later, with the tool approvals of v0.4, using the same field.

Rejected: a separate `FlowApproval` kind (a new kind for one field; its only gain is RBAC `create` without `update`, which the webhook already gives); an aggregated API server.

### 2.2 The HTTP endpoint: served by the flow engine

A Flow is called like an agent (0001 §3): `POST`, `202 Accepted`, then status. The flow engine serves it, because it is already one component per cluster, outside the request path of agents, and the writer of `FlowRun`s:

- `POST http://crewkube-flows.<release namespace>/v1/namespaces/{ns}/flows/{name}`: the body is the flow input, `Idempotency-Key` as for async runs. Answer `202` with `Location: .../runs/{run}`; the run name is `<flow>-<hash of caller and key>`, so a retried call returns the same run.
- `GET .../runs/{run}`: phase, step phases, and the output once `Succeeded`; owner-checked like `GET /v1/runs/{id}` (only the caller that started it).
- Caller tokens: the same audience as agents, `crewkube.com/<ns>`, verified with the gate's code (local keys, TokenReview fallback). Callers need no new token. `allowedCallers` and `assertsUser` on the Flow work as on an interface; the flow input is checked against `spec.inputSchema` (optional; JSON Schema like an interface).
- NetworkPolicy: the engine admits its port from every namespace, as agents do for theirs.
- Every Flow lists its address in `status.url` and in the interface catalog (0001 §3) under its name.
- With `engine: argo` the endpoint is the same: it creates a `FlowRun`, and the flow engine turns that into a `Workflow`. A Flow's address does not depend on its engine.

Rejected: a Service per Flow in its namespace (needs an `ExternalName` or EndpointSlice into the engine's namespace per Flow, for no gain); serving it from the operator (keeps the operator in the request path, against 0001 §1).

### 2.3 User context of a FlowRun

A `FlowRun` has an optional `spec.user` `{username, issuer}`, passed to every step as the user context (0001 §7.3).

- Created over HTTP: the engine sets it from the caller's `Crewkube-User` headers when the caller has `assertsUser: true`, otherwise leaves it empty.
- Created with `kubectl`: `spec.user` may name only the requesting Kubernetes user, issuer `kubernetes`; the webhook checks it. `kubectl crewkube flow run <flow> --input ...` fills it in. Without it the run has no user context.
- Only the flow engine's ServiceAccount may set any user (it already checked the caller).
- A `requireUserContext` on a step's target interface is met only with a user; the Flow reports such steps (`UserRequired`) when `spec.allowedCallers` has no `assertsUser` entry.

Steps call agents with the Flow's ServiceAccount token, so a target needs `allowedCallers: [{flow: <name>, assertsUser: true}]` to accept the user, as for any caller that passes users on.

### 2.4 The Argo adapter, `evaluate` included

Argo's own expressions are not CEL, and no CrewKube expression may change meaning between engines. So each Argo step runs the gate image in a new **step mode**, which does exactly what the built-in engine does for one step: evaluate `when` and the CEL inputs, call the target with the Flow's projected token, check `route`, `accept`, and `feedback`, and print its output as an Argo output parameter. Argo provides only order, fan-out, and retries:

| Flow | Argo |
|---|---|
| `dependsOn` | `dag` task `depends` |
| `when` | the step container decides; a skipped step outputs `{"skipped": true}`, and `depends: "x.Succeeded"` still holds |
| `route` | the step container picks the case (one call), no Argo conditional needed |
| `forEach` | `withParam` over the list the previous container printed, `parallelism: maxParallel`; `maxItems` checked by that container (`TooManyItems`) |
| `evaluate` | a recursive template: attempt n runs the step and the evaluator in one container; if not accepted and n < `maxAttempts`, the template calls itself with n+1 and the feedback (`when: "{{...accepted}} == false"`). This is Argo's documented recursion pattern; `maxAttempts` bounds the depth |
| `approval` | an Argo `suspend` template; the operator resumes the Workflow when the `FlowRun` approval (§2.1) arrives, so approval works the same on both engines |
| retries, timeouts | `retryStrategy.limit`, `activeDeadlineSeconds` |
| output limit | the step container refuses outputs over the 256 KiB per run (0001 §3), so the Workflow object stays small |

The Flow reconciler renders one `WorkflowTemplate` per Flow; the FlowRun reconciler creates a `Workflow` from it and mirrors node phases into the `FlowRun` status.

**As built in step 16b** (two simplifications, same semantics): (1) `forEach` and `evaluate` run inside the step's one container, which replays the step as the built-in engine does (items in parallel up to `maxParallel`, attempts with feedback up to `maxAttempts`, the same call keys), so no `withParam` and no recursive template; Argo shows one node per step, not per item or attempt. (2) The flow engine renders each run's `Workflow` directly, without a `WorkflowTemplate`: a template submitted from Argo's UI would bypass the `FlowRun` (no user, no approvals), and a run keeps the Flow it started with. Both can follow if per-item nodes in Argo's UI are wanted. Argo is optional: without its CRDs, `engine: argo` is not ready (`EngineNotInstalled`). The e2e test (0001 §13 "Flow engines") runs the same Flow on both engines and compares the outputs.

### 2.5 AgentTrigger with a Flow target

With §2.2 a trigger could call a Flow. It is not part of step 16: the trigger would create a `FlowRun` directly, which is small, but it adds a target kind to a decided kind (0003 §5). It follows once a user needs it (0001 §10 "Richer flows").

### 2.6 Splitting step 16

Step 16 is the largest of v0.3. It is pushed in two tested parts:

- **16a**: `Flow`, `FlowRun`, the reconciler checks, the flow engine (Deployment, leader election, outputs Secret), all step kinds, approval, the HTTP endpoint, `kubectl crewkube flow run|approve`, incident-flow and invoice-approval blueprints runnable; e2e **Flow**.
- **16b**: the gate's step mode and the Argo adapter; e2e **Flow engines** (Argo Workflows installed by the e2e setup).

If v0.3 runs late, 16b slips first (D12).

## 3. Acceptance criteria

The 0001 §13 rows **Flow** and **Flow engines** stand. Added: a Flow called over HTTP returns `202` and the same run for a repeated idempotency key; an approver outside `approvers`, or writing another user's name, is refused by the webhook; a `FlowRun` with another user's `spec.user` is refused.

## 4. Decisions

The user took all six recommendations on 2026-12-25.

| # | Question | Decision |
|---|---|---|
| F1 | How an approval is given | `spec.approvals` on the `FlowRun`, checked by the validating webhook against the requesting user (§2.1); no new kind, no aggregated API |
| F2 | Where the Flow HTTP endpoint is served | By the flow engine, one address per cluster, path with namespace and Flow, the agents' token audience (§2.2) |
| F3 | User context of a `FlowRun` | From trusted callers over HTTP; with `kubectl` only the requesting Kubernetes user, issuer `kubernetes` (§2.3) |
| F4 | The Argo adapter | Every step runs the gate image in step mode, so CEL means the same on both engines; `evaluate` as a bounded recursive template, approval as `suspend` (§2.4) |
| F5 | AgentTrigger with a Flow target | Not in v0.3 (§2.5) |
| F6 | Step 16 in two parts | 16a built-in engine, 16b Argo adapter, each tested and pushed (§2.6) |
