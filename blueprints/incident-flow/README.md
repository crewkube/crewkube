# Incident flow

> Placeholder: the code follows once v0.3 is implemented.

**Use case.** Investigate an incident in fixed steps: collect logs and metrics in parallel, classify, route to the right specialist agent, and publish a report only after a person approves.

**Shows.**

- A `Flow` with parallel steps (`dependsOn`), a `route` step, and an approval step
- Agents from the other blueprints reused as steps (`log-monitoring`, `ticket-triage`)
- The same Flow on the built-in engine and on Argo Workflows

**Planned files.** `agents.yaml`, `flow.yaml`, `flowrun.yaml`, `README.md`.

**Needs.** v0.3.
