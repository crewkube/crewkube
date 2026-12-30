# Incident flow

<figure markdown="span" id="figure-28-1">
  ![Incident flow: the incident Flow asks the log-summary and metrics-check agents in parallel, has the classifier decide, routes to the dba or sre agent, waits for an on-call engineer to approve, then publishes on the status page](../assets/diagrams/blueprint-incident-flow.svg)
  <figcaption>Figure 28.1 · Parallel steps, a route, an approval, then the status page</figcaption>
</figure>

--8<-- "blueprints/incident-flow/README.md:usecase"

--8<-- "blueprints/incident-flow/README.md:needs"

--8<-- "blueprints/incident-flow/README.md:files"

--8<-- "blueprints/incident-flow/README.md:run"

[All files in `blueprints/incident-flow`](https://github.com/crewkube/crewkube/tree/main/blueprints/incident-flow)
