# Agent

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Agent
```

| Field | Type | Meaning |
|---|---|---|
| `spec.instructions` | string, required | The system prompt handed to the runner. |
| `spec.model.provider` | string, required | Name of a [ModelProvider](modelprovider.md) in the agent's namespace. |
| `spec.model.name` | string, required | The model's name at the provider, for example `qwen3:0.6b` or `gpt-5`. |
| `spec.runner.harness` | string | The runner. Only `nano`, the built-in runner, is supported in v0.1 (default). |
| `spec.runner.image` | string | Overrides the runner image. |
| `spec.skills[].name` | string | A [Skill](skill.md) in the agent's namespace. |
| `spec.skills[].ignoreScripts` | bool | Load only the instructions and files of a skill with scripts. Required for such skills on nano, which cannot run code. |
| `spec.interfaces[]` | list | The agent's operations; see [Interface](#interface). Without interfaces, the agent has the default interface `ask/v1`: input `{"prompt": string}`, output `{"text": string}`. |
| `spec.callers[]` | list of [Caller](#caller) | The allowed callers of the default interface. Refused together with `interfaces`. |
| `spec.limits.concurrency` | int | Calls one replica serves at once. Default 4. More calls get `503 Overloaded` with `Retry-After`. |
| `spec.limits.budget.maxDuration` | duration | Deadline of one call, at least `1s`. Default `60s`. |
| `spec.limits.budget.maxModelCalls` | int | Most model calls one call may make. |
| `spec.limits.budget.maxTokens` | int | Most tokens one call may use. |
| `spec.workload.replicas` | int | Replicas. Default 1. |
| `spec.workload.resources.gate` | ResourceRequirements | Resources of the `crewkube-gate` container. Default requests 50m CPU, 64Mi memory. |
| `spec.workload.resources.runner` | ResourceRequirements | Resources of the runner container. Default requests 100m CPU, 128Mi memory. |
| `status.endpoint` | string | The agent's in-cluster address, `http://<name>.<namespace>.svc`. |
| `status.configDigest` | string | Digest of the effective configuration the agent runs; recorded in every audit line. |
| `status.conditions` | list | `ResolvedRefs`, `WorkloadReady`, `Ready`; see [condition reasons](conditions.md). |

## Interface

| Field | Type | Meaning |
|---|---|---|
| `name` | string, required | Part of the route `/v1/interfaces/{name}/{version}`. |
| `version` | string, required | Such as `v1`. A deployed version cannot change incompatibly. |
| `description` | string | Shown in discovery and OpenAPI. |
| `instructions` | string | Added to the agent's instructions for this interface. |
| `inputSchema` | JSON Schema 2020-12, required | Schema of the request body. |
| `outputSchema` | JSON Schema 2020-12 | Schema of the response body. Not with `decision`. |
| `decision.options` | map of name to description | Makes this a decision interface: the answer is one option. Adding or renaming an option needs a new version. |
| `decision.reason` | bool | Adds a short `reason` to the answer. |
| `decision.examples[]` | `{input, decision}` | Example inputs and their decisions for the model. Each input must match `inputSchema`, each decision must be an option. |
| `allowedCallers[]` | list of [Caller](#caller) | Who may call this interface. Without callers, nobody can. |

A decision interface answers `{"decision": <option>, "unsure": false}`, plus `"reason"` when `decision.reason` is set. Its generated schema appears in OpenAPI. Confidence and `unsure: true` follow in v0.2.

## Caller

| Field | Meaning |
|---|---|
| `serviceAccount` | A ServiceAccount of the agent's namespace. |
| `agent` | An Agent of the agent's namespace; it calls with its own ServiceAccount. |

Removing a caller revokes its access as soon as the agent's gate has the new configuration; the caller needs no change.
