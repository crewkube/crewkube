<!-- Generated from the FlowRun CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | FlowRunSpec is one execution of a Flow. Only approvals may change after creation. |
| `spec.approvals` | list of object | Approvals given; entries are only added, each by the approver it names. At most 20. |
| `spec.approvals[].decision` | string | ApprovalDecision approves or rejects a step. Required. One of `Approve`, `Reject`. |
| `spec.approvals[].reason` | string | At most 1024. |
| `spec.approvals[].step` | string | Required. |
| `spec.approvals[].user` | string | User is the approver: the admission webhook refuses any name but the requesting user's. Required. At most 253. |
| `spec.flow` | string | Flow of the run's namespace. Required. At most 58. |
| `spec.input` | object | Input of the run, flow.input in expressions. |
| `spec.user` | object | User is the run's user context, passed to every step. With kubectl it can only be the requesting Kubernetes user, with issuer kubernetes. |
| `spec.user.issuer` | string | At most 253. |
| `spec.user.username` | string | Required. At most 253. |
| `status` | object | FlowRunStatus is the observed state of a FlowRun. Step outputs are in the Secret named in outputs, readable only by the flow engine. |
| `status.calls` | integer | Calls made so far, retries and attempts included. |
| `status.completionTime` | string |  |
| `status.error` | string | Error of a failed run: the failed step and its reason. |
| `status.flowGeneration` | integer | FlowGeneration is the generation of the Flow the run started with. The built-in engine keeps running that version when the Flow changes during the run. |
| `status.outputs` | string | Outputs is the Secret holding step outputs and the run's output. |
| `status.phase` | string | FlowRunPhase is where a run stands. One of `Pending`, `Running`, `AwaitingApproval`, `Succeeded`, `Failed`. |
| `status.startTime` | string |  |
| `status.steps` | list of object | Steps in the Flow's order. |
| `status.steps[].accepted` | boolean | Accepted is false when evaluate ran out of attempts and onExhausted is UseLast. |
| `status.steps[].approvedBy` | string | ApprovedBy is the approver who decided. |
| `status.steps[].attempts` | integer | Attempts of an evaluate step (the last item's). |
| `status.steps[].case` | string | Case a route step took. |
| `status.steps[].completionTime` | string |  |
| `status.steps[].items` | integer | Items of a forEach step. |
| `status.steps[].message` | string |  |
| `status.steps[].name` | string | Required. |
| `status.steps[].phase` | string | StepPhase is where a step stands. Required. One of `Pending`, `Running`, `AwaitingApproval`, `Succeeded`, `Failed`, `Skipped`. |
| `status.steps[].reason` | string | Reason a step failed: NoRoute, TooManyItems, NotAccepted, Rejected, ApprovalTimeout, Timeout, CallFailed, InvalidExpression. |
| `status.steps[].revisions` | list of string | Revisions are the configuration digests of the agent revisions that served the step's calls. |
| `status.steps[].runs` | list of object | Runs are the agent runs the step's calls started, oldest first; on the argo engine they appear once the step has ended. Their timelines and artifacts are read through the Flow's endpoint. |
| `status.steps[].runs[].agent` | string | Required. |
| `status.steps[].runs[].id` | string | ID is the run's ID at the agent. Required. |
| `status.steps[].runs[].interface` | string | Required. |
| `status.steps[].runs[].version` | string | Required. |
| `status.steps[].startTime` | string |  |
