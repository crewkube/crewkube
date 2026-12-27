# Agent

An `Agent` declares one executable agent. Applying it creates everything the agent needs to run and be called.

<figure markdown="span" id="figure-2-1">
  ![An Agent resource with instructions, model, interfaces, tools, limits, and workload is reconciled by the operator into a Service and a Pod that runs the gate and the runner](../assets/diagrams/agent-overview.svg)
  <figcaption>Figure 2.1 · One Agent resource becomes one running, callable service</figcaption>
</figure>

## Spec sections

| Section | Meaning |
|---|---|
| `instructions` | What the agent does and how: the system prompt handed to the runner. |
| `model` | The [ModelProvider](models.md#model-providers) to use and the model name. The agent holds no endpoint or key. |
| `runner` | Optional. Harness name (default `nano`, the built-in runner), runner image for other harnesses, contract version, and configuration. |
| `skills` | [Skills](skills.md) the agent may load, by name. |
| `interfaces` | [Interfaces](interfaces.md): operations callers can invoke: name, version, input and output schemas, and allowed callers. |
| `tools` | [Tools](tools.md): operations the agent may call. Each has a description and exactly one target. |
| `memory` | Long-term [memories](memory.md) the agent uses, by name, read-only or read-write (v0.4). |
| `limits` | The agent's own limits: a budget for the whole request (duration, delegation depth, agent, tool, and model calls, tokens, cost from v0.4), concurrency, allowed native tools for custom runners. An [AgentPolicy](policies.md) can set ceilings. |
| `workload` | Execution mode, replicas or autoscaling, and compute resources. |
| `profile` | Optional. An [AgentProfile](#profiles) whose model, runner, limits, and workload are the agent's defaults (v0.4). |

## Agent patterns

An Agent has no `type` field. The Agent says **what** it does; the [runner](runner.md) decides **how** it reasons. Every pattern sits on one of three layers:

| Layer | Who decides | Built with |
|---|---|---|
| Inside one agent | The runner's loop | The [runner](runner.md) |
| Between agents, at run time | The model | [Other agents as tools](tools.md) |
| Between agents, in a fixed order | You | A [Flow](flows.md) |

| Pattern | Layer | How you build it |
|---|---|---|
| **Single-shot** (one call, no tools) | Inside | The built-in runner without tools. |
| **ReAct** (reason, call a tool, observe, repeat) | Inside | The built-in runner: a tool-calling loop using the model's native function calling. |
| **Classifier** | Inside | A [decision interface](interfaces.md#decisions), often with a small local model. |
| **Event-driven** | Inside | An event system posts CloudEvents to an interface as [asynchronous runs](interfaces.md#runs); the gate drops duplicates. |
| **Supervisor** | Model | An agent whose tools are other agents; the model decides whom to call. A call cannot come back to an agent already in the chain. |
| **Handoff** (another agent takes over a conversation) | Model | Not built in: sessions stay with one agent. A supervisor answers with the help of its peers, or your front end starts a new session with the other agent. |
| **Chaining, routing, parallel** | Flow | Steps with `dependsOn`, a `route` step, steps that run at once. See [flow patterns](flows.md#patterns). |
| **Plan-and-execute** | Flow | One agent plans, a `forEach` step runs a worker per task. |
| **Reflection** (review and improve) | Flow | `evaluate` on a step: a reviewer sends feedback until it accepts. |
| **Human in the loop** | Flow or tool | An `approval` step in a Flow, or [approval on a tool](tools.md#approval) for a single call. |

Prefer the Flow layer when you know the steps in advance: each repetition has a limit, every step is recorded, and you can test it. A custom runner can plan or reflect inside one agent, but CrewKube then sees only one run. Runner-specific loop options go into `runner.config`.

## The smallest agent

Instructions and a model configure the agent; `provider` names a [ModelProvider](models.md#model-providers) in the namespace. To invoke it, allow at least one caller:

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: classifier
spec:
  instructions: Classify customer requests.
  model:
    provider: openai
    name: gpt-5
  callers:
    - serviceAccount: support-api
```

Without `interfaces`, the agent gets a default interface `ask` version `v1`: JSON input with a string `prompt` and JSON output with a string `text`, at `POST /v1/interfaces/ask/v1`, callable by `callers`. Once you declare `interfaces`, list callers on each interface instead. Runner, resources, health checks, deadline, and concurrency have defaults. Nothing is open by default: without callers, no one can call the agent.

## What the operator creates

For each Agent, the operator creates and owns:

- a **Deployment** running the runner and the [CrewKube gate](gate.md)
- a **ClusterIP Service**, the agent's stable address
- a **ServiceAccount**, the agent's identity
- an immutable **ConfigMap** holding the effective configuration for each workload revision
- an **ingress NetworkPolicy** that admits only the gate, and an **egress NetworkPolicy** that allows only the Agent's declared destinations (its model or the model gateway, its tools, its skill registries, the trace collector), so the agent reaches no other Pod and never the internet, where the network plugin enforces them
- a **PodDisruptionBudget** when the agent runs more than one replica

<figure markdown="span" id="figure-2-2">
  ![What the operator generates for one Agent](../assets/diagrams/generated-resources.svg)
  <figcaption>Figure 2.2 · What the operator creates for one Agent</figcaption>
</figure>

Deleting the Agent removes these objects. Services and Secrets the agent only references are left untouched.

## Lifecycle

- **Independent rollouts.** A workload revision references its own immutable configuration. During a rolling update, replicas can serve different revisions until the old replicas stop accepting calls.
- **Safe failures.** An invalid spec is not applied. A running agent keeps its last good configuration, and its status explains why.
- **Any order.** Cross-resource references are checked during reconciliation, so GitOps can apply files in any order.
- **Revisions.** Each change creates an immutable revision: the configuration, image digests, model, skill contents, and tool versions. Every run records the revision that served it, for audit and regression analysis.

## Execution modes

<figure markdown="span" id="figure-2-3">
  ![Deployment mode keeps one Pod per agent; OnDemand runs Pods only while called](../assets/diagrams/execution-modes.svg)
  <figcaption>Figure 2.3 · Execution modes: Deployment and OnDemand</figcaption>
</figure>

| `workload.mode` | Fits |
|---|---|
| `Deployment` (default) | Agents called often. At least one replica, scaled on active runs. |
| `OnDemand` (v0.3) | Agents called rarely. Scales to zero through [KEDA](https://keda.sh/), which must be installed in the cluster; without it, such an Agent is not deployed and says why. The first call waits for a cold start. |
| `Job` (v0.4) | Batch, long, or isolated work: each asynchronous run gets its own Kubernetes Job; synchronous calls are refused. |

### OnDemand

An `OnDemand` agent needs [KEDA](https://keda.sh/) and its [HTTP add-on](https://keda.sh/http-add-on/latest/) (0.16 or later) in the namespace the chart value `agents.onDemand.kedaNamespace` names (default `keda`):

```sh
helm repo add kedacore https://kedacore.github.io/charts
helm install keda kedacore/keda --namespace keda --create-namespace
helm install http-add-on kedacore/keda-add-ons-http --namespace keda
```

```yaml
spec:
  workload:
    mode: OnDemand
    onDemand:
      maxReplicas: 4      # default 10
      idleTimeout: 10m    # default 5m: scale to zero after this long without calls or runs
```

Callers keep the agent's address `http://<agent>.<namespace>.svc`. Its Service sends calls to the add-on's interceptor, which holds a call while the first Pod starts and passes it on unchanged, `Authorization` included: the gate checks the caller as always. The cold start counts against the call's deadline. Asynchronous runs keep the agent running while they are queued or running, even with no call open: KEDA reads their count from the operator.

The operator generates a KEDA `ScaledObject` and an `InterceptorRoute` for the agent, and a Service `<agent>-pods` for its Pods. `replicas` is refused with `OnDemand`. While no replica runs, `WorkloadReady` is `True` with reason `ScaledToZero`. Without KEDA or the interceptor, the Agent is not rolled out and `ResolvedRefs` is `False` with reason `OnDemandUnavailable`.

### Job

A `Job` agent runs each asynchronous run in a Kubernetes Job of its own, with the same gate and runner as a Deployment: one run never shares a Pod, its memory, or its files with another, and a long run does not hold a replica.

```yaml
spec:
  limits:
    concurrency: 2   # Jobs at a time
  workload:
    mode: Job
```

Its Deployment keeps gates without a runner (`replicas`, default 1) that check callers and inputs like any gate, store the run, and answer `202`; a synchronous call gets `405 SyncNotSupported`, so an interface with a `session` is refused. The operator starts a Job `run-<run ID>` for each queued run, oldest first, while fewer than `limits.concurrency` run. The Job's gate claims only that run and exits when it ended; the runner is a sidecar that stops with it. Reads, events, and cancellation go through the agent's address as always. A finished Job is deleted after an hour; the run stays in the run store. A Job that fails before its gate claims the run leaves the run queued until the Job is deleted, then it gets a new one.

## Status

Agents report the conditions `ResolvedRefs`, `WorkloadReady`, `Ready`, and `Degraded` (a model, peer, or tool is failing), each with actionable reasons, plus the agent's endpoint and current revision. Readiness and liveness never depend on a model provider, so a provider outage causes errors, not restart storms.

For a failed rollout, start with the Agent's `ResolvedRefs`, `WorkloadReady`, and `Ready` conditions and their observed generation. Then inspect Pod events, followed by gate and runner logs. If the Pod is ready but calls fail, inspect caller authorization, the downstream error code, and the gate audit record. Treat a provider outage separately from probe failures.

## Profiles

!!! info "From v0.4"

When a team's agents share a model, limits, and resources, put them in an **AgentProfile** and name it in each agent:

```yaml
apiVersion: crewkube.com/v1alpha1
kind: AgentProfile
metadata:
  name: small-local
spec:
  model:
    provider: local
    name: qwen3:4b
  limits:
    concurrency: 8
---
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: router
spec:
  profile: small-local
  instructions: Route support tickets.
  callers:
    - serviceAccount: support-api
```

The agent's own values win, field by field, and an [AgentPolicy](policies.md) still sets the ceilings. A profile holds only defaults for `model`, `runner`, `limits`, and `workload`; what an agent does and who may call it stay in the agent. Changing a profile rolls out exactly the agents that name it. Fields: [AgentProfile](../reference/agentprofile.md).

## Grouping agents in an Application

An optional `Application` groups agents and reports aggregate readiness, organizational ownership labels, and dependencies. Metrics and cost summaries depend on the available source data. It never creates or templates workloads. An agent joins by naming the Application in `spec.applicationRef`, the same way a Service selects Pods. Deleting an Application does not affect its agents.

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Application
metadata:
  name: incident-response
spec: {}
```
