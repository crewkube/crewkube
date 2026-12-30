# Models

Core · every agent names a ModelProvider; needs only the chart.
{ .ck-tier }

**Bring your own model.** Agents never hold a model endpoint or key. An agent names a **ModelProvider** in its namespace, and the CrewKube gate calls the model through it. For providers with a key or outside the cluster, CrewKube generates a small **model gateway** that holds the keys, so agent Pods never see a key and never reach the internet.

<figure markdown="span" id="figure-3-1">
  ![Model gateway: each agent's gate calls the namespace's model gateway, which checks the agent, adds the provider key, and is the only workload that leaves the cluster](../assets/diagrams/model-gateway.svg)
  <figcaption>Figure 3.1 · The gate permits the call; the model gateway adds the key</figcaption>
</figure>

## Model providers

A **ModelProvider** connects a namespace to one model service. Agents name it in `model.provider`:

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: anthropic
  namespace: support
spec:
  type: anthropic              # anthropic, openai, gemini, azure-openai, or openai-compatible
  credentialRef:               # a Secret in the same namespace
    name: anthropic-key
    key: api-key
  access:                      # optional; default: every Agent in the namespace
    - agentSelector:
        matchLabels:
          app: support
---
# in the Agent
spec:
  model:
    provider: anthropic        # the ModelProvider's name
    name: claude-sonnet-5-5
```

`type` sets the provider's URL and how its key is sent; `url` points elsewhere, such as a model in your cluster or an existing gateway. `access` limits which agents may use the provider. The Secret must allow it with the annotation `crewkube.com/usable-by: modelprovider/anthropic`.

| `type` | Default URL | Key sent as |
|---|---|---|
| `anthropic` | Anthropic API | `x-api-key` |
| `openai` | OpenAI API | `Authorization: Bearer` |
| `gemini` | Gemini API | `x-goog-api-key` |
| `azure-openai` | set `url` | `api-key` |
| `openai-compatible` | set `url` | `Authorization: Bearer` |

**Settings per model.** `models` holds request settings for single model names of the provider; every Agent that uses that model name gets them. A model not listed keeps the provider's own defaults.

```yaml
spec:
  type: openai-compatible
  url: http://vllm.models:8000/v1
  models:
    - name: qwen3-4b
      temperature: 0.2        # 0 to 2; leave it out for models that accept only their default
      maxOutputTokens: 2048   # per answer; an Agent's token limit caps it further
```

Settings belong to the provider, not the Agent, because they depend on the model: a decision interface wants a low temperature, but some models accept only their default, and output limits differ per model. The runner sends `maxOutputTokens` as `max_tokens`; OpenAI's reasoning models accept only `max_completion_tokens`, so leave it out for them. Without it, the built-in runner asks the Anthropic API for at most 4,096 output tokens, because that API requires a cap.

**Prices and cost budgets.** Give a model its `pricing`, per million input and output tokens, and Agents can cap what a call may cost with `limits.budget.maxCost`:

```yaml
  models:
    - name: gpt-5
      pricing:
        input: "1.25"         # per million input tokens
        output: "10"          # per million output tokens
```

All amounts are plain decimals in one currency per cluster, the chart value `cost.currency` (default `USD`), which only names them in the audit line. The gate estimates each answer's cost from its token counts and these prices, so the estimate is as good as the prices you keep here. A gateway that reports the cost of each answer is taken at its word instead (below). Like the other budgets, `maxCost` covers the whole call tree: each peer agent gets a share and reports what it spent, and the call ends with `BudgetExceeded` when the money is gone. A model without a price costs nothing. The audit line and the metric `crewkube_gate_cost_total` show what each agent spent.

Switching models changes the agent's `model` field, never its callers. Re-run your evaluation after a switch, because quality changes with the model. An [AgentPolicy](policies.md) can limit which providers and models agents may use.

## The model gateway

For a provider with a key or outside the cluster, CrewKube generates a small **model gateway** in the namespace. It checks that the caller is an agent the provider admits, adds the key, and forwards the request unchanged, streaming the response back.

- **Keys stay out of agent Pods.** One Secret per provider, in one place, rotated without touching any agent.
- **No internet for agents.** Only the gateway reaches the providers; agent Pods never reach the internet.
- **Nothing to install.** The gateway comes and goes with your model providers.

| The CrewKube gate decides | The model gateway does |
|---|---|
| Whether this run may call the model: its budget, deadline, allowed models, and the provider-run tools it may carry | Checks the agent, adds the key, forwards the call |
| Counting and tracing for the run | Request metrics per agent and provider |

## Advanced model gateways

The built-in gateway only forwards. For shared quotas across teams, model aliases, fallback between providers, translation between APIs, exact cost, or providers that sign requests such as Bedrock, run an existing model gateway and point a model provider at it:

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: gateway
spec:
  type: openai-compatible
  url: http://llm.ai-gateway.svc/v1
  credentialRef:                 # the gateway's own key, if it needs one
    name: gateway-key
    key: api-key
```

CrewKube works with any gateway that offers the OpenAI-compatible API, answers `429` with `Retry-After`, honours deadlines, reports the model that answered, and passes token probabilities through for [decisions](interfaces.md#decisions). A gateway that knows the exact cost of an answer can report it in the response header `Crewkube-Cost`, a decimal amount in the cluster's currency; the gate then counts that instead of its estimate. The gate records which model actually answered, so a switch behind an alias shows up in metrics, and it asks the gateway not to cache answers for runs on behalf of a user.

## Small and local models

The built-in runner works with any OpenAI-compatible server, so a model running inside your cluster works like a hosted one:

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: local
spec:
  type: openai-compatible
  url: http://ollama.models.svc:11434/v1
---
# in the Agent
model:
  provider: local
  name: qwen3:4b
```

- **In-cluster model.** The gate calls the server directly and counts the request; without a key, no model gateway is needed. Data locality also depends on what that endpoint forwards and on the configured tools and telemetry destinations.
- **Candidates** for bounded tasks: [decisions](interfaces.md#decisions), short extractions, classification.
- **Not for everything.** Long tool loops and multi-step reasoning need larger models. Measure with evaluation before you choose.
- **Decision confidence** needs token probabilities. vLLM returns them, Ollama does not. Declare them on the provider with `capabilities: [tokenProbabilities]`; without it, `minConfidence` is refused.

Run the model with Ollama, vLLM, or your model gateway. CrewKube connects to it; it does not deploy models.

Reference: [ModelProvider](../reference/modelprovider.md).

[Next: Interfaces](interfaces.md){ .md-button .md-button--primary }
