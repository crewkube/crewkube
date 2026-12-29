# Upgrade

Upgrade in this order: first the CRDs, then the operator, then the plugin. Agents keep serving the whole time; each one rolls out once onto the new gate and runner images.

Enter the version to upgrade to; every command on this page follows it, so you can copy them as they are. Read the [upgrade notes](../reference/versioning.md#upgrading-from-v05-to-v06) of every version you skip.

!!! warning "From v0.5 or earlier"
    v0.6 brings the API version `crewkube.com/v1beta1`, which replaces `crewkube.com/v1alpha1` without conversion. Follow [From v0.5 to v0.6](#from-v05-to-v06) instead of the steps below.

<div class="ck-version">
<label for="ck-version">Upgrade to version</label>
<input id="ck-version" type="text" value="0.6.0" data-default="0.6.0" spellcheck="false" autocomplete="off">
</div>

## 1. Check where you are

```sh
helm list --namespace crewkube-system
# NAME      NAMESPACE        REVISION  STATUS    CHART           APP VERSION
# crewkube  crewkube-system  1         deployed  crewkube-0.6.0  0.6.0
kubectl get agents --all-namespaces
```

Every Agent should be `Ready` before you start, so that a problem after the upgrade is clearly the upgrade's.

## 2. Apply the new CRDs

Helm installs a chart's CRDs only on the first install and never updates them on `helm upgrade`. Apply them yourself, before the operator that needs them:

```sh
helm pull oci://ghcr.io/crewkube/charts/crewkube --version 0.6.0 --untar --untardir /tmp/crewkube-0.6.0
kubectl apply --server-side --force-conflicts -f /tmp/crewkube-0.6.0/crewkube/crds/
```

CRDs of `v1alpha1` only gained fields and kinds within a version line, so your existing resources stay valid. v0.4 adds the kinds `AgentProfile`, `AgentMemory`, and `AgentKnowledge`; v0.3 added `StateStore`, `InterfaceContract`, `AgentTrigger`, `AgentPolicy`, `AgentEvaluation`, `Flow`, and `FlowRun`; v0.2 added `ToolProvider`, `Application`, and `AgentRun`.

## 3. Upgrade the operator

`--reset-then-reuse-values` keeps the values you set at install and takes the defaults of the new chart for everything else. Plain `--reuse-values` fails, because it leaves out the new chart's defaults.

```sh
helm upgrade crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.6.0 \
  --namespace crewkube-system --reset-then-reuse-values --wait
kubectl -n crewkube-system rollout status deployment/crewkube-controller-manager
```

The new operator then rolls out every agent, one Pod at a time, onto the gate and runner images of its version: gate and runner must speak the same runtime contract. Calls in flight finish during each Pod's drain. Watch it:

```sh
kubectl get agents --all-namespaces --watch
```

A gate also runs runners of the previous minor contract version, so an agent with a custom `spec.runner.image` keeps working across one upgrade; move it to the new contract version before the next one. A runner older than that does not become ready on the new Pods, and the old ones keep serving.

## 4. Upgrade the plugin

Download the new archive, as in [Install](install.md#2-install-the-kubectl-plugin):

```sh
curl -sSfLO https://github.com/crewkube/crewkube/releases/download/v0.6.0/kubectl-crewkube_0.6.0_linux_amd64.tar.gz
tar -xzf kubectl-crewkube_0.6.0_linux_amd64.tar.gz kubectl-crewkube
sudo mv kubectl-crewkube /usr/local/bin/
```

If you installed the [coding assistant files](../reference/assistants.md), download them again too.

## 5. Check the result

```sh
kubectl get agents --all-namespaces
kubectl get agent <name> -o jsonpath='{.status.images}'
```

Every Agent is `Ready` again, and `status.images` names the new image digests. From v0.2, `kubectl get agents` also shows each agent's revision. Call one agent as in [First agent](first-agent.md) to be sure.

## From v0.5 to v0.6

v0.6 serves only `crewkube.com/v1beta1`. You remove v0.5 together with its CRDs, install v0.6, and apply your resources again with the new `apiVersion`; agents do not serve in between. The [upgrade notes](../reference/versioning.md#upgrading-from-v05-to-v06) say what survives and what changes.

1. **Keep your resources.** If they live in Git, change `apiVersion: crewkube.com/v1alpha1` to `crewkube.com/v1beta1` there, remove `spec.runner.harness`, and skip to step 2. Otherwise export them from the cluster and convert the file with GNU sed (`gsed` on macOS). Runs and flow runs are records, not configuration, so they are left out:

    ```sh
    kinds=$(kubectl api-resources --api-group=crewkube.com -o name | grep -v -e '^agentruns\.' -e '^flowruns\.' | paste -sd, -)
    kubectl get "$kinds" --all-namespaces -o yaml > crewkube-v1alpha1.yaml
    sed -e 's#^\(- \)\{0,1\}\( *\)apiVersion: crewkube.com/v1alpha1$#\1\2apiVersion: crewkube.com/v1beta1#' \
        -e '/^    resourceVersion: /d' -e '/^    uid: /d' -e '/^      harness: /d' \
        -e '/^      kubectl.kubernetes.io\/last-applied-configuration: /,+1d' \
        crewkube-v1alpha1.yaml |
      sed -e '/^    runner:$/{N;/\n      /!s/^[^\n]*\n//;}' > crewkube-v1beta1.yaml
    ```

2. **Remove v0.5 and its CRDs.** Deleting the CRDs deletes every CrewKube resource and what the operator generated for it; your own Secrets and ServiceAccounts stay, and so does the data in your StateStores.

    ```sh
    helm uninstall crewkube --namespace crewkube-system --wait
    kubectl delete $(kubectl get crd -o name | grep '\.crewkube\.com$')
    ```

3. **Install v0.6**, as in [Install](install.md), with the values you used before:

    ```sh
    helm install crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.6.0 \
      --namespace crewkube-system --create-namespace --wait
    ```

4. **Apply your resources again**, from Git or the converted file:

    ```sh
    kubectl apply --server-side -f crewkube-v1beta1.yaml
    kubectl get agents --all-namespaces --watch
    ```

    If the apply reports `failed calling webhook` right after the install, the webhook is still starting: run it again a few seconds later.

5. **Upgrade the plugin** as in step 4 above; an older plugin finds nothing on a v0.6 cluster, and the v0.6 plugin refuses a v0.5 one.

## Changes in v0.6 to check

- **Custom runners.** The runtime contract is `1.0`; a `0.5` runner does not become ready. See [Custom runners](../reference/custom-runners.md).
- **Control plane size.** The operator and the flow engine run two replicas each; set `operator.replicas` and `flowEngine.replicas` to `1` on a small cluster.
- **Catalog.** One ConfigMap per Agent, `crewkube-catalog-<agent>`, replaces `crewkube-catalog`.

## Changes in v0.5 to check

- **Provider-run tools.** A model request that carries a tool the provider runs itself (`web_search`, `code_execution`, an `mcp` connector) is refused with `ServerToolNotAllowed` unless the Agent lists it in [`model.serverTools`](../reference/agent.md). Nano never sends such tools; check custom runners.
- **Custom runners.** The runtime contract moved to `0.5`. Runners of `0.4` keep running; storing artifacts needs a `0.5` runner (see [Custom runners](../reference/custom-runners.md)).
- **Cluster domain.** A URL that names a Service as `<service>` (in the agent's namespace) or `<service>.<namespace>`, optionally with `.svc` or `.svc.<clusterDomain>`, is in the cluster; any other is outside. If your cluster's domain is not `cluster.local`, set the chart value `clusterDomain` before agents roll out.
- **MCP and A2A.** Every agent also answers at `/mcp` and `/a2a`, to the callers its interfaces already admit. Nothing to change; see the [HTTP API](../reference/http-api.md#mcp).
- **Memory.** `status.records` appears on AgentMemory and AgentKnowledge; once a memory holds records, its `embedding` is fixed.

## Changes in v0.4 to check

- **Evaluations.** Each `AgentEvaluation` with `rerun: OnRevision` runs once after the upgrade: runs are now keyed by the agent's configuration, so a configuration that passed while an [evaluation gate](../reference/agentevaluation.md#gating-rollouts) held it does not run again once it rolls out.
- **Custom runners.** The runtime contract moved to `0.4`. Runners of `0.3` keep running; resuming an interrupted run needs a `0.4` runner with the `checkpoints` capability (see [Custom runners](../reference/custom-runners.md)).
- **Cost.** Model prices and `maxCost` budgets use the chart value `cost.currency` (default `USD`); set it before you add prices.
- **Optional integrations.** Memory, knowledge, and durable runs need a PostgreSQL [StateStore](../reference/statestore.md); `workload.runtimeClassName` needs the sandbox runtime installed on the nodes. Nothing changes for agents that use none of them.
- **User data.** `kubectl crewkube user erase|export` runs a Job in the namespace; see the [plugin](../reference/kubectl-plugin.md) for the rights it needs.

## Changes in v0.3 to check

- **Egress.** Each agent's NetworkPolicy now admits only DNS, the API server, and the Pods behind the destinations it declares: its model or model gateway, tools, OCI skill registries, and the OTLP collector. An agent that reached anything else before, such as a Service without a selector, no longer can; declare it as a tool.
- **Flow engine.** The chart installs the Deployment `crewkube-flow-engine` (10m CPU, 64Mi memory). Set `flowEngine.enabled=false` if you run no Flows.
- **RBAC.** `crewkube-author` now also writes the new kinds. `AgentPolicy` and `StateStore` are usually a namespace admin's; give authors a narrower Role if they should not change them. The new ClusterRole `crewkube-flowrun` starts and approves Flow runs; bind it to the people and services that do.
- **Custom runners.** The runtime contract moved to `0.3`. Runners of `0.2` keep running; sessions need a `0.3` runner with the `history` capability, and streamed text needs `streaming` (see [Custom runners](../reference/custom-runners.md)).
- **Optional integrations.** Sessions need a [StateStore](../reference/statestore.md) (Redis), `workload.mode: OnDemand` needs KEDA with its HTTP add-on, and `engine: argo` needs Argo Workflows. Nothing changes for agents that use none of them.

## Changes in v0.2 to check

- **Replicas.** An Agent without `workload.replicas` now leaves the replica count to a HorizontalPodAutoscaler or `kubectl scale`. If you scaled it by hand and relied on the operator resetting it to one, set `workload.replicas`.
- **RBAC.** The chart adds the ClusterRole `crewkube-author` for writing every CrewKube kind; bind it to the people and pipelines that write agents.

## Roll back

`helm rollback crewkube --namespace crewkube-system` returns to the previous operator, which rolls the agents back to its images. Keep the new CRDs. Roll back only if no resource uses a field or kind of the newer version: an older operator ignores fields it does not know, so tools, guardrails, or user context checks would silently stop applying.
