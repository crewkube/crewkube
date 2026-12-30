# Blueprints

A blueprint is a complete agent application for one use case, ready to run and to adapt: the problem, the design, the resources, what happens on a call, and how to change it for your needs. Each one comes with its YAML, scripts, and a README in the repository folder `blueprints/`, and an end-to-end test keeps it working.

For a step-by-step introduction, start with [Getting started](../getting-started/index.md).

<div class="grid cards" markdown>

-   **[Ticket triage](ticket-triage.md)**

    ---

    Route support tickets to the right team with a decision interface and a small local model.

-   **[Pull request review](pr-review.md)**

    ---

    A CI step sends the diff and gets typed findings back; a skill holds the team's review rules.

-   **[Log monitoring](log-monitoring.md)**

    ---

    Explain alerts from Loki and Grafana: events start the agent, which reads the logs and posts a summary.

-   **[Chat assistant](chat-assistant.md)**

    ---

    An IT help chat with sessions, streaming, and guardrails.

</div>

## Run a blueprint

Each blueprint has its own namespace and names a ModelProvider called `model`, which you add once: Ollama in the cluster or a hosted provider (`blueprints/models/`).

```sh
kubectl apply -k blueprints/ticket-triage
kubectl apply -n helpdesk -f blueprints/models/ollama-provider.yaml
kubectl -n helpdesk wait agent/ticket-triage --for=condition=Ready --timeout=2m
sh blueprints/ticket-triage/triage.sh
```

## All blueprints

| Blueprint | Use case | Shows |
|---|---|---|
| [Ticket triage](ticket-triage.md) | Route support tickets | A decision interface, a small local model |
| [Pull request review](pr-review.md) | Review pull requests in CI | Typed findings, a skill, limits |
| [Document extraction](document-extraction.md) | Pull fields from invoices or contracts | Typed output, asynchronous runs |
| [Customer support](customer-support.md) | Answer questions about orders | Existing services as tools, user context, an output guardrail, memory per customer, shared knowledge |
| [Refund approval](refund-approval.md) | Pay refunds a team lead approved | A tool with approval, approvers apart from the caller, asynchronous runs |
| [SOC alert triage](soc-alert-triage.md) | Sort security alerts, send unsure ones to an analyst | A decision interface with confidence, input redaction |
| [Kubernetes troubleshooting](k8s-troubleshooting.md) | Explain why a workload fails | An MCP server as a ToolProvider, read-only tools, a typed diagnosis |
| [Supervisor with specialist agents](supervisor.md) | One agent asks specialists chosen at run time | Peer agents as tools, a shared budget |
| [Content moderation](content-moderation.md) | Keep, flag, or remove community posts; unsure ones go to a moderator | A decision interface with confidence, PII redaction |
| [Lead qualification](lead-qualification.md) | Rate sales leads with what the CRM knows | A CRM's MCP server as a ToolProvider, a decision interface |
| [Contract review](contract-review.md) | Check contracts against the legal team's playbook | A skill as playbook, clauses rated by risk |
| [Product catalog enrichment](catalog-enrichment.md) | Write product listings from raw supplier data | Asynchronous batches, backpressure, a token budget |
| [Translation with a glossary](translation.md) | Translate texts and keep fixed terms | A skill as glossary, locales in the input schema, the agent as an MCP tool |
| [HR policy assistant](hr-assistant.md) | Answer employees' HR questions with their own data | User context passed to the HR system, never to the prompt |
| [Insurance claim intake](claim-intake.md) | Prepare and route claims; a person decides | A peer agent with a decision interface, a shared budget |
| [Meeting notes to action items](meeting-notes.md) | Summarize a meeting and file its tasks | A task tracker's API as a tool, typed action items |
| [Customer review analysis](review-analysis.md) | Rate the sentiment of product reviews | A decision interface and its metric, PII redaction |
| [Rubric grading](rubric-grading.md) | Suggest grades and feedback; the teacher decides | A skill as rubric, typed scores |
| [Shipment exception handling](shipment-exceptions.md) | Decide the next step for failed deliveries | A decision interface with examples |
| [Carrier tracking](carrier-tracking.md) | Check the carrier's tracking before deciding | A tool outside the cluster through the egress gateway, its key only in the gateway |
| [Log monitoring](log-monitoring.md) | Explain alerts from Loki and Grafana | Events, Loki as a tool, decisions |
| [Chat assistant](chat-assistant.md) | Chat with an IT assistant | Sessions, streaming, guardrails |
| [Incident flow](incident-flow.md) | Investigate an incident in fixed steps | A `Flow` with parallel steps, routing, and approval |
| [Invoice checks with approval](invoice-approval.md) | Check invoices, a person approves exceptions | A `Flow` with routing and approval |
| [External workflow engines](external-engines.md) | Call agents from Argo Workflows or Temporal | A workflow step with a projected token, no CrewKube Flow |
