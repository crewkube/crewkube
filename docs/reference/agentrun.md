# AgentRun

Concept: [Runs and events](../concepts/runs.md)

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentRun
```

An asynchronous run, stored by the agent's gate when a caller sends `Prefer: respond-async` (see [HTTP API](http-api.md#asynchronous-runs)), unless a PostgreSQL [StateStore](statestore.md#runs) serves the namespace's runs. Only gates write AgentRuns; callers read them through the HTTP API, which checks that they started the run. Payloads are user data: grant `agentruns` only to those who may read every input and output of the namespace (the chart's `crewkube-author` role does not include them).

| Field | Meaning |
|---|---|
| `spec.agent`, `spec.interface`, `spec.version` | What was called. |
| `spec.caller` | The caller's token subject; only it can read or cancel the run. |
| `spec.user`, `spec.userIssuer` | The trusted user context the run acts for. |
| `spec.callChain`, `spec.budget` | The incoming `Crewkube-Call-Chain` and `Crewkube-Budget`. |
| `spec.input` | The request body, at most 256 KiB. |
| `spec.cancelRequested` | Asks the gate that runs it to stop. |
| `status.phase` | `Accepted`, `Running`, `AwaitingApproval` (a tool call waits for an approver), `Succeeded`, `Failed`, `Cancelled`, or `Interrupted` (the Pod or runner was lost; AgentRuns are not resumed: checkpoints need a PostgreSQL [StateStore](statestore.md#runs)). |
| `status.pod`, `status.revision` | The Pod and the agent revision that ran it. |
| `status.servedModel` | The model that answered the last model call, as the provider or gateway reported it. |
| `status.startTime`, `status.completionTime` | |
| `status.output` | Output of a succeeded run. |
| `status.error` | `{code, detail}` of a failed, cancelled, or interrupted run. |
| `status.timeline[]` | Phase changes and tool calls (tool, idempotency key, status, duration, peer run ID), and approval answers (`approval`: `approved`, `rejected`, or `timedOut`; `by`), never payloads. |
| `status.approvals` | The tool calls that needed an approval, by idempotency key: `tool`, `arguments`, `expires`, then `decision`, `by`, `reason`, `time`. The arguments are user data: approvers read them through the gate. |

Limits: 100 accepted or running runs per agent and 1,000 per namespace (more get `429 RateLimited`); runs are deleted seven days after acceptance or with their Agent.

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/agentrun.md"
