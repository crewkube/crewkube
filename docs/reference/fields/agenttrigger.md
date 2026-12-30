<!-- Generated from the AgentTrigger CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | AgentTriggerSpec calls one interface of one Agent on a schedule, with the trigger's own identity. |
| `spec.input` | object | Input is the call's input: literal JSON, or values written exactly "${expr}" in CEL over trigger.name and trigger.scheduledTime (RFC 3339). Default {}. |
| `spec.overlap` | string | Overlap: Skip (default) skips a time while the previous run is going; Allow starts another run. One of `Skip`, `Allow`. Default `Skip`. |
| `spec.schedule` | string | Schedule in cron format, such as "0 6 * * *". Required. At most 128. |
| `spec.suspend` | boolean | Suspend stops new calls; a run that is going finishes. |
| `spec.target` | object | Target is the interface called. Required. |
| `spec.target.agent` | string | Required. At most 63. |
| `spec.target.interface` | string | Interface name. Default ask. |
| `spec.target.version` | string | Version of the interface. Default v1. |
| `spec.timeZone` | string | TimeZone of the schedule, such as Europe/Berlin. Default UTC. At most 64. |
| `status` | object | AgentTriggerStatus is the observed state of an AgentTrigger. |
| `status.conditions` | list of object | Conditions: Ready once the target exists and admits the trigger and the input is valid. |
| `status.conditions[].lastTransitionTime` | string | lastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. Required. |
| `status.conditions[].message` | string | message is a human readable message indicating details about the transition. This may be an empty string. Required. At most 32768. |
| `status.conditions[].observedGeneration` | integer | observedGeneration represents the .metadata.generation that the condition was set based upon. For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. Minimum 0. |
| `status.conditions[].reason` | string | reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. Required. At most 1024. |
| `status.conditions[].status` | string | status of the condition, one of True, False, Unknown. Required. One of `True`, `False`, `Unknown`. |
| `status.conditions[].type` | string | type of condition in CamelCase or in foo.example.com/CamelCase. Required. At most 316. |
| `status.lastRun` | object | LastRun is the run of the last call that ended. |
| `status.lastRun.error` | string | Error of a failed run or call. |
| `status.lastRun.id` | string | ID of the run; read it with GET /v1/runs/{id} as the trigger's caller. |
| `status.lastRun.scheduledTime` | string | ScheduledTime the call was for. |
| `status.lastRun.status` | string | Status: the run's phase, or Failed when the call did not start one. Required. One of `Accepted`, `Running`, `AwaitingApproval`, `Succeeded`, `Failed`, `Cancelled`, `Interrupted`. |
| `status.lastScheduleTime` | string | LastScheduleTime is the last time a call was started. |
| `status.observedGeneration` | integer |  |
