# API versioning

- **v1alpha1**: no compatibility guarantee; fields may change between releases.
- **v1beta1**: replaces `v1alpha1` without conversion: reapply your resources with `apiVersion: crewkube.com/v1beta1`. From then on, CrewKube follows the [Kubernetes API deprecation policy](https://kubernetes.io/docs/reference/using-api/deprecation-policy/), with conversion to later versions.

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
