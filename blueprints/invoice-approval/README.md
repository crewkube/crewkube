# Invoice checks with approval

**Use case.** Check incoming invoices against purchase orders. Clean invoices are booked on their own; an invoice without a matching purchase order, or above its amount, waits for accounts payable.

**Shows.**

- A `Flow` that extracts fields with an agent, then calls services: the purchase order lookup and the booking
- A rule as plain CEL in `when`: the approval step runs only for exceptions; when it is skipped, the booking still follows
- An approval step for the group `accounts-payable`
- The booking last, with the flow engine's idempotency key, so a restarted engine never books twice
- A `FlowRun` for every invoice, as the audit record of who approved what

**Needs.** CrewKube v0.3 and the `kubectl crewkube` plugin.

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

## Adapt it

- Point `order` and `book` at your ERP, or a small adapter in front of it. Each call carries the Flow's token (audience `crewkube.com/invoices/erp`) and an `Idempotency-Key`.
- Add rules to `when`: a supplier allowlist from the order lookup, a tolerance (`total > amount * 1.02`), a currency check.
- Let an agent check the expense rules first and route on its [decision](../../docs/concepts/interfaces.md#decisions), as the [incident-flow](../incident-flow/) blueprint does.
- Clean up: `kubectl delete -k blueprints/invoice-approval`.
