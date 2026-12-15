# Invoice checks with approval

> Placeholder: the code follows once v0.3 is implemented.

**Use case.** Check incoming invoices against purchase orders and expense rules. Clean invoices pass on their own; exceptions wait for a person.

**Shows.**

- A `Flow`: extract fields, look up the purchase order, check the rules, then route
- The `document-extraction` agent reused as the first step
- A `route` step: clean invoices go to booking, exceptions to an approval step
- The booking call last, after approval, with an idempotency key
- A run record for every invoice, for the audit

**Planned files.** `agents.yaml`, `flow.yaml`, `po-service/` (a small stand-in), `sample-invoices/`, `README.md`.

**Needs.** v0.3.
