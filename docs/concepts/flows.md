# Flows

Tools let an agent decide what to call. A **flow** decides for it: steps that must run in a fixed order, in parallel, or only after a person approves.

<figure markdown="span" id="figure-6-1">
  ![The run input feeds two agent steps in parallel; a classify step depends on both; an approval step runs only if the result is critical; a publish step calls a service](../assets/diagrams/flow-overview.svg)
  <figcaption>Figure 6.1 · A flow sets the order: parallel steps, a dependency, an approval</figcaption>
</figure>

!!! info "Planned for v0.3"
    Flows are part of the design and not yet implemented.

!!! tip "You may not need a flow"
    Any workflow engine can call agents like any other service, and it then owns retries, history, and durability. Examples for Argo Workflows and Temporal are planned for v0.2. Use a `Flow` for small, simple cases.

<figure markdown="span" id="figure-6-2">
  ![An external workflow engine owns execution and calls CrewKube agents](../assets/diagrams/external-workflows.svg)
  <figcaption>Figure 6.2 · An external workflow engine calling CrewKube agents</figcaption>
</figure>

## Define a flow

```yaml title="incident-report.yaml"
apiVersion: crewkube.com/v1alpha1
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
      call: { agent: log-summary, interface: summarize }
      input: { incidentId: "${flow.input.incidentId}" }
    - name: metrics           # no dependency: runs in parallel with logs
      call: { agent: metrics-check, interface: analyze }
      input: { incidentId: "${flow.input.incidentId}" }
    - name: classify
      dependsOn: [logs, metrics]
      call: { agent: triage, interface: classify }
      input:
        logs: "${steps.logs.output}"
        metrics: "${steps.metrics.output}"
    - name: approve
      dependsOn: [classify]
      when: "${steps.classify.output.severity == 'critical'}"
      approval: { approvers: [{ group: oncall }] }
    - name: publish
      dependsOn: [approve]
      call: { service: status-page, operation: publish }
```

- **`dependsOn`** orders steps. Steps without a dependency between them run in parallel.
- **`input`** and **`when`** use [CEL](https://kubernetes.io/docs/reference/using-api/cel/) expressions over the flow's input and earlier steps' outputs.
- **`approval`** pauses the run until an allowed approver decides.
- Every step has a timeout and bounded retries. A retried call carries the same idempotency key. Agents deduplicate on it; a service step is safe to retry only if the service does too, otherwise set `retries: 0`.
- Each step records the agent revision that served it.

## Run it

Create a run with `kubectl`:

```yaml
apiVersion: crewkube.com/v1alpha1
kind: FlowRun
metadata:
  generateName: incident-report-
spec:
  flowRef: { name: incident-report }
  input: { incidentId: "INC-4711" }
```

Or call the flow over HTTP like an agent. It answers `202 Accepted` with the run's name, and you can poll its status. A run can wait for approval for days without holding a connection open.

## Choose an engine

| `engine` | What runs the flow |
|---|---|
| `crewkube` (default) | The built-in engine for small flows: no database. State lives in the `FlowRun`; step outputs are kept briefly in a Secret. |
| `argo` (v0.3) | [Argo Workflows](https://argoproj.github.io/workflows/). CrewKube translates the flow and mirrors the status back. Use it for large outputs, long history, and Argo's UI. |

The built-in engine is deliberately small, and its limits are explicit: 20 steps per flow, 100 active runs per namespace, 256 KiB of step output per run (pass larger data as references), runs kept for 7 days, and no loops, sub-flows, or compensation steps. If you need more, switch the engine or call agents from any workflow engine directly. Adapters for Temporal and Dapr Workflow are candidates for later.

## Gate expensive steps

Put a fast [decision agent](runner.md#mix-runners-per-agent) first, and run the expensive agents only when it says so:

```yaml
steps:
  - name: gate
    call: { agent: incident-gate, interface: decide }
    input: { incident: "${flow.input}" }
  - name: triage
    dependsOn: [gate]
    when: "${steps.gate.output.decision == 'escalate'}"
    call: { agent: triage, interface: classify }
    input: { incident: "${flow.input}" }
```

## Security

- Each flow has its own identity. An agent allows a flow by name: `allowedCallers: [{flow: incident-report}]`.
- Callers of a flow are checked against its `allowedCallers`, and the user context is passed to every step.
- Who may approve is controlled with Kubernetes RBAC.
