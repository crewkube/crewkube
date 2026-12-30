# Application

Concept: [Agent](../concepts/agent.md#grouping-agents-in-an-application)

```yaml
apiVersion: crewkube.com/v1beta1
kind: Application
```

An optional group of Agents with aggregate status. Agents join with `spec.applicationRef.name`; the Application only reports and never creates or changes workloads. Agents and their Application can be applied in any order.

| Field | Type | Meaning |
|---|---|---|
| `spec.description` | string | What the application does, for people and the [catalog](kubectl-plugin.md). |
| `status.agents` | strings | The members' names, sorted. |
| `status.readyAgents` | int | Members that are `Ready`. |
| `status.unresolved` | strings | Members whose references do not resolve, as `<agent>: <reason>`, such as a tool target that does not exist. |
| `status.conditions` | list | `Ready`: `AllReady`, `MembersNotReady`, or `NoMembers`. |

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/application.md"
