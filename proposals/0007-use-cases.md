# Use cases

Where CrewKube can act, kept as a reference for the vision, marketing, and new blueprints. Status checked 2026-12-30.

CrewKube fits where an agent should be a **typed service next to existing services**: started by an HTTP call, an event, or a schedule; limited by budgets; checked by schemas and guardrails; with approval for what matters and a run record for the audit. The strongest cases combine several of these.

**Status:** *blueprint* = folder in `blueprints/` with an e2e test and a page on the site (all 26 have one since v0.7); *idea* = only here.

**Shows** names the CrewKube features a use case demonstrates, so marketing can pick a story per feature.

## 1. IT operations and SRE

| Use case | Shows | Status |
|---|---|---|
| Log monitoring: explain alerts from Loki and Grafana | Events, a service as a tool, typed summary | blueprint |
| Incident flow: collect, classify, route, report after approval | `Flow`: parallel, route, approval | blueprint |
| Kubernetes troubleshooting: why does this workload fail | Read-only tools and RBAC, tool budget | blueprint |
| Alert deduplication and routing from Alertmanager | Decision interface, events | idea |
| Postmortem writer from an incident timeline | `Flow` with `evaluate` | idea |
| Capacity and cost review from Prometheus and cloud bills | Scheduled runs, typed recommendations | idea |
| Change risk check before a deployment | Decision interface called from CD | idea |

## 2. Cybersecurity

| Use case | Shows | Status |
|---|---|---|
| SOC alert triage: benign, suspicious, incident | Decision interface, `minConfidence`, `whenUnsure` | blueprint |
| Vulnerability prioritisation from Trivy or Grype results | Typed ranking, services as tools | idea |
| Phishing analysis: classify a mail, extract links and headers | Decision plus typed extraction | idea |
| Threat-intel enrichment of an IP, domain, or hash | `Flow` fan-out over intel services | idea |
| Kubernetes policy review of RBAC and NetworkPolicy changes | Agent called from CI | idea |
| Incident response playbook with containment steps | Tool approval | idea |
| Audit log questions: who changed what, when | Read-only tools, user context | idea |
| Secret and PII leak checks in tickets, chats, or logs | Guardrails, decision interface | idea |

## 3. Software engineering and DevOps

| Use case | Shows | Status |
|---|---|---|
| Pull request review in CI | Agent as a service in a pipeline, typed findings | blueprint |
| CI failure triage: flaky, infrastructure, or code | Decision interface | idea |
| Release notes and changelogs from commits | `Flow` with `evaluate` | idea |
| Dependency upgrade risk assessment | Typed risk rating | idea |
| Test generation per module | Orchestrator-workers (`forEach`) | idea |
| API documentation drift: OpenAPI against docs | Typed diff | idea |
| Issue triage and labelling | Decision interface, events from the issue tracker | idea |

## 4. Customer service

| Use case | Shows | Status |
|---|---|---|
| Ticket triage | Decision interface, small local model | blueprint |
| Customer support about orders | Services as tools, peer agent, user context, approval | blueprint |
| Refund approval: pay only after a team lead approves | Tool approval, async runs | blueprint |
| Reply drafting with review before sending | Writer and reviewer (`evaluate`), approval | idea |
| Sentiment and escalation detection | Decision interface on every message | idea |
| Help-centre answers with sources | `AgentKnowledge` | idea |

## 5. Internal assistants and knowledge

| Use case | Shows | Status |
|---|---|---|
| Chat assistant for IT help | Sessions, streaming, memory, knowledge, guardrails | blueprint |
| HR policy assistant | User context, knowledge, guardrails | blueprint |
| Onboarding assistant with a checklist | Sessions, memory, tools | idea |
| Meeting summaries: decisions, actions, owners | Typed output | blueprint (meeting-notes) |
| Front end for existing enterprise search | Services as tools | idea |

## 6. Documents and data

| Use case | Shows | Status |
|---|---|---|
| Document extraction from invoices or contracts | Typed output, async runs | blueprint |
| Contract review against a clause playbook | Knowledge, approval by a lawyer | blueprint |
| Data quality: explain a failed pipeline check | Events from the data pipeline | idea |
| Text-to-SQL over a read-only database tool | Tool limits, read-only access | idea |
| Data classification: PII and confidentiality labels | Decision interface, guardrails | idea |
| Scheduled reports: collect, summarise, publish | Scheduled `Flow` | idea |

## 7. Business processes

| Use case | Shows | Status |
|---|---|---|
| Invoice checks with approval of exceptions | `Flow` with route and approval, reused agents | blueprint (invoice-approval) |
| Expense report checks against policy | Decision interface, approval | idea |
| Order exception handling | Events, services as tools | idea |
| Procurement request review | Decision interface | idea |
| Lead qualification from CRM events | Decision interface, routing | blueprint |
| Shared mailbox routing | Decision interface, events | idea |

## 8. Compliance, risk, and governance

| Use case | Shows | Status |
|---|---|---|
| Policy compliance check of a change set | Agent called from CI or a workflow | idea |
| KYC and AML case pre-screening; a person decides | Approval, run record for the audit | idea |
| Regulatory change tracking mapped to affected systems | Knowledge, scheduled runs | idea |
| Evidence collection for audits | Scheduled `Flow` | idea |

## 9. Industries

| Industry | Use cases |
|---|---|
| E-commerce | Product descriptions, catalogue enrichment, review moderation |
| Finance and insurance | Transaction categorisation, dispute handling, claims intake |
| Healthcare | Referral letter extraction, appointment triage; strict guardrails and approval |
| Telco and IoT | Network alarm correlation, device log diagnosis |
| Manufacturing | Maintenance ticket triage, sensor anomaly explanation |
| Logistics | Shipment exception handling, customs document extraction |
| Media | Content moderation, tagging and metadata |
| Public sector | Request routing, form extraction, answers from public knowledge |
| Education | Assignment feedback with writer and reviewer |

Blueprints from this table: catalog-enrichment, review-analysis, and content-moderation (e-commerce, media), claim-intake (insurance), shipment-exceptions and carrier-tracking (logistics), rubric-grading (education), translation (product texts, help articles).

## 10. Platform and multi-agent patterns

| Use case | Shows | Status |
|---|---|---|
| Hello agent | One `Agent`, a `ModelProvider`, a call | blueprint |
| Supervisor with specialist agents | Peer agents as tools, shared budget, no call cycles | blueprint |
| Bring your own agent: an existing agent as a service | Custom runner | idea |
| Event-driven pipeline with Knative or Argo Events | CloudEvents to an interface | idea |
| Agents as steps in Argo Workflows or Temporal | Integration with existing engines | blueprint (external-engines) |
| Small local model that never leaves the cluster | vLLM, decision interface, no internet egress | idea |
| One cluster, many teams | Namespaces, `AgentPolicy` | idea |

## Not a fit

Say so openly; it makes the rest more credible.

- Real-time control with millisecond latency: trading, machines, safety systems.
- Fully autonomous actions without approval where a mistake is costly.
- Teams without Kubernetes, notebooks, and local prototypes.
- A ready-made chat product with its own UI.

## Using this list

- **Vision:** the ten areas show that agents as services apply wherever services already run.
- **Marketing:** one story per area, each led by the feature in *Shows*; cybersecurity, SRE, and CI reach the platform teams we target first.
- **Blueprints:** a use case becomes a blueprint (folder, e2e test, site page) when it shows a feature no existing blueprint shows.
