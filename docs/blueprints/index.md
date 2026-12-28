# Blueprints

A blueprint is a complete agent application for one use case, ready to run and to adapt: the problem, the design, the resources, what happens on a call, and how to change it for your needs. The blueprints that run on the current release come with their YAML, scripts, and a README in the repository folder `blueprints/`, and an end-to-end test keeps them working.

For a step-by-step introduction, start with [Getting started](../getting-started/index.md).

<div class="grid cards" markdown>

-   **[Ticket triage](ticket-triage.md)**

    ---

    Route support tickets to the right team with a decision interface and a small local model.

    *Runs on v0.1*

-   **[Pull request review](pr-review.md)**

    ---

    A CI step sends the diff and gets typed findings back; a skill holds the team's review rules.

    *Runs on v0.1*

-   **[Log monitoring](log-monitoring.md)**

    ---

    Explain alerts from Loki and Grafana: events start the agent, which reads the logs and posts a summary.

    *Runs on v0.3*

-   **[Chat assistant](chat-assistant.md)**

    ---

    An IT help chat with sessions, streaming, and guardrails; memory per employee from v0.4.

    *Runs on v0.3*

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

| Blueprint | Use case | Shows | Needs |
|---|---|---|---|
| Hello agent | The smallest agent | One `Agent`, a `ModelProvider`, a call | v0.1, runnable |
| [Ticket triage](ticket-triage.md) | Route support tickets | A decision interface, a small local model | v0.1, runnable |
| [Pull request review](pr-review.md) | Review pull requests in CI | Typed findings, a skill, limits | v0.1, runnable |
| Document extraction | Pull fields from invoices or contracts | Typed output, asynchronous runs | v0.2, runnable (`blueprints/document-extraction`) |
| Customer support | Answer questions about orders | Existing services as tools, user context, an output guardrail, memory per customer, shared knowledge | v0.4, runnable (`blueprints/customer-support`) |
| Refund approval | Pay refunds a team lead approved | A tool with approval, approvers apart from the caller, asynchronous runs | v0.4, runnable (`blueprints/refund-approval`) |
| SOC alert triage | Sort security alerts, send unsure ones to an analyst | A decision interface with confidence, input redaction; events later | v0.2, runnable (`blueprints/soc-alert-triage`); events v0.3 |
| Kubernetes troubleshooting | Explain why a workload fails | An MCP server as a ToolProvider, read-only tools, a typed diagnosis | v0.2, runnable (`blueprints/k8s-troubleshooting`) |
| Supervisor with specialist agents | One agent asks specialists chosen at run time | Peer agents as tools, a shared budget | v0.2, runnable (`blueprints/supervisor`) |
| Content moderation | Keep, flag, or remove community posts; unsure ones go to a moderator | A decision interface with confidence, PII redaction | v0.2, runnable (`blueprints/content-moderation`) |
| Lead qualification | Rate sales leads with what the CRM knows | A CRM's MCP server as a ToolProvider, a decision interface | v0.2, runnable (`blueprints/lead-qualification`) |
| Contract review | Check contracts against the legal team's playbook | A skill as playbook, clauses rated by risk | v0.1, runnable (`blueprints/contract-review`) |
| Product catalog enrichment | Write product listings from raw supplier data | Asynchronous batches, backpressure, a token budget | v0.2, runnable (`blueprints/catalog-enrichment`) |
| Translation with a glossary | Translate texts and keep fixed terms | A skill as glossary, locales in the input schema, the agent as an MCP tool | v0.1, runnable (`blueprints/translation`) |
| HR policy assistant | Answer employees' HR questions with their own data | User context passed to the HR system, never to the prompt | v0.2, runnable (`blueprints/hr-assistant`) |
| Insurance claim intake | Prepare and route claims; a person decides | A peer agent with a decision interface, a shared budget | v0.2, runnable (`blueprints/claim-intake`) |
| Meeting notes to action items | Summarize a meeting and file its tasks | A task tracker's API as a tool, typed action items | v0.2, runnable (`blueprints/meeting-notes`) |
| Customer review analysis | Rate the sentiment of product reviews | A decision interface and its metric, PII redaction | v0.2, runnable (`blueprints/review-analysis`) |
| Rubric grading | Suggest grades and feedback; the teacher decides | A skill as rubric, typed scores | v0.1, runnable (`blueprints/rubric-grading`) |
| Shipment exception handling | Decide the next step for failed deliveries | A decision interface with examples | v0.1, runnable (`blueprints/shipment-exceptions`) |
| Carrier tracking | Check the carrier's tracking before deciding | A tool outside the cluster through the egress gateway, its key only in the gateway | v0.5, runnable (`blueprints/carrier-tracking`) |
| [Log monitoring](log-monitoring.md) | Explain alerts from Loki and Grafana | Events, Loki as a tool, decisions | v0.3, runnable (`blueprints/log-monitoring`) |
| [Chat assistant](chat-assistant.md) | Chat with an IT assistant | Sessions, streaming, guardrails | v0.3, runnable (`blueprints/chat-assistant`); long-term memory: see Customer support |
| Incident flow | Investigate an incident in fixed steps | A `Flow` with parallel steps, routing, and approval | v0.3, runnable (`blueprints/incident-flow`) |
| Invoice checks with approval | Check invoices, a person approves exceptions | A `Flow` with routing and approval | v0.3, runnable (`blueprints/invoice-approval`) |
