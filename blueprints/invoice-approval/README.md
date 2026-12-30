# Invoice checks with approval

<!-- --8<-- [start:usecase] -->
**Use case.** Check incoming invoices against purchase orders. Clean invoices are booked on their own; an invoice without a matching purchase order, or above its amount, waits for accounts payable.

**Shows.**

- A `Flow` that extracts fields with an agent, then calls services: the purchase order lookup and the booking
- A rule as plain CEL in `when`: the approval step runs only for exceptions; when it is skipped, the booking still follows
- An approval step for the group `accounts-payable`
- The booking last, with the flow engine's idempotency key, so a restarted engine never books twice
- A `FlowRun` for every invoice, as the audit record of who approved what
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
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/invoice-approval/namespace.yaml) | Namespace `invoices` |
| [`erp-service.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/invoice-approval/erp-service.yaml) | ConfigMap `erp-service`, Deployment `erp`, Service `erp` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/invoice-approval/agent.yaml) | Agent `extractor` |
| [`flow.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/invoice-approval/flow.yaml) | Flow `invoice` |
| [`rbac.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/invoice-approval/rbac.yaml) | RoleBinding `accounts-payable-flowruns` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/invoice-approval
kubectl apply -n invoices -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n invoices wait flow/invoice --for=condition=Ready --timeout=3m

kubectl crewkube flow run invoice -n invoices --wait \
  --input "$(jq -Rs '{document: .}' blueprints/invoice-approval/samples/invoice.txt)"
# flowrun/invoice-q8n4d created
# flowrun/invoice-q8n4d: Succeeded
#   extract: Succeeded
#   order: Succeeded
#   review: Skipped
#   book: Succeeded
```

Change the total in the sample above 1200, and the run waits at `review` until someone in `accounts-payable` decides:

```sh
kubectl crewkube flow approve invoice-q8n4d review -n invoices --reason "price change agreed"
```

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=invoice-approval
```

## Adapt it

- Point `order` and `book` at your ERP, or a small adapter in front of it. Each call carries the Flow's token (audience `crewkube.com/invoices/erp`) and an `Idempotency-Key`.
- Add rules to `when`: a supplier allowlist from the order lookup, a tolerance (`total > amount * 1.02`), a currency check.
- Let an agent check the expense rules first and route on its [decision](https://crewkube.com/concepts/interfaces/#decisions), as the [incident-flow](https://crewkube.com/blueprints/incident-flow/) blueprint does.
- Clean up: `kubectl delete -k blueprints/invoice-approval`.
<!-- --8<-- [end:run] -->
