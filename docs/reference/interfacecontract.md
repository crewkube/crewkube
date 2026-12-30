# InterfaceContract

Concept: [Interfaces](../concepts/interfaces.md)

```yaml
apiVersion: crewkube.com/v1beta1
kind: InterfaceContract
```

One operation's description and schemas per version, implemented by several Agent interfaces: the agents that can each answer a ticket, or a new agent replacing an old one. An interface names the contract instead of declaring its schemas, so the copies cannot drift.

```yaml
apiVersion: crewkube.com/v1beta1
kind: InterfaceContract
metadata:
  name: answer-ticket
  namespace: support
spec:
  description: Answer a support ticket.
  versions:
    - version: v1
      inputSchema:
        type: object
        required: [ticket]
        properties:
          ticket: {type: string}
      outputSchema:
        type: object
        required: [answer]
        properties:
          answer: {type: string}
---
# in an Agent
interfaces:
  - name: answer
    version: v1                 # implements the contract's v1
    contract: answer-ticket
    allowedCallers:
      - serviceAccount: support-portal
```

| Field | Type | Meaning |
|---|---|---|
| `spec.description` | string | Shown in discovery and OpenAPI for every implementation. |
| `spec.versions[].version` | string, required | Such as `v1`. An interface implements the version named like its own `version`. |
| `spec.versions[].inputSchema` | JSON Schema 2020-12, required | Schema of the request body. |
| `spec.versions[].outputSchema` | JSON Schema 2020-12 | Schema of the response body. Not with `decision`. |
| `spec.versions[].decision` | `{options, reason}` | A decision interface's options and whether it gives a reason. Not with `outputSchema`. |
| `status.implementations[]` | `{version, agents, incompatible}` | Per version, the Agents of the namespace implementing it, and those refusing its current schemas. |
| `status.conditions` | list | `Ready` once every version's schemas compile; otherwise `False` with `InvalidSchema`. |

`kubectl get interfacecontracts` shows the versions and the implementing Agents.

## In the Agent

An interface has `contract` or `inputSchema`, never both; with `contract` it sets no `description`, `outputSchema`, or `decision`. Everything else stays in the interface: `instructions`, `allowedCallers`, user context, `session`, `guardrails`. A missing contract is `ContractNotFound`, a missing version `ContractVersionMissing`.

## Changing a contract

Each implementing Agent compares the contract's schemas with the ones it applied last, as for inline schemas. An incompatible edit of a version is therefore applied by none of them: each keeps serving and reports `IncompatibleInterfaceChange`, and the contract lists them under `incompatible`. Publish a new version instead, and move the interfaces to it. A compatible edit rolls out every implementing Agent and the Agents calling them.

A decision contract carries only the options and the reason; its implementations have no `examples`, `minConfidence`, or `whenUnsure`.

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/interfacecontract.md"
