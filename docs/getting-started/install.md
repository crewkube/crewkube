# Install

## 1. Install CrewKube

CrewKube needs a cluster whose network plugin enforces NetworkPolicy (Calico, Cilium, and kindnet do; on a managed cluster, turn on its network policy support): agent Pods reach only what their NetworkPolicies allow, and without enforcement that boundary does not exist.

```sh
helm install crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.5.0 \
  --namespace crewkube-system --create-namespace --wait
```

The chart installs the operator, the flow engine, the CRDs, and an admission webhook. The operator manages the webhook's certificate itself, so you do not need cert-manager.

```sh
kubectl -n crewkube-system get pods
# NAME                                          READY   STATUS
# crewkube-controller-manager-6c9b7d8f5-x2k4q   1/1     Running
# crewkube-controller-manager-6c9b7d8f5-p8r2m   1/1     Running
# crewkube-flow-engine-7f4d9c6b8-k3n7v          1/1     Running
# crewkube-flow-engine-7f4d9c6b8-w9q4t          1/1     Running
```

The operator and the flow engine run two replicas each, so one can stop, for example in a node drain, without a gap: one replica leads (leader election) and takes over at once, and both serve the admission webhook and the Flow endpoint. A PodDisruptionBudget lets a drain take one at a time. On a single-node test cluster, `--set operator.replicas=1 --set flowEngine.replicas=1` saves the second Pods.

**Sizing.** Measured on one kind node with the benchmark in `test/bench/` (`make bench`), with a fake model so only CrewKube's own cost shows:

| Measure | Result |
|---|---|
| Latency a call adds over calling the model directly | 3–4 ms at p50 with 10 agents (one call at a time), 4 ms with 100 agents |
| Gate per agent Pod | 8 MiB memory, about 1m CPU idle |
| Built-in runner per agent Pod | 4 MiB memory, about 1m CPU idle |
| Time to Ready | 10 agents in 13 s, 100 agents in 52 s, 1,000 agents in about 6 minutes |
| Operator with 1,000 agents in one namespace | 180 MiB memory at its peak (the chart's limit is 512Mi), 9,000 generated objects |

Raise `operator.resources.limits.memory` for a cluster with a few thousand agents. The operator reconciles one Agent at a time: with 1,000 Agents, a change to one of them took about a minute to apply while the operator was still catching up.

## 2. Install the kubectl plugin

Each [release](https://github.com/crewkube/crewkube/releases) has an archive of the `kubectl crewkube` plugin for Linux, macOS, and Windows, plus `checksums.txt`. For example, on Linux amd64:

```sh
curl -sSfLO https://github.com/crewkube/crewkube/releases/download/v0.5.0/kubectl-crewkube_0.5.0_linux_amd64.tar.gz
tar -xzf kubectl-crewkube_0.5.0_linux_amd64.tar.gz kubectl-crewkube
sudo mv kubectl-crewkube /usr/local/bin/
kubectl crewkube -h
```

The plugin calls an agent from your machine: it creates a short-lived token for an allowed caller's ServiceAccount, port-forwards to the agent, and prints the answer. You need permission to create tokens for that ServiceAccount and to port-forward to Pods. The plugin runs where you run `kubectl`, not in the cluster.

## 3. Create a namespace

```sh
kubectl create namespace demo
kubectl config set-context --current --namespace demo
```

All following steps work in `demo`.
