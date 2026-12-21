# Getting started

This guide installs CrewKube v0.1 and builds one agent step by step. You start with the smallest agent on a small model in your cluster, give it a typed contract and a decision, then connect a hosted model, give the agent a skill, and call it from another Pod.

Everything in this guide works in v0.1. Features of later versions are described in [Concepts](../concepts/index.md) and the [roadmap](../community/roadmap.md).

## What you need

- A Kubernetes cluster whose network plugin enforces NetworkPolicies. On [kind](https://kind.sigs.k8s.io/), the default network plugin kindnet does.
- `kubectl` and [Helm](https://helm.sh/).
- About 2 GiB of free memory in the cluster for a small model (Qwen3 0.6B on Ollama).
- From step 9: an API key for OpenAI or DeepSeek.

On a prepared cluster, installing the chart, applying an agent, and the first call take well under five minutes. Pulling the model is extra.

## Two ways

| Way | How | For |
|---|---|---|
| **Step by step** | You run each command and write each file, starting at [Install](install.md). | Learning how CrewKube works. |
| **Prompt by prompt** | An AI coding assistant, such as Claude Code or Codex, does the same steps with the [crewkube skill](assistant.md); you give a prompt per step and check the result. | Getting there fast, and writing your own agents later. |

Both build the same agent in the same order, and each prompt links to its step by hand.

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

Every step shows the complete `hello.yaml`. Comments mark what the step adds (`# new`) or changes (`# changed`); everything else is from the steps before.

For a complete use case in one go, see the [Blueprints](../blueprints/index.md).
