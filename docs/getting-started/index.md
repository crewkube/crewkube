# Getting started

This guide installs CrewKube and builds one agent, step by step. You end with an agent that summarizes support tickets behind a typed interface, picks the team for each ticket, and looks up the customer's plan in a service of yours. Steps 1 to 5 run on a small open model in your cluster, with no account and no key; step 6 connects a hosted model, because calling tools needs a larger one.

| Step | You do | You get |
|---|---|---|
| 1. Prerequisites | Prepare a cluster and the tools | A cluster that enforces NetworkPolicies |
| [2. Install](install.md) | Install the chart and the plugin | The operator, the CRDs, `kubectl crewkube` |
| [3. First agent](first-agent.md) | Run a model, deploy an agent | A running agent with its own Service |
| [4. Call it](call.md) | Call it from your machine and from a Pod | An answer, and a refused caller |
| [5. Typed interface](interfaces.md) | Give it input and output schemas, then a decision | Validated JSON in and out |
| [6. Add a tool](tools.md) | Connect a hosted model, let the agent call a service of yours | An agent that looks things up |
| [7. Next steps](next-steps.md) | Pick what to learn next | |

Each step shows the complete `hello.yaml`. Comments mark what the step adds (`# new`) or changes (`# changed`). Every block is ready to copy and paste; lines starting with `#` after a command show what you should see.

## 1. Prerequisites

You need:

- A Kubernetes cluster whose network plugin enforces NetworkPolicies, with about 3 GiB of free memory for the model. Calico, Cilium, and kind's default kindnet enforce them; on a managed cluster, turn on its network policy support.
- [`kubectl`](https://kubernetes.io/docs/tasks/tools/) and [Helm](https://helm.sh/docs/intro/install/) 3.8 or later.
- For step 6: an API key for OpenAI or DeepSeek.

No cluster yet? [kind](https://kind.sigs.k8s.io/) runs one in Docker:

```sh
kind create cluster --name crewkube
kubectl get nodes
# NAME                     STATUS   ROLES           AGE
# crewkube-control-plane   Ready    control-plane   30s
```

On a prepared cluster, the install, the first agent, and the first call take about five minutes. Pulling the model (about 500 MB) is extra.

[Next: install CrewKube](install.md){ .md-button .md-button--primary }
