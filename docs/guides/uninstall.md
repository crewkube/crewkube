# Uninstall

Remove CrewKube in this order: first the resources, while the operator still runs, then the operator, then the CRDs. The operator removes what it generated for each resource, including a namespace's model and egress gateways once nothing there uses them, so deleting the resources first leaves nothing behind.

!!! info "What you need"

    Cluster-admin access: the steps delete resources in every namespace, the chart, and the CRDs.

## 1. Delete the agents and their resources

!!! warning
    This deletes every CrewKube resource in the cluster, of every kind: Agents, ModelProviders, ToolProviders, Skills, Flows, policies, stores, triggers, memories, and the rest, and with the Agents their stored runs. Calls to the agents fail from then on. Data in your own Redis, PostgreSQL, or S3 stores stays there.

The kinds, all of the API group `crewkube.com`:

```sh
kinds=$(kubectl api-resources --api-group=crewkube.com -o name | paste -sd, -)
```

See what will go:

```sh
kubectl get "$kinds" --all-namespaces
```

Delete it:

```sh
kubectl delete "$kinds" --all --all-namespaces --wait
```

Each Agent takes its Deployment, Service, ConfigMaps, ServiceAccount, and NetworkPolicies with it; Flows, triggers, and evaluations take their Jobs and CronJobs. Wait until no workload of CrewKube is left:

```sh
kubectl get deployments,jobs,cronjobs --all-namespaces -l app.kubernetes.io/managed-by=crewkube
# No resources found
```

## 2. Uninstall the operator

```sh
helm uninstall crewkube --namespace crewkube-system --wait
kubectl delete namespace crewkube-system
```

This removes the operator, its admission webhook, the webhook's certificate, and the operator's RBAC.

## 3. Delete the CRDs

Helm never deletes the CRDs of a chart, so you delete them yourself, every CRD of the group `crewkube.com`:

```sh
kubectl get crd -o name | grep '\.crewkube\.com$' | xargs kubectl delete
```

Deleting a CRD deletes every resource of its kind in the cluster.

## 4. Check that nothing is left

```sh
kubectl get deployments,services,configmaps,serviceaccounts,roles,rolebindings,networkpolicies \
  --all-namespaces -l app.kubernetes.io/managed-by=crewkube
# No resources found
kubectl get crd -o name | grep '\.crewkube\.com$'
kubectl get validatingwebhookconfigurations -o name | grep crewkube
```

If the operator was removed before step 1, what it generated is still there. Remove it by its label:

```sh
kubectl delete deployments,jobs,cronjobs,services,configmaps,serviceaccounts,roles,rolebindings,networkpolicies \
  --all-namespaces -l app.kubernetes.io/managed-by=crewkube
```

## What stays

These belong to you, not to CrewKube; delete them if you no longer need them:

- Secrets with API keys, such as `hosted-key`, and their annotation `crewkube.com/usable-by`.
- The callers' ServiceAccounts, such as `demo-caller`, and the token volumes of their Pods.
- Namespaces you created, such as `demo`, and models you run yourself, such as Ollama in `models`.
- The `kubectl crewkube` plugin: `sudo rm /usr/local/bin/kubectl-crewkube`.
- The [coding assistant files](../reference/assistants.md), if you installed them: `rm -r ~/.claude/skills/crewkube` (or `~/.codex/skills/crewkube`).

For this guide's demo only, deleting its namespaces is enough before step 2:

```sh
kubectl delete namespace demo models
```

## Keep the agents, remove only the operator

Agents keep serving when the operator is not running: their gate, runner, and NetworkPolicies need no operator. To remove only the operator, run step 2 and keep the CRDs. Nothing reconciles the agents then: changes to CrewKube resources take effect only once the operator is installed again.
