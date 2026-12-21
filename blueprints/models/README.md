# Models for the blueprints

Every blueprint's Agent names a ModelProvider called `model` in its own namespace. Pick one of these, once per blueprint namespace.

## Ollama in the cluster (no key, nothing leaves the cluster)

```sh
kubectl apply -f blueprints/models/ollama.yaml
kubectl -n models rollout status deployment/ollama --timeout=10m
kubectl -n models exec deployment/ollama -- ollama pull qwen3:4b
kubectl apply -n <namespace> -f blueprints/models/ollama-provider.yaml
```

The blueprints use `qwen3:4b` (about 2.5 GB, needs about 4 GiB of memory). Smaller models such as `qwen3:0.6b` answer, but often skip skills and pick decisions less reliably.

## OpenAI

```sh
read -rs OPENAI_API_KEY && kubectl -n <namespace> create secret generic openai-key \
  --from-literal=api-key="$OPENAI_API_KEY" && unset OPENAI_API_KEY
kubectl -n <namespace> annotate secret openai-key crewkube.com/usable-by=modelprovider/model
kubectl apply -n <namespace> -f blueprints/models/openai-provider.yaml
```

Then set `model.name` in the blueprint's `agent.yaml` to a model your key can use, such as `gpt-4.1-mini`, and apply the blueprint again. Only the model gateway CrewKube runs in the namespace holds the key and reaches the internet.

Other providers (`anthropic`, `gemini`, `azure-openai`, any `openai-compatible` server) work the same way; see [Models](https://crewkube.com/concepts/models/).
