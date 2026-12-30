# Product catalog enrichment

<figure markdown="span" id="figure-31-1">
  ![Product catalog enrichment: the importer submits each product as an asynchronous run keyed by its SKU; the enricher agent writes the listing; when its queue is full the gate answers 429 with Retry-After and the importer waits](../assets/diagrams/blueprint-catalog-enrichment.svg)
  <figcaption>Figure 31.1 · Batches as asynchronous runs, with backpressure</figcaption>
</figure>

--8<-- "blueprints/catalog-enrichment/README.md:usecase"

--8<-- "blueprints/catalog-enrichment/README.md:needs"

--8<-- "blueprints/catalog-enrichment/README.md:files"

--8<-- "blueprints/catalog-enrichment/README.md:run"

[All files in `blueprints/catalog-enrichment`](https://github.com/crewkube/crewkube/tree/main/blueprints/catalog-enrichment)
