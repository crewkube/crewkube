# Policies and profiles

Built in · needs nothing more than the chart.
{ .ck-tier }

An **AgentPolicy** sets rules for the agents of a namespace: which models they may use, how far their limits may go, and which guardrails they must have. Agent authors write agents; a namespace admin writes the policy, and authors cannot weaken it.

<figure markdown="span" id="figure-10-1">
  ![The agent author writes the Agent, the policy admin writes the AgentPolicy; the operator derives revision-specific workload configuration and a separate policy overlay; the gate enforces it on every request and calls optional guard agents](../assets/diagrams/governance.svg)
  <figcaption>Figure 10.1 · Evaluated once by the operator, enforced on every request by the gate</figcaption>
</figure>

## Limits, guardrails, and policies

Three things, each with one job:

| | What it is | Where | Written by |
|---|---|---|---|
| **Limits** | The agent's own budget, concurrency, and native tools | `spec.limits` in the [Agent](agent.md) | Agent author |
| **Guardrails** | Checks on the content of inputs, outputs, and tool results | `guardrails` on an [interface](interfaces.md#guardrails), or required by a policy | Agent author or policy admin |
| **AgentPolicy** | Rules for many agents: allowed models, ceilings for limits, required guardrails | Its own resource, one or more per namespace | Namespace admin |

A guardrail runs on every request. A policy never runs itself: CrewKube merges it into the configuration of each agent it matches.

## Define a policy

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentPolicy
metadata:
  name: production
  namespace: support
spec:
  agentSelector:                 # empty: every agent in the namespace
    matchLabels:
      crewkube.com/env: production
  models:
    enforcement: Hard            # every rule says Hard or Soft
    allowed:                     # ModelProviders of the namespace, by name
      - provider: local
      - provider: hosted
        name: gpt-5
  limits:                        # ceilings
    enforcement: Soft
    budget:
      maxDuration: 2m
      maxModelCalls: 20
      maxTokens: 200000
      maxCost: "2"               # in the cluster's currency
  sessions:
    enforcement: Hard
    maxTtl: 168h
  guardrails:                    # added to every matching agent
    input:
      - check: pii
        action: redact
    output:
      - check: secrets
        action: block
```

| Field | Effect |
|---|---|
| `agentSelector` | Which agents of the namespace the policy applies to. |
| `models` | Agents may use only these [model providers](models.md#model-providers) and models, and only these provider-run tools (`serverTools`; none unless listed). |
| `enforcement` | On each rule: `Hard` or `Soft` (see below). |
| `limits` | Ceilings. An agent may set lower values, never higher. |
| `guardrails` | Required guardrails, in the same form as on an interface. Agents can add their own, not remove these. |
| `sessions.maxTtl` | The longest time a conversation may be kept. |
| `approvals` | Tools that must declare an [approval](tools.md#approval), by name or by the agent, Service, or ToolProvider they call. |
| `memory.maxRetention` | The longest time a [memory](memory.md) used by the agents may keep a record. |
| `runtime.runtimeClassNames` | The RuntimeClasses the agents must run under, such as a [sandbox](security.md#sandbox-runtimes). |
| `egress.allowedHosts` | The hosts that [ToolProviders outside the cluster](../reference/toolprovider.md#servers-outside-the-cluster) used by the agents may name, such as `*.example.com`. The egress gateway checks a `Hard` rule again at every call. |
| `evaluations.required` | A new configuration rolls out only after its [evaluations](../reference/agentevaluation.md#gating-rollouts) passed on it. |


A policy never grants access: who may call an agent is decided only by that agent's `allowedCallers`. Image registries, signatures, and Pod security stay with the Kubernetes admission tools you already run.

## Several policies

When several policies match an agent, **the most restrictive wins**:

- the lowest ceiling of each limit,
- only the models every policy allows,
- every required guardrail; if two name the same check, the stronger action wins (`block`, then `redact`, then `flag`).

Policy guardrails run first on inputs, so personal data is redacted before anything else sees it, and last on outputs, so the policy has the final say. A budget a caller sends is capped at the ceiling, not refused.

## Who checks what

| | Checks |
|---|---|
| **Operator** | When an agent or a policy changes: merges them, and refuses or suspends agents that break a `Hard` rule. |
| **CrewKube gate** | On every request: limits, ceilings, and every guardrail. It never reads policies itself. |
| **Guard agent** | On request of a guardrail: answers allow or block with a reason. The gate acts on it. |
| **Runner** | Nothing. |

## Hard and soft rules

Each rule says how strictly it is enforced:

| | `Hard` | `Soft` |
|---|---|---|
| An agent change breaks the rule | Not rolled out; the previous version keeps serving | Rolled out |
| A policy change makes a running agent break the rule | The agent is suspended: it answers every call with `PolicyViolation` until the agent or the policy is fixed | Keeps serving |
| Status | The agent is marked as not compliant, naming the policy, rule, and field | Same |

Introduce a new rule as `Soft`, check the policy's status for violations, then switch it to `Hard`. Required guardrails and caps on the budgets callers send always apply, whichever mode the other rules use.

## When a policy changes

Policy changes take effect without restarting anything. Activation depends on operator reconciliation, kubelet ConfigMap propagation (often a minute), and the gate's reload every 10 seconds. Check the applied policy digest on every replica (`crewkube_gate_policy_applied`) to confirm convergence. Requests already running finish under the old rules. To stop an agent at once, scale it to zero. Each audit line records the policy digest its gate applied.

## Status

```console
$ kubectl get agentpolicies
NAME         AGENTS   VIOLATIONS    AGE
production   12       ["billing"]   3d
```

Each agent shows the condition `PolicyCompliant`, the policies that apply to it (`status.policies`), and its budget under the ceilings (`status.effectiveBudget`). Every audit line records the applied policy digest and every guardrail decision.

## Permissions

The Helm chart includes one role, `crewkube-author`, for every CrewKube resource. To keep agent authors from changing policies, leave `AgentPolicy` out of their RBAC.

## Guard agents for many agents

A guard agent checks callers like any agent. So that one guard can serve every agent a policy covers, allow them by selector:

```yaml
allowedCallers:
  - agentSelector: {}       # every agent in this namespace
```

## Profiles

When a team's agents share a model, limits, and resources, put them in an **AgentProfile** and name it in each agent:

```yaml
apiVersion: crewkube.com/v1beta1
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
apiVersion: crewkube.com/v1beta1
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

Reference: [AgentPolicy](../reference/agentpolicy.md), [AgentProfile](../reference/agentprofile.md).

[Next: Runs and events](runs.md){ .md-button .md-button--primary }
