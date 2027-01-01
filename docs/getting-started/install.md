# 2. Install

## Install the chart

```sh
helm install crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.7.0 \
  --namespace crewkube-system --create-namespace --wait \
  --set operator.replicas=1 --set flowEngine.replicas=1
```

The chart installs the CRDs, the operator, the flow engine, and an admission webhook. The operator manages the webhook's certificate itself, so you need no cert-manager. The two `--set` flags keep a test cluster small; leave them out in production, where each runs two replicas ([Production checklist](../guides/production.md)).

```sh
kubectl -n crewkube-system get pods
# NAME                                          READY   STATUS
# crewkube-controller-manager-6c9b7d8f5-x2k4q   1/1     Running
# crewkube-flow-engine-7f4d9c6b8-k3n7v          1/1     Running
```

## Install the kubectl plugin

The `kubectl crewkube` plugin calls agents from your machine and shows their status. Each [release](https://github.com/crewkube/crewkube/releases) has an archive for Linux and macOS (amd64, arm64) and Windows (amd64), plus `checksums.txt`.

=== "Linux"

    ```sh
    ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
    curl -sSfLO https://github.com/crewkube/crewkube/releases/download/v0.7.0/kubectl-crewkube_0.7.0_linux_$ARCH.tar.gz
    tar -xzf kubectl-crewkube_0.7.0_linux_$ARCH.tar.gz kubectl-crewkube
    sudo mv kubectl-crewkube /usr/local/bin/
    ```

=== "macOS"

    ```sh
    ARCH=$(uname -m | sed 's/x86_64/amd64/')
    curl -sSfLO https://github.com/crewkube/crewkube/releases/download/v0.7.0/kubectl-crewkube_0.7.0_darwin_$ARCH.tar.gz
    tar -xzf kubectl-crewkube_0.7.0_darwin_$ARCH.tar.gz kubectl-crewkube
    sudo mv kubectl-crewkube /usr/local/bin/
    ```

=== "Windows (PowerShell)"

    ```powershell
    curl.exe -sSfLO https://github.com/crewkube/crewkube/releases/download/v0.7.0/kubectl-crewkube_0.7.0_windows_amd64.tar.gz
    New-Item -ItemType Directory -Force "$HOME\bin" | Out-Null
    tar.exe -xzf kubectl-crewkube_0.7.0_windows_amd64.tar.gz -C "$HOME\bin" kubectl-crewkube.exe
    $env:PATH += ";$HOME\bin"   # add it to your PATH for good in the system settings
    ```

```sh
kubectl crewkube -h
# Call a CrewKube agent as one of its allowed callers, ...
```

The plugin runs where you run `kubectl` and uses your kubeconfig. To call an agent, it creates a short-lived token for an allowed caller's ServiceAccount and port-forwards to the agent, so you need permission for both.

## Create a namespace

```sh
kubectl create namespace demo
kubectl config set-context --current --namespace demo
```

All following steps work in `demo`.

[Next: your first agent](first-agent.md){ .md-button .md-button--primary }
