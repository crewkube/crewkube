# Flows

Built in · the built-in engine needs nothing more than the chart. `engine: argo` needs Argo Workflows.
{ .ck-tier }

Tools let an agent decide what to call. A **flow** decides for it: steps that must run in a fixed order, in parallel, along one of several routes, once per task, until a reviewer accepts, or only after a person approves.

<figure markdown="span" id="figure-13-1">
  ![The run input feeds two agent steps in parallel; a classify step depends on both; an approval step runs only if the result is critical; a publish step calls a service](../assets/diagrams/flow-overview.svg)
  <figcaption>Figure 13.1 · A flow sets the order: parallel steps, a dependency, an approval</figcaption>
</figure>

!!! tip "You may not need a flow"
    Any workflow engine can call agents like any other service, and it then owns retries, history, and durability. The blueprint `external-engines` shows Argo Workflows and Temporal calling an agent. Use a `Flow` for small, simple cases.

<figure markdown="span" id="figure-13-2">
  ![An external workflow engine owns execution and calls CrewKube agents](../assets/diagrams/external-workflows.svg)
  <figcaption>Figure 13.2 · An external workflow engine calling CrewKube agents</figcaption>
</figure>

## Define a flow

This standalone example assumes separate `log-summary`, `metrics-check`, and `incident-classifier` Agents that allow the Flow identity. Its classifier accepts `logs` and `metrics` and returns `severity`.

```yaml title="incident-report.yaml"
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

- **`dependsOn`** orders steps. Steps without a dependency between them run in parallel.
- **Expressions** are [CEL](https://kubernetes.io/docs/reference/using-api/cel/) over the flow's input (`flow.input`) and earlier steps' outputs (`steps.<name>.output`). `when`, `on`, `forEach`, `accept`, and `feedback` are plain CEL. In `input`, a value written exactly `"${...}"` is evaluated and keeps its type, so `"${steps.logs.output}"` passes an object; any other value is taken literally.
- **`approval`** pauses the run until an allowed approver decides.
- Every step has a timeout and bounded retries: `retries` (default 0) calls again after any failed call, an agent's `ModelUnavailable` included, each time with its own idempotency key. A call the engine sends again after its own restart keeps its key, and agents deduplicate on it. A failed call may still have done its work, so retry a service step only if the service tolerates a repeat.
- Each step records the agent revision that served it.

## Patterns

Flows support the five common ways of combining agents in a fixed order; [Agent patterns](agent.md#agent-patterns) shows where the other patterns go. Each repetition has a limit you set, so the largest possible run is known before it starts.

<figure markdown="span" id="figure-13-3">
  ![Flow patterns: chaining runs steps one after another; routing sends the input to one of several agents; parallel runs independent steps at once and merges them; orchestrator: a planning agent returns tasks and one worker call runs per task; evaluator: a review step sends feedback to the writing step until it accepts](../assets/diagrams/flow-patterns.svg)
  <figcaption>Figure 13.3 · Five flow patterns</figcaption>
</figure>

| Pattern | Use it for | How |
|---|---|---|
| **Chaining** | Steps in a fixed order, each working on the previous output | `dependsOn` orders steps; `when` skips its own step |
| **Routing** | Send an input to the agent for its kind | A `route` step |
| **Parallel** | Independent subtasks at once, or the same task several times for a vote | Steps without a dependency; `forEach` for votes |
| **Orchestrator** | Subtasks only known at run time: one agent plans, workers handle each task, a last step combines | `forEach` over the plan |
| **Evaluator** | One agent writes, another reviews and gives feedback until it accepts | `evaluate` on a step |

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

- **`route`** calls exactly one target, chosen by `on`. Route on a [decision interface](interfaces.md#decisions), and the cases are checked against its options before any run: each option needs a case, unless there is a `default` or the step's `when` skips the step for it. The check recognizes two forms of `when`: `steps.classify.output.decision != 'other'` and `!(steps.classify.output.decision in ['other', 'spam'])`. Later steps read `steps.answer.output`, whichever agent answered.
- **`forEach`** runs the step once per item of a list, with `item` and `index` in the input. A list longer than `maxItems` fails the step instead of being cut short. `steps.work.outputs` holds the results in order. With `continueOnError: true`, a failed item does not stop the others.
- **`evaluate`** asks a reviewer after each attempt. If `accept` is false, the step runs again with the feedback, at most `maxAttempts` times. Then `onExhausted` decides: `fail` the step, or `useLast` to go on with the last attempt. Without `call`, `accept` checks the step's own output with a rule.

When the model itself should decide which agents to call and how often, use an agent with [other agents as tools](tools.md) instead of a flow. A flow step can call such an agent.

## Run it

Create a run with `kubectl`:

```yaml
apiVersion: crewkube.com/v1beta1
kind: FlowRun
metadata:
  generateName: incident-report-
spec:
  flow: incident-report
  input:
    incidentId: "INC-4711"
```

Or start it with `kubectl crewkube flow run incident-report --input '{"incidentId":"INC-4711"}'`, or call the flow over HTTP like an agent, at its `status.url`. It answers `202 Accepted` with the run's name, and you can poll its status. A run can wait for approval for days without holding a connection open: an approver decides with `kubectl crewkube flow approve <run> <step>`.

## Choose an engine

| `engine` | What runs the flow |
|---|---|
| `crewkube` (default) | The built-in engine for small flows: no database. State lives in the `FlowRun`; step outputs are kept in a Secret for 7 days. |
| `argo` | [Argo Workflows](https://argoproj.github.io/workflows/). Each run becomes a Workflow, each step a Pod that evaluates the same expressions; CrewKube mirrors the status back and decides approvals. Use it for long history, Argo's UI, and steps that should run in their own Pods. |

The built-in engine is deliberately small, and its limits are explicit: 20 steps per flow, 100 active runs per namespace, 256 KiB of step output per run (pass larger data as [artifacts](../reference/http-api.md#artifacts): a step passes the reference on, and the Flow is its caller), 50 items per `forEach`, 5 attempts per `evaluate`, 200 calls per run, runs kept for 7 days, and no open loops, sub-flows, or compensation steps. The engine runs one active replica at a time (leader election); a restarted engine continues its runs from their status. If you need more, switch the engine or call agents from any workflow engine directly. Adapters for Temporal and Dapr Workflow are candidates for later.

## Skip expensive steps

Put a fast agent with a [decision interface](interfaces.md#decisions) first, and run the expensive agents only when it says so:

```yaml
steps:
  - name: decide
    call:
      agent: incident-check
      interface: decide
      version: v1
    input:
      incident: "${flow.input}"
  - name: triage
    dependsOn: [decide]
    when: "steps.decide.output.decision == 'escalate'"
    call:
      agent: triage
      interface: classify
      version: v1
    input:
      incident: "${flow.input}"
```

## Security

- Each flow has its own identity. An agent allows a flow by name, with an `allowedCallers` entry `flow: incident-report`.
- Callers of a flow are checked against its `allowedCallers`, and the user context is passed to every step.
- Approvers are Kubernetes users and groups. An approval is written into the run, and the admission webhook accepts it only from one of the step's approvers, in their own name.

Reference: [Flow and FlowRun](../reference/flow.md).

[Next: Evaluation](evaluation.md){ .md-button .md-button--primary }
