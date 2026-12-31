# Flow and FlowRun

Concept: [Flows](../concepts/flows.md)

```yaml
apiVersion: crewkube.com/v1beta1
kind: Flow       # and FlowRun
```

A `Flow` runs agents and services in a fixed order: steps in parallel, one route of several, once per item, until a reviewer accepts, or after a person approves. A `FlowRun` is one execution. The [Flows](../concepts/flows.md) concept page explains the patterns; this page lists the fields and the behavior of the built-in engine.

```yaml
apiVersion: crewkube.com/v1beta1
kind: Flow
metadata:
  name: incident
  namespace: ops
spec:
  allowedCallers:                # who may start a run over HTTP
    - serviceAccount: incident-api
      assertsUser: true
  inputSchema:
    type: object
    required: [id]
    properties:
      id: {type: string}
  steps:
    - name: logs
      call:
        agent: log-summary
        interface: summarize
      input:
        incidentId: "${flow.input.id}"
    - name: metrics              # no dependency: runs together with logs
      call:
        agent: metrics-check
      input:
        prompt: "${flow.input.id}"
    - name: classify
      dependsOn: [logs, metrics]
      call:
        agent: incident-classifier
        interface: classify
      input:
        logs: "${steps.logs.output}"
        metrics: "${steps.metrics.output}"
    - name: approve
      dependsOn: [classify]
      when: "steps.classify.output.severity == 'critical'"
      approval:
        approvers:
          - group: oncall
        timeout: 24h
    - name: publish
      dependsOn: [approve]
      call:
        service: status-page
        port: http
        path: /v1/incidents
      input:
        report: "${steps.classify.output}"
```

Every target admits the Flow by name: the agent's interface lists `flow: incident` in its `allowedCallers` (`callers` for the default interface). The Flow calls with its own ServiceAccount, `flow-incident`, which the operator creates.

