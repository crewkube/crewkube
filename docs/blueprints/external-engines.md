# External workflow engines

<figure markdown="span" id="figure-41-1">
  ![External workflow engines: an Argo Workflows step or a Temporal activity calls the summarizer agent's interface over plain HTTP with a projected ServiceAccount token; the engine does retries and keeps the state](../assets/diagrams/blueprint-external-engines.svg)
  <figcaption>Figure 41.1 · Argo or Temporal call the agent over plain HTTP</figcaption>
</figure>

--8<-- "blueprints/external-engines/README.md:usecase"

--8<-- "blueprints/external-engines/README.md:needs"

--8<-- "blueprints/external-engines/README.md:files"

--8<-- "blueprints/external-engines/README.md:run"

[All files in `blueprints/external-engines`](https://github.com/crewkube/crewkube/tree/main/blueprints/external-engines)
