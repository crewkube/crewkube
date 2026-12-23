# API versioning

- **v1alpha1**: no compatibility guarantee; fields may change between releases.
- **v1beta1**: follows the [Kubernetes API deprecation policy](https://kubernetes.io/docs/reference/using-api/deprecation-policy/), with conversion between versions.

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
