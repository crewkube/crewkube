# Upgrade

Upgrade in this order: first the CRDs, then the operator, then the plugin. Agents keep serving the whole time; each one rolls out once onto the new gate and runner images.

Enter the version to upgrade to; every command on this page follows it, so you can copy them as they are. Read the [upgrade notes](../reference/versioning.md#upgrading-from-v01-to-v02) of every version you skip.

<div class="ck-version">
<label for="ck-version">Upgrade to version</label>
<input id="ck-version" type="text" value="0.2.0" data-default="0.2.0" spellcheck="false" autocomplete="off">
</div>

## 1. Check where you are

```sh
helm list --namespace crewkube-system
# NAME      NAMESPACE        REVISION  STATUS    CHART           APP VERSION
# crewkube  crewkube-system  1         deployed  crewkube-0.1.0  0.1.0
kubectl get agents --all-namespaces
```

Every Agent should be `Ready` before you start, so that a problem after the upgrade is clearly the upgrade's.

## 2. Apply the new CRDs

Helm installs a chart's CRDs only on the first install and never updates them on `helm upgrade`. Apply them yourself, before the operator that needs them:

```sh
helm pull oci://ghcr.io/crewkube/charts/crewkube --version 0.2.0 --untar --untardir /tmp/crewkube-0.2.0
kubectl apply --server-side --force-conflicts -f /tmp/crewkube-0.2.0/crewkube/crds/
```

CRDs of `v1alpha1` only gain fields and kinds within a version line, so your existing resources stay valid. v0.2 adds the kinds `ToolProvider`, `Application`, and `AgentRun`.

## 3. Upgrade the operator

`--reset-then-reuse-values` keeps the values you set at install and takes the defaults of the new chart for everything else. Plain `--reuse-values` fails, because it leaves out the new chart's defaults.

```sh
helm upgrade crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.2.0 \
  --namespace crewkube-system --reset-then-reuse-values --wait
kubectl -n crewkube-system rollout status deployment/crewkube-controller-manager
```

The new operator then rolls out every agent, one Pod at a time, onto the gate and runner images of its version: gate and runner must speak the same runtime contract. Calls in flight finish during each Pod's drain. Watch it:

```sh
kubectl get agents --all-namespaces --watch
```

An agent with a custom `spec.runner.image` needs a runner image for the new contract version; until it has one, its new Pods do not become ready and the old ones keep serving.

## 4. Upgrade the plugin

Download the new archive, as in [Install](install.md#2-install-the-kubectl-plugin):

```sh
curl -sSfLO https://github.com/crewkube/crewkube/releases/download/v0.2.0/kubectl-crewkube_0.2.0_linux_amd64.tar.gz
tar -xzf kubectl-crewkube_0.2.0_linux_amd64.tar.gz kubectl-crewkube
sudo mv kubectl-crewkube /usr/local/bin/
```

If you installed the [coding assistant files](../reference/assistants.md), download them again too.

## 5. Check the result

```sh
kubectl get agents --all-namespaces
kubectl get agent <name> -o jsonpath='{.status.images}'
```

Every Agent is `Ready` again, and `status.images` names the new image digests. From v0.2, `kubectl get agents` also shows each agent's revision. Call one agent as in [First agent](first-agent.md) to be sure.

## Changes in v0.2 to check

- **Replicas.** An Agent without `workload.replicas` now leaves the replica count to a HorizontalPodAutoscaler or `kubectl scale`. If you scaled it by hand and relied on the operator resetting it to one, set `workload.replicas`.
- **RBAC.** The chart adds the ClusterRole `crewkube-author` for writing every CrewKube kind; bind it to the people and pipelines that write agents.

## Roll back

`helm rollback crewkube --namespace crewkube-system` returns to the previous operator, which rolls the agents back to its images. Keep the new CRDs. Roll back only if no resource uses a field or kind of the newer version: an older operator ignores fields it does not know, so tools, guardrails, or user context checks would silently stop applying.
