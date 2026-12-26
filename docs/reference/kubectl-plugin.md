# kubectl crewkube

```text
kubectl crewkube call <agent> <interface>/<version> --caller <serviceaccount> [-f <file>|-] [-n <namespace>]
kubectl crewkube runs <agent> --caller <serviceaccount> [-n <namespace>]
kubectl crewkube catalog [--application <name>] [-n <namespace>]
kubectl crewkube eval run <evaluation> [--wait] [--timeout <duration>] [-n <namespace>]
kubectl crewkube flow run <flow> [--input <json>] [--wait] [--timeout <duration>] [-n <namespace>]
kubectl crewkube flow approve <run> <step> [--reject] [--reason <text>] [-n <namespace>]
```

`call` creates a 10-minute token for the caller ServiceAccount, port-forwards to a ready Pod of the agent, sends the input from the file or standard input, and prints the output. An error status is printed with its problem details. You need permission to create tokens for the ServiceAccount and to port-forward to Pods.

`runs` lists the caller's newest asynchronous runs of the agent the same way, through the gate's `GET /v1/runs`: run ID, status, interface, creation time, and duration, never input or output. It works whether the namespace keeps runs as AgentRun objects or in a PostgreSQL [StateStore](statestore.md).

`catalog` prints one OpenAPI 3.1 document with the interfaces of every Agent in the namespace, or of one [Application](application.md)'s Agents. Paths, operation IDs, and schemas are prefixed with the agent's name. It reads the ConfigMap `crewkube-catalog`, which the operator keeps current; you need permission to read it.

`eval run` starts a new run of an [AgentEvaluation](agentevaluation.md) by setting its annotation `crewkube.com/run-requested`; you need permission to patch it. With `--wait` it waits for the run's result (default timeout 35 minutes), prints the phase and the failed cases, and exits `0` when it passed, `1` when it failed, and `2` when it could not run.

`flow run` creates a [FlowRun](flow.md) of the Flow with the input (default `{}`) and your Kubernetes user as its user context, and prints its name. With `--wait` it waits until the run ends (default timeout 2 minutes; a run waiting for approval needs a longer one), prints each step's phase, and exits `0` when it succeeded, `1` when it failed, and `2` when it could not run. `flow approve` approves a waiting approval step, or rejects it with `--reject`; you must be one of the step's approvers. Both need the role `crewkube-flowrun` in the namespace.
