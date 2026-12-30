# 7. Next steps

You have an agent with a typed contract, a decision, and a tool, called by a ServiceAccount that is allowed and refused for one that is not. From here:

| To | Read |
|---|---|
| Use a hosted model such as OpenAI, Anthropic, or Gemini | [Use a hosted model](../guides/hosted-model.md) |
| Give the agent your team's know-how | [Add a skill](../guides/skills.md) |
| Run a complete use case | [Blueprints](../blueprints/index.md) |
| Run agents in production | [Production checklist](../guides/production.md) |
| Understand how it works | [Concepts](../concepts/index.md) |
| Look up a field | [Reference](../reference/index.md) |

## Clean up

To remove what this guide created, delete its namespaces:

```sh
kubectl delete namespace demo models
```

To remove CrewKube itself, see [Uninstall](../guides/uninstall.md). With kind, `kind delete cluster --name crewkube` removes everything.

## Try it from a clone

To try CrewKube from the source, clone the repository and run:

```sh
make demo                         # a kind cluster, the chart, a fake model, and a sample agent
make demo-call PROMPT='Say hello'
MODEL=ollama make demo            # the same with Qwen3 0.6B on Ollama
```
