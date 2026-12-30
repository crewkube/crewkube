# Refund approval

<!-- --8<-- [start:usecase] -->
**Use case.** An agent handles refund requests from the support desk and pays them with the payment service, but only after a team lead approved each payment.

**Shows.**

- A tool with `approval`: the gate holds the call, the run waits in `AwaitingApproval` with the tool and its arguments, and the call goes out unchanged only when an approver says yes
- Approvers are ServiceAccounts, separate from the caller: the support desk starts the run and can read the waiting call, but only the team leads' console may approve it
- Asynchronous runs (`Prefer: respond-async`): the approval waits within the run's deadline (`limits.budget.maxDuration`), and every decision lands in the run's timeline and the audit log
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
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/refund-approval/namespace.yaml) | Namespace `refunds` |
| [`payments-service.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/refund-approval/payments-service.yaml) | ConfigMap `payments-service`, Deployment `payments`, Service `payments` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/refund-approval/agent.yaml) | ServiceAccount `support-desk`, ServiceAccount `support-lead`, Agent `refunds` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/refund-approval
kubectl apply -n refunds -f blueprints/models/ollama-provider.yaml   # or OpenAI: see ../models
kubectl -n refunds wait agent/refunds --for=condition=Ready --timeout=2m
```

Send a request as the support desk, from a Pod:

```sh
DESK=$(kubectl -n refunds create token support-desk --audience crewkube.com/refunds)
kubectl -n refunds run call --rm -i --restart=Never --image=curlimages/curl:8.11.1 -- \
  -sS http://refunds.refunds/v1/interfaces/refund/v1 \
  -H "Authorization: Bearer $DESK" -H "Content-Type: application/json" -H "Prefer: respond-async" \
  -d '{"orderId":"A-1001","amount":"49.90","reason":"The parcel arrived damaged."}'
```

```json
{"runId":"…","status":"Accepted"}
```

The run goes to `AwaitingApproval` when the agent calls `issueRefund`. The team lead's console reads the waiting call and approves it:

```sh
LEAD=$(kubectl -n refunds create token support-lead --audience crewkube.com/refunds)
kubectl -n refunds run approve --rm -i --restart=Never --image=curlimages/curl:8.11.1 -- \
  -sS -X POST "http://refunds.refunds/v1/runs/<run id>:approve" \
  -H "Authorization: Bearer $LEAD" -H "Content-Type: application/json" -d '{"reason":"Photo checked."}'
```

The payment service logs `refund issued for order A-1001`, and `GET /v1/runs/<run id>` as the support desk shows the run `Succeeded` with the approval in its timeline. `:reject` instead gives the agent a tool result that says so and why; the payment is never made. A synchronous call cannot wait: the agent gets `approval needs an asynchronous run` at once and answers without paying.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=refund-approval
```

## Adapt it

- Point `issueRefund` at your payment service: its Service name, port, and path; the request body is the tool's arguments as JSON.
- Approvals that take longer than a run's deadline belong in a [Flow](https://crewkube.com/blueprints/invoice-approval/) with an approval step.
- Require approval for every refund tool in the namespace with an `AgentPolicy` `approvals` rule, so a new agent cannot forget it.
- Watch decisions on the CrewKube dashboard (Tool approvals panel, `crewkube_gate_approvals_total`).
- Clean up: `kubectl delete -k blueprints/refund-approval`.
<!-- --8<-- [end:run] -->
