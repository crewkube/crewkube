# Examples

!!! info "Planned"
    These examples describe complete use cases in the target design. Each page names the release it needs; ticket triage runs on v0.1. For a runnable walkthrough of v0.1, see [Getting started](../getting-started/index.md).

Each example is one use case from start to end: the problem, the setup, the resources, and what happens on a call.

<div class="grid cards" markdown>

-   **[Ticket triage](ticket-triage.md)**

    ---

    Route support tickets to the right team with a decision interface and a small local model.

    *v0.1*

-   **[Log monitoring](log-monitoring.md)**

    ---

    Explain alerts from Loki and Grafana: events start the agent, which reads the logs and posts a summary.

    *v0.3*

-   **[Chat assistant](chat-assistant.md)**

    ---

    An IT help chat with sessions, streaming, guardrails, and memory per employee.

    *v0.3*

</div>

## Coming later

| Example | Use case | Shows |
|---|---|---|
| Hello agent | The smallest agent | One `Agent`, a `ModelProvider`, a call |
| Document extraction | Pull fields from invoices or contracts | Typed output, asynchronous runs |
| Customer support | Answer questions about orders | Existing services as tools, a peer agent, user context, approval |
| Incident flow | Investigate an incident in fixed steps | A `Flow` with parallel steps, routing, and approval |
| Pull request review | Review pull requests in CI | An agent called from a pipeline, typed findings |
| SOC alert triage | Sort security alerts, send unsure ones to an analyst | A decision interface with confidence, events |
| Kubernetes troubleshooting | Explain why a workload fails | Read-only tools, a typed diagnosis, a tool budget |
| Supervisor with specialist agents | One agent asks specialists chosen at run time | Peer agents as tools, a shared budget |
| Invoice checks with approval | Check invoices, a person approves exceptions | A `Flow` with routing and approval |
