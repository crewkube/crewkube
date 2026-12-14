# Examples

!!! info "Planned"
    These examples describe complete use cases in the target design. Their code follows with the releases named on each page. The YAML is illustrative; the API is a draft.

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
