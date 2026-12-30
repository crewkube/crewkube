# ModelProvider

Concept: [Models](../concepts/models.md)

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
```

| Field | Type | Meaning |
|---|---|---|
| `spec.type` | string, required | `openai`, `anthropic`, `gemini`, `azure-openai`, or `openai-compatible`. |
| `spec.url` | string | Base URL of the provider's API. Defaults exist for `openai`, `anthropic`, and `gemini`; required for the others. |
| `spec.credentialRef` | `{name, key}` | The Secret key with the API key. The Secret must name this provider in its annotation `crewkube.com/usable-by: modelprovider/<name>` (comma-separated for several, or `*` for every provider). The admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.access[].agentSelector` | LabelSelector | Which Agents of the namespace may use the provider; an Agent matching any entry may. Default: every Agent. |
| `spec.capabilities[]` | strings | `tokenProbabilities`: an `openai-compatible` provider returns token probabilities (logprobs), which decision confidence needs. `openai` and `azure-openai` have them by type, except OpenAI's reasoning models: when a model refuses `logprobs`, the built-in runner calls again without them, and its decisions carry no confidence. |
| `spec.models[]` | list, map keyed by `name` | Settings for single model names, sent with every request for that model: `name` (required, as in an Agent's `model.name`), `temperature` (0 to 2), `maxOutputTokens` (at least 1; capped by the run's token limit), `pricing` (below). A model not listed gets the provider's defaults. At most 64. |
| `spec.models[].pricing.input`, `.output` | strings, required | The model's price per million input (prompt) and output (completion) tokens, decimal amounts in the cluster's currency such as `"3"` or `"0.15"`, for [cost budgets](agent.md). Only the gate sees them, never the runner. |
| `status.gateway` | bool | `true` when Agents reach the provider through the namespace's model gateway. |
| `status.usedBy` | int | Number of Agents using the provider. |
| `status.conditions` | list | `Ready`. |

A provider with a key, or with a URL outside the cluster, is reached through a model gateway that CrewKube runs in the namespace. The gateway holds the key and is the only workload with internet access. A provider in the cluster without a key is called directly by each agent's gate.

OpenAI's reasoning models refuse tools in Chat Completions at their default reasoning effort. When a model answers that, the built-in runner sends tool calls with `reasoning_effort: none`, so these models call tools without reasoning.

The gateway runs two replicas, each requesting 50m CPU and 64Mi memory. The Helm value `modelGateway` (`replicas`, `resources`) sizes the gateways of all namespaces, for example `--set modelGateway.resources.limits.memory=128Mi` for many parallel streaming calls.

**Existing gateways.** A gateway such as LiteLLM is a provider of type `openai-compatible`. The gate sends it `Crewkube-Agent`, `Crewkube-Run-Id`, the remaining deadline as `Crewkube-Budget: duration=<ms>ms`, and `traceparent`, and records the model it answered with (`servedModel`), so a model switched behind an alias shows. The gate is the only one that retries a `429`: at most three times, after `Retry-After`, within the call's deadline; the gateway should not retry. `make gateway-contract URL=… MODEL=…` checks a gateway against this contract.

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/modelprovider.md"
