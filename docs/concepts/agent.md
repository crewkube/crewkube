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
| `model` | Provider, model name, optional endpoint (for a gateway), and optional credential reference. The runner owns the model call. |
| `runner` | Optional. Harness name (default `pydantic-ai`, the built-in runner), runner image for other harnesses, contract version, and configuration. |
| `skills` | [Skills](skills.md) the agent may load, by name. |
| `interfaces` | [Interfaces](interfaces.md): operations callers can invoke: name, version, input and output schemas, and allowed callers. |
| `tools` | [Tools](tools.md): operations the agent may call. Each has a description and exactly one target. |
| `memory` | Long-term [memories](memory.md) the agent uses, by name, read-only or read-write (v0.4). |
| `limits` | The agent's own limits: a budget for the whole request (duration, delegation depth, agent, tool, and model calls, tokens), concurrency, allowed native tools for custom runners. An [AgentPolicy](policies.md) can set ceilings. |
| `workload` | Execution mode, replicas or autoscaling, compute resources, and `allowInternetEgress`, which a model hosted outside the cluster needs ([Security](security.md)). |

## Agent patterns

An Agent has no `type` field. The Agent says **what** it does; the [runner](runner.md) decides **how** it reasons. Common patterns map to CrewKube like this:

| Pattern | How you build it |
|---|---|
| **ReAct** (reason, call a tool, observe, repeat) | The built-in runner: a tool-calling loop using the model's native function calling. |
| **Single-shot** (one call, no tools) | The built-in runner without tools. |
| **Classifier or router** | A [decision interface](interfaces.md#decisions) on the built-in runner, often with a small local model. |
| **Plan-and-execute, reflection** | A custom runner whose harness does it, or instructions in the built-in runner. |
| **Supervisor or orchestrator** | An agent whose tools are other agents; the model decides whom to call. |
| **Fixed pipeline** | A [Flow](flows.md); you decide the order. |
| **Parallel fan-out** | A Flow with steps that do not depend on each other. |

In short, the runner shapes the loop inside one agent, tools connect agents dynamically, and Flows connect them in a fixed order. Runner-specific loop options go into `runner.config`.

## The smallest agent

Instructions and a model configure the agent. To invoke it, allow at least one caller. A model hosted outside the cluster also needs the agent to allow internet egress:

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
    credentialsRef:
      name: model-credentials
      key: api-key
  callers:
    - serviceAccount: support-api
  workload:
    allowInternetEgress: true   # the model is hosted outside the cluster
```

Without `interfaces`, the agent gets a default interface `ask` version `v1`: JSON input with a string `prompt` and JSON output with a string `text`, at `POST /v1/interfaces/ask/v1`, callable by `callers`. Once you declare `interfaces`, list callers on each interface instead. Runner, resources, health checks, deadline, and concurrency have defaults. Nothing is open by default: without callers, no one can call the agent.

## What the operator creates

For each Agent, the operator creates and owns:

- a **Deployment** running the runner and the [CrewKube gate](runner.md#the-crewkube-gate)
- a **ClusterIP Service**, the agent's stable address
- a **ServiceAccount**, the agent's identity
- an immutable **ConfigMap** holding the effective configuration for each workload revision
- an **ingress NetworkPolicy** that admits only the gate, and an **egress NetworkPolicy** that allows in-cluster destinations only, plus HTTPS to the internet if the agent sets `allowInternetEgress`, where the network plugin enforces them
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
| `OnDemand` (v0.3) | Agents called rarely. Scales to zero through KEDA or Knative; the first call waits for a cold start. |
| `Job` (v0.4) | Batch and isolated work: each asynchronous run gets its own Kubernetes Job. |

## Status

Agents report the conditions `ResolvedRefs`, `WorkloadReady`, `Ready`, and `Degraded` (a model, peer, or tool is failing), each with actionable reasons, plus the agent's endpoint and current revision. Readiness and liveness never depend on a model provider, so a provider outage causes errors, not restart storms.

For a failed rollout, start with the Agent's `ResolvedRefs`, `WorkloadReady`, and `Ready` conditions and their observed generation. Then inspect Pod events, followed by gate and runner logs. If the Pod is ready but calls fail, inspect caller authorization, the downstream error code, and the gate audit record. Treat a provider outage separately from probe failures.

## Grouping agents in an Application

An optional `Application` groups agents and reports aggregate readiness, organizational ownership labels, and dependencies. Metrics and cost summaries depend on the available source data. It never creates or templates workloads. An agent joins by naming the Application in `spec.applicationRef`, the same way a Service selects Pods. Deleting an Application does not affect its agents.

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Application
metadata:
  name: incident-response
spec: {}
```
