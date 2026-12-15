# Pull request review in CI

> Placeholder: the code follows once v0.1 is implemented.

**Use case.** A CI job sends a diff and gets typed review findings back, which it posts as comments or uses to fail the build.

**Shows.**

- An agent as a plain HTTP service called from a pipeline in the cluster (Tekton, Argo Workflows, or a self-hosted runner)
- The CI ServiceAccount as the only allowed caller
- A typed output: a list of findings with file, line, severity, and message
- A size limit on the input and a time budget per review
- The same agent with a different model, without changing the pipeline

**Planned files.** `agent.yaml`, `pipeline/` (Tekton and GitHub Actions variants), `README.md`.

**Needs.** v0.1.
