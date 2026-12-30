# Blueprints

Complete agent applications, one per use case, ready to run and to adapt. Each blueprint holds its YAML (`kubectl apply -k`), any scripts or helper services, and a README with the use case, what you need, the resources, "Run it", "Test it", and "Adapt it"; an end-to-end test applies it as written. The same README is the blueprint's page on [crewkube.com](https://crewkube.com/blueprints/).

Each blueprint has its own namespace and names a ModelProvider called `model`: see [models](models/) for Ollama in the cluster or a hosted provider.

| Blueprint | Use case | Shows |
|---|---|---|
| [hello-agent](hello-agent/) | The smallest agent | One `Agent`, a `ModelProvider`, a sync call |
| [ticket-triage](ticket-triage/) | Route support tickets | Decision interface, small local model |
| [pr-review](pr-review/) | Review pull requests in CI | An agent called from a pipeline, typed findings, a skill |
| [document-extraction](document-extraction/) | Pull fields from invoices or contracts | Typed output schema, async runs, a batch script |
| [customer-support](customer-support/) | Answer questions about orders | An existing service as a tool, user context, an output guardrail, memory per customer, shared knowledge |
| [refund-approval](refund-approval/) | Pay refunds a team lead approved | A tool with approval, approvers apart from the caller, async runs |
| [soc-alert-triage](soc-alert-triage/) | Sort security alerts | Decision interface with confidence, unsure answers to an analyst, secret redaction |
| [k8s-troubleshooting](k8s-troubleshooting/) | Explain why a workload fails | A Kubernetes MCP server as `ToolProvider`, read-only RBAC, typed diagnosis, budget |
| [supervisor](supervisor/) | One agent asks specialist agents | Peer agents as tools, shared budget, no call cycles |
| [external-engines](external-engines/) | Call agents from Argo Workflows or Temporal | Plain HTTP calls with a projected token, retries, idempotency |
| [content-moderation](content-moderation/) | Keep, flag, or remove community posts | Decision interface with confidence, unsure posts to a moderator, PII redaction |
| [lead-qualification](lead-qualification/) | Rate sales leads with CRM data | A CRM's MCP server as `ToolProvider`, decision interface, tool-call budget |
| [contract-review](contract-review/) | Check contracts against the legal playbook | A Skill as playbook (OCI-ready), clauses rated by risk |
| [catalog-enrichment](catalog-enrichment/) | Write product listings from supplier data | Asynchronous batches, backpressure with `429` and `Retry-After`, token budget |
| [translation](translation/) | Translate texts with a fixed glossary | A Skill as glossary, locales in the input schema, a small model, the agent as an MCP tool |
| [hr-assistant](hr-assistant/) | Answer employees' HR questions | User context passed to the HR system, never to the prompt; output guardrail |
| [claim-intake](claim-intake/) | Prepare and route insurance claims | A peer agent with a decision interface, shared budget, PII redaction |
| [meeting-notes](meeting-notes/) | Turn meeting notes into tasks | A task tracker's API as a tool, typed action items |
| [review-analysis](review-analysis/) | Rate the sentiment of product reviews | Decision interface and its metric for dashboards, PII redaction |
| [rubric-grading](rubric-grading/) | Suggest grades and feedback on essays | A Skill as rubric, typed scores, a teacher decides |
| [shipment-exceptions](shipment-exceptions/) | Decide the next step for failed deliveries | Decision interface with examples, idempotent event posts |
| [carrier-tracking](carrier-tracking/) | Check the carrier's tracking before deciding | A tool outside the cluster through the egress gateway, its key only in the gateway, a blueprint built on another |
| [chat-assistant](chat-assistant/) | Chat with an assistant | Sessions, streaming, guardrails |
| [log-monitoring](log-monitoring/) | Explain alerts from Loki and Grafana | Events from Alertmanager, Loki as a tool, decisions |
| [incident-flow](incident-flow/) | Investigate an incident end to end | `Flow`: parallel steps, routing, approval |
| [invoice-approval](invoice-approval/) | Check invoices, approve exceptions | `Flow` with a CEL rule, an approval, and service steps |

Every blueprint runs on a local kind cluster with a model key or a local model server.
