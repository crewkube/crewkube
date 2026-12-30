# Customer support

<figure markdown="span" id="figure-18-1">
  ![Customer support: the storefront asks the support agent on behalf of a customer; the agent looks up orders in the existing orders service, remembers facts per customer, searches the shared policies, and blocks answers that contain secrets; memory and knowledge live in PostgreSQL](../assets/diagrams/blueprint-customer-support.svg)
  <figcaption>Figure 18.1 · The storefront asks for a customer; the agent uses orders, memory, and policies</figcaption>
</figure>

--8<-- "blueprints/customer-support/README.md:usecase"

--8<-- "blueprints/customer-support/README.md:needs"

--8<-- "blueprints/customer-support/README.md:files"

--8<-- "blueprints/customer-support/README.md:run"

[All files in `blueprints/customer-support`](https://github.com/crewkube/crewkube/tree/main/blueprints/customer-support)
