# AgentProfile

Concept: [Policies and profiles](../concepts/policies.md#profiles)

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentProfile
```

Defaults that a team's Agents share: model, runner, limits, and workload. An Agent names at most one profile with `spec.profile` and uses it only then: there is no implicit default profile. See [Profiles](../concepts/policies.md#profiles).

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentProfile
metadata:
  name: small-local
  namespace: support
spec:
  model:
    provider: local
    name: qwen3:4b
  limits:
    concurrency: 8
    budget:
      maxDuration: 30s
  workload:
    resources:
      runner:
        requests:
          memory: 96Mi
```

| Field | Type | Meaning |
|---|---|---|
| `spec.model` | as `spec.model` of an [Agent](agent.md) | The default model. An Agent that names the profile may leave out its own `model`. |
| `spec.runner` | as `spec.runner` of an Agent | The default runner. |
| `spec.limits` | as `spec.limits` of an Agent | Default limits. |
| `spec.workload` | as `spec.workload` of an Agent | Default mode, replicas, and resources. |
| `status.usedBy` | int | The Agents of the namespace that name the profile. |

At least one of the four is set. A profile cannot set instructions, interfaces, callers, tools, skills, or memory: what an agent does and who may reach it stay in the Agent.

**Precedence.** Field by field, the Agent's own value wins over the profile's, and the profile's over the platform defaults. Objects merge per field, for example `limits.budget` or the `requests` of a container; a list or a value is taken whole. An [AgentPolicy](agentpolicy.md) stays the ceiling over the result.

**Rollout.** The merged values are part of each Agent's configuration, so changing a profile rolls out the Agents that name it, and only them. An Agent that names a missing profile reports `ResolvedRefs=False` with `ProfileNotFound`; a running one keeps its last configuration.

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/agentprofile.md"
