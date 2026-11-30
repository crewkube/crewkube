# Agent

An `Agent` declares one executable agent. Applying it creates everything the agent needs to run and be called.

## Spec sections

| Section | Meaning |
|---|---|
| `instructions` | What the agent does and how: the system prompt handed to the runner. |
| `model` | Provider, model name, optional endpoint (for a gateway), and optional credential reference. The runner owns the model call. |
| `runner` | Optional. Harness name (default `pydantic-ai`, the built-in runner), runner image for other harnesses, contract version, and configuration. |
| `skills` | [Skills](skills.md) the agent may load, by name. |
| `interfaces` | Operations callers can invoke: name, version, input and output schemas, and allowed callers. |
| `tools` | Operations the agent may call. Each has a description and exactly one target. |
| `policy` | Runtime limits and permissions: deadlines, concurrency, tool-call budgets, allowed native tools for custom runners. |
| `workload` | Replicas or autoscaling, compute resources, and credential mounts. |

## What the operator creates

For each Agent, the operator creates and owns:

- a **Deployment** running the runner image
- a **ClusterIP Service**, the agent's stable address
- a **ServiceAccount**, the agent's identity
- a **ConfigMap** holding the effective configuration
- an **egress NetworkPolicy**, where the platform supports it

Deleting the Agent removes these objects. Services and Secrets the agent only references are left untouched.

## Lifecycle

- **Independent rollouts.** A configuration checksum on the Pod template means only agents whose configuration changed roll out.
- **Safe failures.** An invalid spec is not applied. A running agent keeps its last good configuration, and its status explains why.
- **Any order.** Cross-resource references are checked during reconciliation, so GitOps can apply files in any order.

## Status

Agents report the conditions `ResolvedRefs`, `WorkloadReady`, and `Ready`, each with actionable reasons, plus the agent's endpoint.

## Grouping agents in an Application

An optional `Application` groups agents and reports aggregate readiness. An agent joins by naming the Application in `spec.applicationRef`, the same way a Service selects Pods. Deleting an Application does not affect its agents.

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Application
metadata:
  name: incident-response
spec: {}
```
