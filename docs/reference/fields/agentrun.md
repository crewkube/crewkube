<!-- Generated from the AgentRun CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | AgentRunSpec is the call as it was accepted. The gate that accepts an async call writes it; nobody changes it afterwards except to request cancellation. |
| `spec.agent` | string | Agent serves the run. Required. |
| `spec.budget` | string | Budget is the incoming Crewkube-Budget. |
| `spec.callChain` | string | CallChain is the incoming Crewkube-Call-Chain. |
| `spec.caller` | string | Caller is the token subject of the caller; only it can read or cancel the run. Required. |
| `spec.cancelRequested` | boolean | CancelRequested asks the gate that runs it to stop. |
| `spec.input` | any | Input is the request body. Required. |
| `spec.interface` | string | Interface and Version that were called. Required. |
| `spec.user` | string | User and UserIssuer are the trusted user context the run acts for. |
| `spec.userIssuer` | string |  |
| `spec.version` | string | Required. |
| `status` | object | AgentRunStatus is what became of the run. |
| `status.approvals` | map of object | Approvals are the run's tool calls that needed an approval, by idempotency key: the call while it waits, then its answer. |
| `status.completionTime` | string |  |
| `status.error` | object | Error of a failed, cancelled, or interrupted run. |
| `status.error.code` | string | Required. |
| `status.error.detail` | string |  |
| `status.output` | any | Output of a succeeded run. |
| `status.phase` | string | RunPhase is where an async run stands. An empty phase is Accepted. One of `Accepted`, `Running`, `AwaitingApproval`, `Succeeded`, `Failed`, `Cancelled`, `Interrupted`. |
| `status.pod` | string | Pod runs it. |
| `status.revision` | string | Revision is the configuration digest of the agent revision that runs it: the Agent's status.configDigest at the time, which names its ControllerRevision &lt;agent&gt;-&lt;digest&gt;. |
| `status.servedModel` | string | ServedModel is the model that answered the run's last model call, as the provider or gateway named it; it can differ from the Agent's model name when a gateway maps an alias. |
| `status.startTime` | string |  |
| `status.timeline` | list of object | Timeline of the run, oldest first. |
| `status.timeline[].approval` | string | Approval is the answer to a tool call that needed one: approved, rejected, or timedOut; By is the approver's ServiceAccount. |
| `status.timeline[].by` | string |  |
| `status.timeline[].durationMs` | integer |  |
| `status.timeline[].idempotencyKey` | string |  |
| `status.timeline[].peerRunId` | string | PeerRunID is the run ID a peer agent answered with. |
| `status.timeline[].phase` | string | Phase is set for a phase change. One of `Accepted`, `Running`, `AwaitingApproval`, `Succeeded`, `Failed`, `Cancelled`, `Interrupted`. |
| `status.timeline[].status` | integer |  |
| `status.timeline[].time` | string | Required. |
| `status.timeline[].tool` | string | Tool, IdempotencyKey, Status, and DurationMs describe a tool call. |