A service step gets a token of that ServiceAccount in `Authorization: Bearer`, with the audience `crewkube.com/<namespace>/<service>`, so a token meant for one service is refused by every other. The service verifies it as a gate does: with a [TokenReview](https://kubernetes.io/docs/reference/kubernetes-api/authentication-resources/token-review-v1/) that names that audience, or against the cluster's token issuer keys, and then checks that the subject is `system:serviceaccount:<namespace>:flow-<flow>`. The run's user comes in `Crewkube-User` and `Crewkube-User-Issuer`, and, except with `GET`, the call's idempotency key in `Idempotency-Key`.

## Flow fields

| Field | Description |
|---|---|
| `engine` | `crewkube` (default), the built-in engine, or `argo`: each run becomes an [Argo Workflow](#argo-workflows). Without Argo installed, an `argo` Flow is not ready (`EngineNotInstalled`). |
| `allowedCallers` | Who may start a run over HTTP, as on an interface: `serviceAccount`, `agent`, `agentSelector`, `trigger`, or `flow`, with `assertsUser` for callers that pass a user on. Creating a `FlowRun` with `kubectl` needs RBAC instead. |
| `inputSchema` | JSON Schema 2020-12 the flow input must match over HTTP. Default: any object. |
| `steps` | 1 to 20 steps, below. |
| `output` | The run's output: literal JSON, or values written exactly `"${expr}"`. Default: the output of the last step listed (its `outputs` for a `forEach` step). |
| `retention` | How long a finished run and its outputs are kept. Default and maximum `168h`. |

### Steps

| Field | Description |
|---|---|
| `name` | Letters and digits, starting with a lowercase letter: CEL reads `steps.<name>.output`. |
| `dependsOn` | Steps that end before this one starts. A skipped step counts as ended; a failed step stops the run. |
| `when` | CEL; false skips the step. |
| `call` | One target: `agent` (with `interface`, default `ask`, and `version`, default `v1`), or `service` with `port` (number or name), `path`, and `method` (default `POST`; `PUT`, `PATCH`, or `GET`, which sends the input's properties as query parameters and no body, a step input with an object property fails `InvalidInput`). |
| `route` | `on` (CEL yielding a string), `cases` (value to target), optional `default`. Exactly one target is called; with no matching case and no default, the step fails (`NoRoute`). |
| `approval` | `approvers` (Kubernetes `user` or `group` entries) and an optional `timeout` (default: the retention). |
| `forEach` | CEL yielding a list; the step runs once per item with `item` and `index`. `maxItems` (default 20, at most 50; a longer list fails the step, `TooManyItems`), `maxParallel` (default 5), `continueOnError`. |
| `evaluate` | `call` (the judge; without it `accept` checks the step's own output), `input`, `accept` (CEL over `evaluation`), `feedback` (CEL, given to the next attempt as `attempt.feedback`), `maxAttempts` (default 3, at most 5), `onExhausted` (`Fail` or `UseLast`). |
| `input` | The call's input: literal JSON, or values written exactly `"${expr}"`, which keep their JSON type. |
| `timeout` | One call's timeout. Default `5m`. |
| `retries` | Retries of a failed call, each with its own idempotency key. Default 0: retry only services that deduplicate on `Idempotency-Key`. |

A step has exactly one of `call`, `route`, or `approval`. Expressions are [CEL](https://kubernetes.io/docs/reference/using-api/cel/) over `flow.input`, `steps.<name>.output` (and `.outputs`, `.errors` after `forEach`), `item`, `index`, `attempt` (`number`, `output`, `feedback`), and `evaluation`.

## Start a run

With `kubectl`, as yourself:

```sh
kubectl crewkube flow run incident --input '{"id":"INC-4711"}' --wait
```

or with a `FlowRun`:

```yaml
apiVersion: crewkube.com/v1beta1
kind: FlowRun
metadata:
  generateName: incident-
  namespace: ops
spec:
  flow: incident
  input:
    id: INC-4711
  user:                      # optional: only your own Kubernetes user
    username: alice@example.com
    issuer: kubernetes
```

Over HTTP, as one of the Flow's `allowedCallers`, with the same token you use for agents (audience `crewkube.com/<namespace>`):

```sh
curl -X POST "$URL" -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: INC-4711" \
  -H "Content-Type: application/json" -d '{"id":"INC-4711"}'
# 202 {"runId":"incident-3f9a0c1e2b","status":"Pending"}
curl "$URL/runs/incident-3f9a0c1e2b" -H "Authorization: Bearer $TOKEN"
# 200 {"runId":"…","status":"Succeeded","steps":[…],"output":{…}}
curl "$URL/runs/incident-3f9a0c1e2b/steps/classify/events" -H "Authorization: Bearer $TOKEN"
# the timeline of the step's agent run, as server-sent events
curl -OJ "$URL/runs/incident-3f9a0c1e2b/steps/report/artifacts/report.pdf" -H "Authorization: Bearer $TOKEN"
```

`$URL` is the Flow's `status.url`, `http://crewkube-flows.<release namespace>.svc/v1/namespaces/<namespace>/flows/<name>`. A repeated `Idempotency-Key` from the same caller returns the same run. Only the caller that started a run reads it. A caller with `assertsUser` passes a user in `Crewkube-User` and `Crewkube-User-Issuer`; from any other caller a user is refused (403). A namespace has at most 100 unfinished runs started over HTTP (429 beyond). Each step in the answer has the `output` (`outputs` and `errors` for `forEach`) once it has succeeded, also while the run still goes on, so a proposal is visible while its approval waits; the run's `output` appears once the run has succeeded.

The agent runs a step started are read through the Flow, which started them: `…/runs/<run>/steps/<step>/events` relays the [run's timeline](http-api.md) and `…/steps/<step>/artifacts/<name>` an artifact the run wrote (a redirect to a signed URL is passed on). Both read the step's last run, or the one `?run=<id>` names from the step's `runs`; `Last-Event-ID` is passed on. The engine calls the agent with the Flow's token and the run's user, so the agent's own checks apply.

## Approve a step

```sh
kubectl crewkube flow approve incident-3f9a0c1e2b approve --reason "checked with the customer"
kubectl crewkube flow approve incident-3f9a0c1e2b approve --reject --reason "not during the sale"
```

The plugin adds an entry to the run's `spec.approvals` with your Kubernetes username. The admission webhook accepts it only if `user` is the requesting user, the user or one of their groups is among the step's `approvers`, and the step is waiting. Entries are never changed or removed, and a step is decided once. A rejection fails the step (`Rejected`); no decision within the timeout fails it too (`ApprovalTimeout`). Approval holds no connection open: a run can wait for days.

## User context

A run's `spec.user` is passed to every step as the [user context](../concepts/security.md), but only to agents whose `flow:` caller entry has `assertsUser: true`; services always get it. Over HTTP it comes from a trusted caller's headers. With `kubectl` it can only be your own Kubernetes user with issuer `kubernetes`: the webhook refuses any other. Only the flow engine sets another user, after checking the caller itself. A Flow whose target requires a user context needs an `allowedCallers` entry with `assertsUser` (`UserRequired` otherwise).

## Status

The Flow reports `Ready` (reasons in [Errors and conditions](errors.md#condition-reasons)), `url`, and `serviceAccount`. A FlowRun reports:

| Field | Description |
|---|---|
| `phase` | `Pending` (the Flow is not ready yet), `Running`, `AwaitingApproval`, `Succeeded`, `Failed`. |
| `steps[]` | Per step: `phase` (`Pending`, `Running`, `AwaitingApproval`, `Succeeded`, `Failed`, `Skipped`), start and completion time, `case` of a route, `items`, `attempts`, `accepted`, `revisions` of the agents that served it, `runs` (each agent run its calls started: `agent`, `interface`, `version`, `id`, oldest first; on Argo once the step has ended), `approvedBy`, and `reason` with `message` when it failed (`NoRoute`, `TooManyItems`, `NotAccepted`, `Rejected`, `ApprovalTimeout`, `CallFailed`, `InvalidExpression`). |
| `calls` | Calls made, attempts and retries included. |
| `flowGeneration` | The generation of the Flow the run started with and keeps running. |
| `outputs` | The Secret with every call's result, each succeeded step's output, and the run's output, owned by the run and readable only by the flow engine. |
| `error` | The failed step and its reason. `FlowNotFound`, `TooManyCalls`, and `OutputTooLarge` fail the whole run. |

## The built-in engine

The flow engine is a separate Deployment, `crewkube-flow-engine`, installed by the Helm chart (`flowEngine.enabled`, default true) with two replicas (`flowEngine.replicas`). One replica runs the runs at a time (leader election) and the other takes over at once when it stops; every replica serves the HTTP endpoint. Agents are called asynchronously with a stable idempotency key per call, so a restarted engine continues each run where it stopped and never repeats a finished call. Service steps are called synchronously.

Limits: 20 steps per Flow, 50 items per `forEach`, 5 attempts per `evaluate`, 200 calls per run, 256 KiB of call results per run, 100 active runs per namespace over HTTP, retention 7 days. The engine has no open loops, sub-flows, or compensation steps; use another engine for more.

The engine mints tokens only for Flow ServiceAccounts: in each namespace with Flows, the operator keeps a Role that allows creating tokens for exactly those ServiceAccounts, and binds the engine to read and write its output Secrets there. A run keeps the Flow it started with: the engine stores the Flow with the run's outputs, and a Flow edited during the run applies only to later runs. On Argo, the Workflow created at the start holds the Flow.

## Argo Workflows

With `engine: argo`, the flow engine creates one Argo `Workflow` per run, named as the run and owned by it, so it goes with the run. Each step is a DAG task that depends as the step does. A call or route step runs the CrewKube gate image in step mode as the Flow's ServiceAccount: it evaluates `when`, the inputs, `route`, `forEach`, and `evaluate` exactly as the built-in engine does, with the same CEL and the same idempotency keys, and passes its outcome to later steps as an Argo output parameter. The Flow's tokens for its targets are projected into the step Pod. An approval step is a `suspend` node: the flow engine decides it from the run's `spec.approvals`, as on the built-in engine, and resumes it. The FlowRun mirrors every node, and the run's output goes to the same Secret, so `kubectl crewkube flow`, the HTTP endpoint, and approvals work the same on both engines.

Argo adds its UI, its history, and its Pod scheduling: each step runs in its own Pod, so long steps hold no engine worker. It needs Argo Workflows installed in the cluster (any namespace); CrewKube needs no Argo client and no Argo server. The operator lets the Argo executor in each step Pod report results (ClusterRole `crewkube-flow-argo-executor`, bound to the Flow's ServiceAccount), and lets the flow engine create Workflows only in namespaces with Argo Flows (`crewkube-flow-engine-argo`). The run's `calls` count stays 0 on Argo: each step container bounds its own calls.

## Permissions

| Role | Grants |
|---|---|
| `crewkube-author` | Writing Flows. |
| `crewkube-flowrun` | Starting, reading, and approving FlowRuns. Separate from authoring, because a run's input is user data. Who may approve which step is the webhook's to decide. |

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

### Flow

--8<-- "docs/reference/fields/flow.md"

### FlowRun

--8<-- "docs/reference/fields/flowrun.md"
