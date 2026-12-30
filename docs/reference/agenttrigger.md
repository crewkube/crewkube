# AgentTrigger

Concept: [Runs and events](../concepts/runs.md#schedules)

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentTrigger
```

Calls one interface of one Agent on a schedule, with its own identity. The operator creates a ServiceAccount `trigger-<name>` and a CronJob, both owned by the trigger; each Job runs the gate image in call mode with a token for the namespace audience. No component of its own runs between calls.

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentTrigger
metadata:
  name: nightly-report
  namespace: support
spec:
  schedule: "0 6 * * *"
  timeZone: Europe/Berlin
  target:
    agent: report-writer
    interface: daily-report
    version: v1
  input:
    day: "${trigger.scheduledTime}"
---
# in report-writer's interface daily-report/v1
allowedCallers:
  - trigger: nightly-report
```

| Field | Type | Meaning |
|---|---|---|
| `spec.schedule` | string, required | Cron format, such as `0 6 * * *`. |
| `spec.timeZone` | string | Such as `Europe/Berlin`. Default UTC. |
| `spec.target` | `{agent, interface, version}` | The interface called; `interface` defaults to `ask`, `version` to `v1`. |
| `spec.input` | JSON | The call's input, default `{}`. A string value written exactly `"${expr}"` is a CEL expression over `trigger.name` and `trigger.scheduledTime` (RFC 3339) and is replaced by its value. |
| `spec.overlap` | `Skip` (default), `Allow` | `Skip` skips a scheduled time while the previous run is still going. |
| `spec.suspend` | bool | Stops new calls; a run that is going finishes. |
| `status.lastScheduleTime` | time | When the last call started. |
| `status.lastRun` | `{id, status, scheduledTime, error}` | The run of the last call that ended. |
| `status.conditions` | list | `Ready`. |

The name has at most 52 characters, as a CronJob's.

## Calls

Each scheduled time is one asynchronous run with the idempotency key `<trigger UID>/<scheduled time>`, so a retried Job follows the same run instead of starting another. The Job follows the run until it ends and succeeds only when the run succeeded. Read a run with `GET /v1/runs/{id}` as the trigger's ServiceAccount, or with `kubectl get agentrun <id>`. A trigger sends no user context.

## Checks

While `Ready` is `False`, the CronJob is suspended, so no Job fails for a reason the status already gives:

| Reason | Meaning |
|---|---|
| `TargetNotFound` | The Agent or its interface version does not exist. |
| `CallerNotAllowed` | The interface has no `allowedCallers` entry `trigger: <name>`, or requires a user context. |
| `InvalidInput` | An expression in `input` does not compile. |
| `InputSchemaMismatch` | Input without expressions does not match the interface's input schema. Input with expressions is checked by the gate at each call. |
| `OwnershipConflict` | A CronJob or ServiceAccount of that name exists and is not the trigger's. |

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/agenttrigger.md"
