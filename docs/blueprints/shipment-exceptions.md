# Shipment exception handling

<figure markdown="span" id="figure-38-1">
  ![Shipment exception handling: the carrier integration posts each failed delivery to the shipment-exceptions agent, whose decision interface picks the next step](../assets/diagrams/blueprint-shipment-exceptions.svg)
  <figcaption>Figure 38.1 · Each failed delivery gets a next step</figcaption>
</figure>

--8<-- "blueprints/shipment-exceptions/README.md:usecase"

--8<-- "blueprints/shipment-exceptions/README.md:needs"

--8<-- "blueprints/shipment-exceptions/README.md:files"

--8<-- "blueprints/shipment-exceptions/README.md:run"

[All files in `blueprints/shipment-exceptions`](https://github.com/crewkube/crewkube/tree/main/blueprints/shipment-exceptions)
