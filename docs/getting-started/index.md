# Getting started

This guide installs CrewKube v0.4 and builds one agent step by step. You start with the smallest agent on a small model in your cluster, give it a typed contract and a decision, then connect a hosted model, give the agent a skill, and call it from another Pod.

Everything in this guide works in v0.5. Features of later versions are described in [Concepts](../concepts/index.md) and the [roadmap](../community/roadmap.md).

## What you need

- A Kubernetes cluster whose network plugin enforces NetworkPolicies. On [kind](https://kind.sigs.k8s.io/), the default network plugin kindnet does.
- `kubectl` and [Helm](https://helm.sh/).
- About 2 GiB of free memory in the cluster for a small model (Qwen3 0.6B on Ollama).
- From step 9: an API key for OpenAI or DeepSeek.

On a prepared cluster, installing the chart, applying an agent, and the first call take well under five minutes. Pulling the model is extra.

## The steps

| Page | Steps | Model |
|---|---|---|
| [Install](install.md) | 1. Install CrewKube · 2. Install the kubectl plugin · 3. Create a namespace | |
| [First agent](first-agent.md) | 4. Run a model in the cluster · 5. Deploy your first agent · 6. Call it | Qwen3 0.6B, in the cluster |
| [Interfaces](interfaces.md) | 7. Give it a typed interface · 8. Let it decide | Qwen3 0.6B, in the cluster |
| [Hosted model](hosted-model.md) | 9. Connect OpenAI or DeepSeek | OpenAI or DeepSeek |
| [Skills](skills.md) | 10. Add a skill | OpenAI or DeepSeek |
| [Call from the cluster](cluster-calls.md) | 11. Call it from another Pod | OpenAI or DeepSeek |
| [Operate](operate.md) | 12. Limits and scaling · troubleshooting · clean up | OpenAI or DeepSeek |
| [Back up and restore](backup.md) | What to keep where, and the restore order | |
| [Upgrade](upgrade.md) | Move to a new version: CRDs, operator, plugin | |
| [Uninstall](uninstall.md) | Remove CrewKube, in the right order | |

Every step shows the complete `hello.yaml`. Comments mark what the step adds (`# new`) or changes (`# changed`); everything else is from the steps before.

For a complete use case in one go, see the [Blueprints](../blueprints/index.md).
