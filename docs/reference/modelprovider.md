# ModelProvider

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
