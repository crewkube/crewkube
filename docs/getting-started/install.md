# Install

## 1. Install CrewKube

```sh
helm install crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.4.0 \
  --namespace crewkube-system --create-namespace --wait
```

The chart installs the operator, the CRDs `Agent`, `ModelProvider`, `ToolProvider`, `Skill`, `Application`, and `AgentRun`, and an admission webhook. The operator manages the webhook's certificate itself, so you do not need cert-manager.

```sh
kubectl -n crewkube-system get pods
# NAME                                          READY   STATUS
# crewkube-controller-manager-6c9b7d8f5-x2k4q   1/1     Running
```

## 2. Install the kubectl plugin

Each [release](https://github.com/crewkube/crewkube/releases) has an archive of the `kubectl crewkube` plugin for Linux, macOS, and Windows, plus `checksums.txt`. For example, on Linux amd64:

```sh
curl -sSfLO https://github.com/crewkube/crewkube/releases/download/v0.4.0/kubectl-crewkube_0.4.0_linux_amd64.tar.gz
tar -xzf kubectl-crewkube_0.4.0_linux_amd64.tar.gz kubectl-crewkube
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
