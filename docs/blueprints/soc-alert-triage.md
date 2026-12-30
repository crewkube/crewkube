# SOC alert triage

<figure markdown="span" id="figure-27-1">
  ![SOC alert triage: the SIEM sends each alert to the alert-triage agent; secrets in the alert are redacted, the decision interface sorts it with a confidence, and alerts it is unsure about count as suspicious for an analyst](../assets/diagrams/blueprint-soc-alert-triage.svg)
  <figcaption>Figure 27.1 · Each alert gets a decision; unsure ones go to an analyst</figcaption>
</figure>

--8<-- "blueprints/soc-alert-triage/README.md:usecase"

--8<-- "blueprints/soc-alert-triage/README.md:needs"

--8<-- "blueprints/soc-alert-triage/README.md:files"

--8<-- "blueprints/soc-alert-triage/README.md:run"

[All files in `blueprints/soc-alert-triage`](https://github.com/crewkube/crewkube/tree/main/blueprints/soc-alert-triage)
