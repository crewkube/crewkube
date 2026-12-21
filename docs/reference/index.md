# Reference

This page describes the API that v0.1 implements: the resources in `crewkube.com/v1alpha1`, the HTTP API of every agent, and the `kubectl crewkube` plugin. [Concepts](../concepts/index.md) describe the complete design, including what later versions add.

| Reference | Status |
|---|---|
| `Agent` API | v0.1 |
| `ModelProvider` API | v0.1 |
| `Skill` API (inline skills) | v0.1; OCI sources in v0.2 |
| Agent HTTP API | v0.1 |
| Runtime contract (synchronous execution) | v0.1; conformance suite for custom runners in v0.2 |
| `Application` API | In design (v0.2) |
| `Flow` and `FlowRun` APIs | In design (v0.3) |
| `AgentPolicy` API | In design (v0.3) |
| `AgentMemory` API | In design (v0.4) |
| `AgentKnowledge` API | In design (v0.4) |

`kubectl explain agent.spec` shows the same fields from the installed CRDs.

## Agent

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Agent
```

| Field | Type | Meaning |
|---|---|---|
| `spec.instructions` | string, required | The system prompt handed to the runner. |
| `spec.model.provider` | string, required | Name of a [ModelProvider](#modelprovider) in the agent's namespace. |
| `spec.model.name` | string, required | The model's name at the provider, for example `qwen3:0.6b` or `gpt-5`. |
| `spec.runner.harness` | string | The runner. Only `nano`, the built-in runner, is supported in v0.1 (default). |
| `spec.runner.image` | string | Overrides the runner image. |
| `spec.skills[].name` | string | A [Skill](#skill) in the agent's namespace. |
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
| `status.conditions` | list | `ResolvedRefs`, `WorkloadReady`, `Ready`; see [condition reasons](#condition-reasons). |

### Interface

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

### Caller

| Field | Meaning |
|---|---|
| `serviceAccount` | A ServiceAccount of the agent's namespace. |
| `agent` | An Agent of the agent's namespace; it calls with its own ServiceAccount. |

Removing a caller revokes its access as soon as the agent's gate has the new configuration; the caller needs no change.

## ModelProvider

```yaml
apiVersion: crewkube.com/v1alpha1
kind: ModelProvider
```

| Field | Type | Meaning |
|---|---|---|
| `spec.type` | string, required | `openai`, `anthropic`, `gemini`, `azure-openai`, or `openai-compatible`. |
| `spec.url` | string | Base URL of the provider's API. Defaults exist for `openai`, `anthropic`, and `gemini`; required for the others. |
| `spec.credentialRef` | `{name, key}` | The Secret key with the API key. The Secret must name this provider in its annotation `crewkube.com/usable-by: modelprovider/<name>` (comma-separated for several, or `*` for every provider). The admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.access[].agentSelector` | LabelSelector | Which Agents of the namespace may use the provider; an Agent matching any entry may. Default: every Agent. |
| `status.gateway` | bool | `true` when Agents reach the provider through the namespace's model gateway. |
| `status.usedBy` | int | Number of Agents using the provider. |
| `status.conditions` | list | `Ready`. |

A provider with a key, or with a URL outside the cluster, is reached through a model gateway that CrewKube runs in the namespace. The gateway holds the key and is the only workload with internet access. A provider in the cluster without a key is called directly by each agent's gate.

