# API versioning

- **v1alpha1**: no compatibility guarantee; fields may change between releases.
- **v1beta1**: replaces `v1alpha1` without conversion: reapply your resources with `apiVersion: crewkube.com/v1beta1`. From then on, CrewKube follows the [Kubernetes API deprecation policy](https://kubernetes.io/docs/reference/using-api/deprecation-policy/), with conversion to later versions.

## Upgrading from v0.5 to v0.6

v0.6 serves the API as `crewkube.com/v1beta1` only. Releases up to v0.5 served `crewkube.com/v1alpha1`, and there is no conversion between the two: you remove v0.5 with its CRDs, install v0.6, and apply your resources again with the new `apiVersion`. Kubernetes does not let a CRD update drop a version it has stored objects in (`status.storedVersions`), so an in-place `helm upgrade` cannot do it. [Upgrade](../getting-started/upgrade.md#from-v05-to-v06) walks through every step.

1. **Agents stop serving during the upgrade.** Removing the CRDs deletes every CrewKube resource and everything the operator generated for it: Deployments, Services, NetworkPolicies, generated Secrets and ConfigMaps. Your own Secrets, ServiceAccounts, and Services stay. Plan a maintenance window.

2. **What survives.** Data in a PostgreSQL or Redis [StateStore](statestore.md) (sessions, durable runs, memory, knowledge) and artifacts in S3 stay where they are, and v0.6 reads them again. Runs kept as `AgentRun` objects (the default run store) and `FlowRun` objects are deleted with their CRDs: export them first if you need them.

3. **Field changes.** `spec.runner.harness` is gone: nano is the runner without `spec.runner`, and a custom runner is `runner: {image}`. An Agent's name is at most 58 characters and starts with a letter (it names a Service). Skill instructions are at most 128 KiB. A Service tool's `serviceRef.port` also takes a port name. Everything else is unchanged.

4. **Runtime contract `1.0`.** The gate runs runners of contract `1.x` only; a custom runner of contract `0.5` does not become ready. Nano and the example runners speak `1.0`.

5. **High availability.** The operator and the flow engine run two replicas with leader election and PodDisruptionBudgets: their requested CPU and memory double. Set `operator.replicas` and `flowEngine.replicas` to `1` on a small test cluster. The operator's memory limit is now 512 MiB.

6. **New chart value.** `modelGateway.replicas` and `modelGateway.resources` size every generated model gateway.

7. **Interface catalog.** The operator keeps one catalog ConfigMap per Agent, `crewkube-catalog-<agent>`, instead of one per namespace. A developer portal that read `crewkube-catalog` lists the ConfigMaps labeled `app.kubernetes.io/component=catalog` instead; `kubectl crewkube catalog` does that already.

8. **Plugin.** Use the v0.6 plugin. It refuses a cluster that serves another API version, and names both.

## Upgrading from v0.4 to v0.5

v0.5 adds no kinds, only fields (`model.serverTools`, `allowedCallers[].issuer`, `limits.maxArtifactBytes`, the AgentPolicy `egress` rule, StateStore `type: s3`, ToolProvider `protocol: a2a` and URLs outside the cluster, memory and knowledge `minScore` and `maxRecords`); every v0.4 resource stays valid.

1. **CRDs first, then the chart**, as from v0.1 to v0.2 below, with version `0.5.0`. [Upgrade](../getting-started/upgrade.md) walks through every step.

2. **Every agent rolls out once.** The runtime contract moved to `0.5`. The gate also runs `0.4` runners, so a custom `spec.runner.image` keeps working; storing artifacts needs a `0.5` runner.

3. **Provider-run tools are refused.** The gate now reads every model request and refuses tools the provider runs itself, such as `web_search` or `code_execution`, with `ServerToolNotAllowed` (`502` to the caller) unless the Agent lists them in [`model.serverTools`](agent.md). Nano never sends them; a custom runner that does needs the field.

4. **Every agent speaks MCP and A2A.** `/mcp` and `/a2a` serve the same interfaces to the same callers, with the same checks, as the HTTP routes. No caller gains access; a caller the interfaces admit can now also use an MCP or A2A client.

5. **New chart values.** `clusterDomain` (default `cluster.local`) decides which URLs are in the cluster; set it if your cluster uses another domain. `egressGateway.privateNetworks` and `egressGateway.caBundle` let the [egress gateway](toolprovider.md#servers-outside-the-cluster) reach servers in a private network outside the cluster. `userIssuers[]` gain `name` and `groupsClaim` for callers outside the cluster.

6. **Memory.** The operator counts each AgentMemory's and AgentKnowledge's records (`status.records`); once it is above zero, `embedding` can no longer change: create a new memory for another embedding model.

7. **RBAC.** The operator's rights are unchanged; `crewkube-author` covers the new fields.

## Upgrading from v0.3 to v0.4

v0.4 only adds fields and kinds (`AgentProfile`, `AgentMemory`, `AgentKnowledge`); every v0.3 resource stays valid.

1. **CRDs first, then the chart**, as from v0.1 to v0.2 below, with version `0.4.0`. [Upgrade](../getting-started/upgrade.md) walks through every step.

2. **Every agent rolls out once.** The runtime contract moved to `0.4`. The gate also runs `0.3` runners, so a custom `spec.runner.image` keeps working; resuming interrupted runs needs its `checkpoints` capability, which is new in `0.4`.

3. **Evaluations run once more.** A run is now keyed by the Agent's configuration digest instead of its revision number: every `AgentEvaluation` with `rerun: OnRevision` runs once after the upgrade, on the configuration the agent already serves.

4. **New chart value.** `cost.currency` (default `USD`) names the currency of model prices and `maxCost` budgets.

5. **RBAC.** `crewkube-author` covers the new kinds. The operator gains rights for `PodTemplates` (Job mode) and reading `RuntimeClasses` (sandboxes); the chart grants them. `kubectl crewkube user erase|export` runs a Job in the namespace: see the [plugin](kubectl-plugin.md) for the rights it needs.

## Upgrading from v0.2 to v0.3

v0.3 only adds fields and kinds (`StateStore`, `InterfaceContract`, `AgentTrigger`, `AgentPolicy`, `AgentEvaluation`, `Flow`, `FlowRun`); every v0.2 resource stays valid.

1. **CRDs first, then the chart**, as from v0.1 to v0.2 below, with version `0.3.0`. [Upgrade](../getting-started/upgrade.md) walks through every step.

2. **Every agent rolls out once.** The runtime contract moved to `0.3`. The gate also runs `0.2` runners, so a custom `spec.runner.image` keeps working; sessions need its `history` capability, which is new in `0.3`.

3. **Egress is narrower.** An agent's NetworkPolicy admits only DNS, the API server, and the Pods behind its declared destinations (model or model gateway, tools, OCI skill registries, OTLP collector). Declare anything else it calls as a tool.

4. **Flow engine.** The chart installs the Deployment `crewkube-flow-engine`; `flowEngine.enabled=false` leaves it out.

5. **RBAC.** `crewkube-author` covers the new kinds; the new ClusterRole `crewkube-flowrun` starts and approves Flow runs.

## Upgrading from v0.1 to v0.2

v0.2 only adds fields and kinds; every v0.1 resource stays valid.

1. **CRDs first.** Helm installs CRDs only on install, never on upgrade. Apply them from the chart before upgrading; `--force-conflicts` takes over the fields Helm set at install, which Helm itself never updates:

    ```sh
    helm pull oci://ghcr.io/crewkube/charts/crewkube --version 0.2.0 --untar
    kubectl apply --server-side --force-conflicts -f crewkube/crds/
    ```

2. **Then the chart**: `helm upgrade crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.2.0 --namespace crewkube-system --reset-then-reuse-values --wait`. Plain `--reuse-values` fails on the new chart. [Upgrade](../getting-started/upgrade.md) walks through every step.

3. **Every agent rolls out once.** The runtime contract moved to `0.2`; gate and runner must share it, so the operator replaces each agent's Pods with the v0.2 gate and runner images. A custom `spec.runner.image` must implement contract `0.2`. Synchronous calls in flight finish during the drain; Pods restart one at a time per the Deployment's rolling update.

4. **Replicas.** An Agent without `workload.replicas` now leaves the replica count to a HorizontalPodAutoscaler or `kubectl scale`. Set `workload.replicas` if you relied on the operator resetting it.

5. **RBAC.** The chart adds the ClusterRole `crewkube-author` for the new kinds; bind it to the people and pipelines that write CrewKube resources.
