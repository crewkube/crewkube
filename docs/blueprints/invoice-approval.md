# Invoice checks with approval

<figure markdown="span" id="figure-35-1">
  ![Invoice checks with approval: the invoice Flow has the extractor agent read the invoice, looks up its purchase order, waits for accounts payable only when a CEL rule finds an exception, and books it in the ERP with an idempotency key](../assets/diagrams/blueprint-invoice-approval.svg)
  <figcaption>Figure 35.1 · Extract, look up the order, approve exceptions, book</figcaption>
</figure>

--8<-- "blueprints/invoice-approval/README.md:usecase"

--8<-- "blueprints/invoice-approval/README.md:needs"

--8<-- "blueprints/invoice-approval/README.md:files"

--8<-- "blueprints/invoice-approval/README.md:run"

[All files in `blueprints/invoice-approval`](https://github.com/crewkube/crewkube/tree/main/blueprints/invoice-approval)
