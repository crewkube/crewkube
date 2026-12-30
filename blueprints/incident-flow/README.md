# Incident flow

<!-- --8<-- [start:usecase] -->
**Use case.** Investigate an incident in fixed steps: collect what the logs and the metrics say in parallel, classify the incident, ask the matching specialist for next steps, and publish the report on the status page only after an on-call engineer approves.

**Shows.**

- A `Flow` with two parallel steps and a step that depends on both (`dependsOn`)
- A `route` step on a [decision interface](https://crewkube.com/concepts/interfaces/#decisions): database incidents go to `dba`, all others to `sre`; the cases are checked against the decision's options before any run
- An approval step for the group `oncall`, decided with `kubectl crewkube flow approve`
- A service step last, after approval: the status page
- The run's user context reaching only the agents that trust the Flow with it (`assertsUser`)
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/incident-flow/namespace.yaml) | Namespace `incidents` |
| [`status-page.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/incident-flow/status-page.yaml) | ConfigMap `status-page`, Deployment `status-page`, Service `status-page` |
| [`agents.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/incident-flow/agents.yaml) | ServiceAccount `incident-api`, Agent `log-summary`, Agent `metrics-check`, Agent `incident-classifier`, Agent `dba`, Agent `sre` |
| [`flow.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/incident-flow/flow.yaml) | Flow `incident` |
| [`rbac.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/incident-flow/rbac.yaml) | RoleBinding `oncall-flowruns` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/incident-flow
kubectl apply -n incidents -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n incidents wait flow/incident --for=condition=Ready --timeout=3m

kubectl crewkube flow run incident --input '{"incidentId":"INC-4711"}' -n incidents
# flowrun/incident-x7k2p created
kubectl -n incidents get flowrun incident-x7k2p -o jsonpath='{.status.steps[*].phase}'
# Succeeded Succeeded Succeeded Succeeded AwaitingApproval Pending
```

An on-call engineer (a member of the group `oncall`) approves:

```sh
kubectl crewkube flow approve incident-x7k2p approve -n incidents --reason "next steps checked"
kubectl -n incidents get flowrun incident-x7k2p -o jsonpath='{.status.phase}'
# Succeeded
kubectl -n incidents logs deployment/status-page
# incident report published
```

`flowrun.yaml` starts a run with `kubectl create -f` instead. Your incident tooling can start runs over HTTP as the ServiceAccount `incident-api`, passing the engineer in `Crewkube-User`; the URL is in `kubectl -n incidents get flow incident -o jsonpath='{.status.url}'`.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=incident-flow
```

## Adapt it

- Point `publish` at your status page: change `service`, `port`, and `path`, or put a small adapter Service in front of it. It sees the Flow's token (audience `crewkube.com/incidents/status-page`) and the approver in `Crewkube-User`.
- Give `log-summary` and `metrics-check` tools for your log and metrics stores, as in the [log-monitoring](https://crewkube.com/blueprints/log-monitoring/) blueprint.
- Add an option to the classifier's decision and a case to the route for each team with its own specialist.
- Skip the approval for minor incidents: give the approval step `when: "steps.classify.output.decision == 'database'"`; the steps after a skipped approval still run.
- Run it on Argo Workflows: set `engine: argo` in `flow.yaml` (Argo Workflows installed); runs, approvals, and outputs work the same, and each step shows up in Argo's UI.
- Clean up: `kubectl delete -k blueprints/incident-flow`.
<!-- --8<-- [end:run] -->