## Skill

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Skill
```

| Field | Type | Meaning |
|---|---|---|
| `spec.description` | string, required | What the skill is for and when to use it; all the model sees until it loads the skill. |
| `spec.instructions` | string, required | The steps the agent follows once it loads the skill. Together with the description it becomes `SKILL.md`. |
| `spec.files` | map of path to text | Other files by clean relative path, such as `references/api.md`. Files under `scripts/` are scripts. |
| `spec.requires.tools[]` | strings | Tools an Agent must declare to use the skill. Agents declare no tools in v0.1, so a skill with this field cannot be used yet. |
| `status.source`, `status.digest`, `status.files`, `status.scripts`, `status.usedBy` | | Where the skill comes from (`inline`), its content digest, its files, whether it has scripts, and how many Agents use it. |

The skill name has lowercase letters, digits, and single hyphens, at most 64 characters. An inline skill has at most 256 KiB.

## Condition reasons

Agent:

| Reason | Condition | Meaning |
|---|---|---|
| `Ready` | `Ready` | The agent accepts calls. |
| `LastConfiguration` | `Ready` (True) | The agent serves its last valid configuration; `ResolvedRefs` says what is wrong with the current spec. |
| `NoAllowedCallers` | `Ready` | Deployed, but no interface has an allowed caller. |
| `RollingOut`, `Available` | `WorkloadReady` | The Deployment is rolling out, or all replicas are available. |
| `ModelProviderNotFound`, `ModelProviderNotReady`, `ModelProviderAccessDenied` | `ResolvedRefs` | The ModelProvider is missing, not ready, or does not admit this Agent. |
| `SkillNotFound`, `SkillNotReady`, `SkillsTooLarge` | `ResolvedRefs` | A skill is missing or invalid, or the skills together are too large. |
| `SkillToolMissing` | `ResolvedRefs` | A skill requires a tool the Agent does not declare. |
| `UnsupportedCapability` | `ResolvedRefs` | A skill has scripts, the runner cannot run code, and `ignoreScripts` is not set. |
| `UnsupportedRunner` | `ResolvedRefs` | A runner other than `nano`. |
| `InvalidSchema`, `InvalidLimits` | `ResolvedRefs` | An interface or a limit is invalid. |
| `IncompatibleInterfaceChange` | `ResolvedRefs` | A change would break callers of a deployed version; add a new version instead. |
| `OwnershipConflict` | `Ready` | An object the operator would create already exists and belongs to someone else. |

ModelProvider: `SecretNotFound`, `SecretKeyMissing`, `SecretNotUsable`, `GatewayUnavailable`. Skill: `InvalidSkill`.

## HTTP API

Every agent's Service listens on port 80. Every route except `/health/*` needs `Authorization: Bearer <ServiceAccount token>` with the audience `crewkube.com/<namespace of the agent>`.

| Route | Meaning |
|---|---|
| `POST /v1/interfaces/{name}/{version}` | Call an interface. The body is the input, the response body is the output; both are JSON and checked against the schemas. At most 1 MiB. |
| `GET /v1/interfaces` | The interfaces the caller may call. |
| `GET /v1/interfaces/{name}/{version}` | One interface with its input and output schema. |
| `GET /v1/openapi.json` | An OpenAPI 3.1 document of every interface version the caller may call. |
| `GET /health/live`, `GET /health/ready` | Probes. |

The response header `Crewkube-Run-Id` carries the run ID, which the audit line and traces record.

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details (`application/problem+json`) with a `code`:

| Status | `code` | Meaning |
|---|---|---|
| 400 | `InvalidInput` | The input does not match the interface's schema. |
| 401 | `Unauthenticated` | No token, or a token that is invalid, expired, or for another audience. |
| 403 | `Forbidden` | The caller is not allowed on this interface. |
| 404 | `NotFound` | Unknown interface or version. |
| 413 | `PayloadTooLarge` | The body is larger than 1 MiB. |
| 422 | `BudgetExceeded` | The call reached `maxModelCalls` or `maxTokens`. |
| 502 | `InvalidOutput` | The model's output does not match the schema, also after one repair. |
| 503 | `Overloaded` | The replica is at its concurrency limit; retry after `Retry-After`. |
| 503 | `ModelUnavailable` | The model provider did not answer or refused. |
| 504 | `DeadlineExceeded` | The call reached `maxDuration`. |
| 500 | `Internal` | An unexpected error in the agent. |

## Telemetry

- **Metrics** on port 9090 at `/metrics`, admitted only from the namespaces in the chart value `agents.metricsNamespaces` (default `monitoring`): `crewkube_gate_calls_total`, `crewkube_gate_call_duration_seconds`, `crewkube_gate_calls_in_flight`; the model gateway adds `crewkube_model_gateway_requests_total` and `crewkube_model_gateway_request_duration_seconds`.
- **Traces** with OpenTelemetry (GenAI semantic conventions) when the chart value `agents.otlpEndpoint` names an OTLP/HTTP collector.
- **Audit log**: one line per call from the gate (agent, revision, interface, caller, run ID, status, error code, duration, model calls, skills loaded), never the input or output, never sampled.

## kubectl crewkube

```text
kubectl crewkube call <agent> <interface>/<version> --caller <serviceaccount> [-f <file>|-] [-n <namespace>]
```

Creates a 10-minute token for the caller ServiceAccount, port-forwards to a ready Pod of the agent, sends the input from the file or standard input, and prints the output. An error status is printed with its problem details. You need permission to create tokens for the ServiceAccount and to port-forward to Pods.

## API versioning

- **v1alpha1**: no compatibility guarantee; fields may change between releases.
- **v1beta1**: follows the [Kubernetes API deprecation policy](https://kubernetes.io/docs/reference/using-api/deprecation-policy/), with conversion between versions.
