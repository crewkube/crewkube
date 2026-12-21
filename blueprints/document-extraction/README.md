# Document extraction

> Placeholder: the code follows once v0.2 is implemented.

**Use case.** Turn invoices or contracts into structured data: supplier, dates, amounts, line items.

**Shows.**

- A typed interface whose output schema the gate enforces, so callers always get valid JSON
- Asynchronous runs with `Prefer: respond-async`, idempotency keys, and the run's timeline
- A batch script that submits many documents and collects the results

**Planned files.** `agent.yaml`, `samples/` (fictitious documents), `submit.py` (batch client), `README.md`.

**Needs.** v0.2; run events v0.3.
