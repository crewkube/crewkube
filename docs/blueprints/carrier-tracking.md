# Carrier tracking outside the cluster

<figure markdown="span" id="figure-39-1">
  ![Carrier tracking: the shipment-exceptions agent reads the parcel's tracking history from the carrier's MCP server on the internet; its calls go through the namespace's egress gateway, which adds the carrier's key, so the agent Pod never holds it](../assets/diagrams/blueprint-carrier-tracking.svg)
  <figcaption>Figure 39.1 · Outside calls go through the egress gateway, which holds the key</figcaption>
</figure>

--8<-- "blueprints/carrier-tracking/README.md:usecase"

--8<-- "blueprints/carrier-tracking/README.md:needs"

--8<-- "blueprints/carrier-tracking/README.md:files"

--8<-- "blueprints/carrier-tracking/README.md:run"

[All files in `blueprints/carrier-tracking`](https://github.com/crewkube/crewkube/tree/main/blueprints/carrier-tracking)
