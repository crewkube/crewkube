# AgentPolicy

Concept: [Policies and profiles](../concepts/policies.md)

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentPolicy
```

Rules for the Agents of its namespace: allowed models, ceilings for limits, session bounds, required guardrails, and tools that need an approval. The operator evaluates it; each agent's gate enforces it. A policy never grants access. See [Policies](../concepts/policies.md) for how rules combine and take effect.

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentPolicy
metadata:
  name: production
  namespace: support
spec:
  agentSelector:
    matchLabels:
      crewkube.com/env: production
  models:
    enforcement: Hard
    allowed:
      - provider: local
      - provider: hosted
        name: gpt-5
  limits:
    enforcement: Soft
    budget:
      maxDuration: 2m
      maxModelCalls: 20
  sessions:
    enforcement: Hard
    maxTtl: 168h
  guardrails:
    input:
      - check: pii
        action: redact
      - agent: prompt-guard
  approvals:
    enforcement: Hard
    tools: [refundOrder]
    services: [billing]
```

| Field | Type | Meaning |
|---|---|---|
| `agentSelector` | label selector | The Agents of the namespace the policy covers. Empty: every Agent. |
| `models.enforcement` | `Hard` or `Soft`, required | See [Enforcement](#enforcement). |
| `models.allowed[]` | `{provider, name}` | A [ModelProvider](modelprovider.md) of the namespace, by name, and optionally one model of it. An Agent's `model` must match an entry. Absent allows every model. |
| `models.serverTools[]` | strings | The provider-run tools an Agent may list in `model.serverTools`. Absent or empty allows none, so any `models` rule caps them. |
| `limits.enforcement` | `Hard` or `Soft`, required | |
| `limits.budget` | the `spec.limits.budget` fields of an [Agent](agent.md) | Ceilings. An Agent value above one is a violation; an unset value becomes the ceiling. The gate also caps every budget a caller sends at them. |
| `limits.maxArtifactBytes` | quantity | Ceiling of the Agent's `limits.maxArtifactBytes` (default 100Mi counts). The gate never stores a larger [artifact](http-api.md#artifacts). |
| `sessions.enforcement` | `Hard` or `Soft`, required | |
| `sessions.maxTtl` | duration, required | The longest session `ttl` an interface may set (default `ttl` 24h counts). |
| `approvals.enforcement` | `Hard` or `Soft`, required | |
| `approvals.tools[]`, `.agents[]`, `.services[]`, `.toolProviders[]` | names, at least one list | Tools that must declare [`approval`](agent.md#tool): by tool name, or by the peer Agent, Service, or ToolProvider they call. A matching tool without one is a violation. |
| `memory.enforcement` | `Hard` or `Soft`, required | |
| `memory.maxRetention` | duration | The longest `retention.ttl` of an [AgentMemory](agentmemory.md) a covered Agent may use (default ttl 90 days counts). The gate also keeps no record longer, whatever the memory says. |
| `memory.maxRecords` | int, 1–10000000 | The most records of an AgentMemory a covered Agent may use, all partitions: a memory without `maxRecords` or with a higher one is a violation. The gate also refuses saves over it (`MemoryFull`). A `memory` rule names `maxRetention`, `maxRecords`, or both. |
| `runtime.enforcement` | `Hard` or `Soft`, required | |
| `runtime.runtimeClassNames` | list of strings, required | The RuntimeClasses covered Agents may run under (`workload.runtimeClassName`); an Agent without one violates the rule. |
| `egress.enforcement` | `Hard` or `Soft`, required | |
| `egress.allowedHosts[]` | strings, required | Hosts the [ToolProviders outside the cluster](toolprovider.md#servers-outside-the-cluster) of covered Agents may name: `api.example.com`, or `*.example.com` for any name under `example.com`, each optionally with `:port` (without one, any port). A tool on an outside ToolProvider whose host matches none is a violation; under `Hard` the egress gateway also refuses the call. ToolProviders in the cluster are not checked. Without an egress rule, any host is allowed. |
| `evaluations.required` | bool, required | `true`: a covered Agent rolls out a new configuration only after its `OnRevision` [evaluations](agentevaluation.md#gating-rollouts) passed on it; the previous one keeps serving. |
| `guardrails` | [Guardrails](agent.md#guardrail) | Required on every interface of the covered Agents, always applied. Input and tool-result guardrails run before the Agent's own, output guardrails after them; the same check twice keeps the stronger action. A guard agent the operator cannot resolve is left out, and the gate then blocks, as for a guard that does not answer. |

## Several policies

The most restrictive wins: the lowest ceiling of each budget field, only the models, provider-run tools, and egress hosts every policy allows, the union of required guardrails. Each violation counts under the mode of the policy whose rule it breaks, so one `Hard` policy is enough to refuse or suspend.

## Enforcement

| | `Hard` | `Soft` |
|---|---|---|
| An Agent change violates the rule | Not rolled out: `Ready` is `LastConfiguration` while the previous revision serves, or `PolicyViolation` for a new Agent | Rolled out |
| A policy change makes the running Agent violate it | Suspended: its gate answers every call `503 PolicyViolation`; `Ready` is `False/PolicyViolation`; the Pods keep running | Keeps serving |
| Always | `PolicyCompliant=False` names the policy, rule, and field | Same |

## How it reaches the gate

The operator writes the merged settings into a ConfigMap `<agent>-policy`, mounted into the gate only and not part of the agent's revision, so a policy change never restarts a Pod. The kubelet refreshes the file, which can take a minute or more; the gate re-reads it every 10 seconds and swaps it atomically, so requests in flight finish under the old settings. An invalid file is ignored and counted in `crewkube_gate_policy_reload_errors_total`. `crewkube_gate_policy_applied{digest}` and the audit line's `policy` field show the digest a replica applies.

## Status

| Field | Meaning |
|---|---|
| `status.matchedAgents` | How many Agents the policy covers. |
| `status.violations[]` | `{agent, rule, field, enforcement}` for each violation of this policy. |

```console
$ kubectl get agentpolicies
NAME         AGENTS   VIOLATIONS   AGE
production   12       ["billing"]  3d
```

Each covered Agent reports `status.policies`, `status.effectiveBudget` (its budget under the ceilings), and the condition `PolicyCompliant`.

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/agentpolicy.md"
