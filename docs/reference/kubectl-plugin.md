# kubectl crewkube

```text
kubectl crewkube call <agent> <interface>/<version> --caller <serviceaccount> [-f <file>|-] [-n <namespace>]
kubectl crewkube runs <agent> --caller <serviceaccount> [-n <namespace>]
kubectl crewkube catalog [--application <name>] [-n <namespace>]
kubectl crewkube eval run <evaluation> [--wait] [--timeout <duration>] [-n <namespace>]
kubectl crewkube flow run <flow> [--input <json>] [--wait] [--timeout <duration>] [-n <namespace>]
kubectl crewkube flow approve <run> <step> [--reject] [--reason <text>] [-n <namespace>]
kubectl crewkube user erase|export --username <name> [--issuer <issuer>] [--image <gate image>] [-n <namespace>]
kubectl crewkube knowledge import <agent> <knowledge> --caller <serviceaccount> [-f <file>|-] [-n <namespace>]
kubectl crewkube dashboard [--port <port>] [--caller <serviceaccount>] [-n <namespace>]
```

`call` creates a 10-minute token for the caller ServiceAccount, port-forwards to a ready Pod of the agent, sends the input from the file or standard input, and prints the output. An error status is printed with its problem details. You need permission to create tokens for the ServiceAccount and to port-forward to Pods.

`runs` lists the caller's newest asynchronous runs of the agent the same way, through the gate's `GET /v1/runs`: run ID, status, interface, creation time, and duration, never input or output. It works whether the namespace keeps runs as AgentRun objects or in a PostgreSQL [StateStore](statestore.md).

`catalog` prints one OpenAPI 3.1 document with the interfaces of every Agent in the namespace, or of one [Application](application.md)'s Agents. Paths, operation IDs, and schemas are prefixed with the agent's name. It reads the catalog ConfigMaps the operator keeps current, one per Agent (`crewkube-catalog-<agent>`, labeled `app.kubernetes.io/component=catalog`); you need permission to list ConfigMaps.

`eval run` starts a new run of an [AgentEvaluation](agentevaluation.md) by setting its annotation `crewkube.com/run-requested`; you need permission to patch it. With `--wait` it waits for the run's result (default timeout 35 minutes), prints the phase and the failed cases, and exits `0` when it passed, `1` when it failed, and `2` when it could not run.

`flow run` creates a [FlowRun](flow.md) of the Flow with the input (default `{}`) and your Kubernetes user as its user context, and prints its name. With `--wait` it waits until the run ends (default timeout 2 minutes; a run waiting for approval needs a longer one), prints each step's phase, and exits `0` when it succeeded, `1` when it failed, and `2` when it could not run. `flow approve` approves a waiting approval step, or rejects it with `--reject`; you must be one of the step's approvers. Both need the role `crewkube-flowrun` in the namespace.

`user erase` deletes one user's data in the namespace and prints the counts: the sessions they own or spoke in (a group session goes as a whole), their finished asynchronous runs, and the records of their partition in every [AgentMemory](agentmemory.md). Runs still in progress are kept and counted; erase again once they ended. `user export` prints the same data as one JSON document (`user`, `issuer`, `sessions`, `runs`, `memoryRecords`) and changes nothing. `--issuer` is the user context's issuer, empty for an unverified user; alice of one issuer is not alice of another. [Knowledge](agentknowledge.md) is shared, not personal, and is never touched. One namespace per command: loop over namespaces for a whole cluster.

`knowledge import` sends a JSON Lines file of records to an [AgentKnowledge](agentknowledge.md#writing-records) through a ready Pod of an agent that uses it, with a token of the caller, who must be one of the knowledge's editors, and prints how many records were created and updated. A malformed line writes nothing.

`dashboard` serves a read-only dashboard of the namespace on `127.0.0.1` until you stop it with Ctrl+C, and prints its address (`--port` picks the port, default a free one). It reads with your kubeconfig, so it shows exactly what you may read, and a list you may not read is a note on the page; there is no login and nothing runs in the cluster. Its pages:

| Page | Shows |
|---|---|
| Overview | The Agents with their status, revision, model, and interfaces; the agent graph: who calls which interface, and each agent's tools, memories, and knowledge; the Skills and who uses them; the Flows with their steps and newest FlowRuns. |
| Agent | Its conditions, revision, runner, interfaces, skills, policies, callers and tools, and its newest asynchronous runs. |
| Run | An [AgentRun](agentrun.md): status and error code, revision and served model, times, the timeline (tool calls with answer status and duration, approvals, peer runs), and its tool approvals with their decisions. |
| Flow run | A [FlowRun](flow.md): each step's status, times, route case, attempts, and approver. |

It never shows a payload: no input, output, tool arguments, error details, or flow outputs. Approvals are shown, not answered: use the [run API](http-api.md) or `flow approve`. Runs kept in a PostgreSQL [StateStore](statestore.md) are not AgentRun objects: with `--caller`, an agent's page lists them through its gate as that caller, like `runs`, so you need permission to create its tokens and to port-forward, and you see only that caller's runs.

A [StateStore](statestore.md) is reached only from the cluster, so for each one serving the namespace the command runs a Job with the gate image (by default the one the namespace's agents run; `--image` sets it) and the stores' credentials. The Job writes only counts to its termination message. An export is served on the Pod's loopback address and fetched through a port-forward, so the data never reaches a log. The Job and its Pod are deleted when the command ends, since their arguments name the user. Without a store serving runs, the command reads and deletes the AgentRun objects itself. A StateStore that is not ready stops the command: it may hold the user's data. You need permission to create and delete Jobs, list Deployments, Pods, and StateStores, port-forward to Pods (export), and list and delete AgentRuns when the namespace keeps runs as objects. The default timeout is 11 minutes.
