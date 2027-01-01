<!--
  Most of this README is copied word for word from the docs, so it can be copied again when they change.
  Each copied part names its source page. Links point to crewkube.com.
-->

# CrewKube

<!-- from docs/index.md (hero_title, hero_lead, hero_badge) -->
**Agentic microservices on Kubernetes.** Build, deploy and operate task-focused AI agents as independent services with typed, versioned interfaces.

[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](https://github.com/crewkube/crewkube/blob/main/LICENSE)
![Status](https://img.shields.io/badge/status-beta-yellow.svg)
![Release](https://img.shields.io/badge/release-v0.7-blue.svg)

**Docs: [crewkube.com](https://crewkube.com/)**

<!-- from docs/index.md, "Why CrewKube" -->
Start with a single agent and evolve into multi-agent applications without unnecessary infrastructure. Integrate agents with your existing microservices, APIs and workflow engines, and keep the freedom to choose your AI models and agent frameworks.

## Why CrewKube

<!-- from docs/index.md, "Why CrewKube" (the cards) -->
- **Callable like any microservice.** Agents speak plain HTTP and JSON. Services, CronJobs, CI pipelines, and workflow engines call them like any other API, with no agent protocol or SDK required.
- **Typed contracts.** Every interface is named and versioned, with input and output schemas, whichever model runs the agent. Callers get data in a predictable structure, not free-form text.
- **Plain Kubernetes.** Each agent is a regular Deployment and Service with its own identity and scaling. No extra runtime layer or sandbox platform to install and operate.
- **Secure by default.** Every agent has its own identity. Callers must be explicitly allowed, and the CrewKube gate holds credentials and mediates declared remote tool calls. Pod-level network controls govern direct reachability.
- **Bring your own model and agent.** **Bring your own model:** Anthropic, OpenAI, Gemini, Azure OpenAI, or any OpenAI-compatible server, including local models. **Bring your own agent:** run an agent built with another framework as a runner image. The caller contract stays the same either way.
- **GitOps-ready.** An agent is a YAML resource. Review it in a pull request, deploy it with GitOps, and roll it back like any Deployment.

How it compares with a hand-built service and with Python agent frameworks: [Why CrewKube?](https://crewkube.com/getting-started/why/)

## A quick look

<!-- from docs/index.md, "A quick look" -->
**Define** (`triage.yaml`):

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: openai
spec:
  type: openai
  credentialRef:              # only the generated model gateway reads the key
    name: openai-key
    key: api-key
---
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: triage
spec:
  instructions: Classify incidents by severity.
  model:
    provider: openai
    name: gpt-4.1-mini
  interfaces:
    - name: classify
      version: v1
      inputSchema:
        type: object
        required: [title]
        properties:
          title:
            type: string
      outputSchema:
        type: object
        required: [severity]
        properties:
          severity:
            enum: [low, high, critical]
      allowedCallers:
        - serviceAccount: incident-api
```

**Deploy:**

```sh
read -rs OPENAI_API_KEY   # paste your key; it stays off the screen and out of the history
kubectl create secret generic openai-key --from-literal=api-key="$OPENAI_API_KEY"
kubectl annotate secret openai-key crewkube.com/usable-by=modelprovider/openai
kubectl create serviceaccount incident-api
kubectl apply -f triage.yaml
kubectl wait agent/triage --for=condition=Ready --timeout=2m
```

**Call:**

```sh
# From your machine, as the allowed caller:
echo '{"title":"Checkout latency above 2s"}' | \
  kubectl crewkube call triage classify/v1 --caller incident-api -f -
# {"severity":"high"}

# From a Pod that runs as incident-api, with its projected token (audience crewkube.com/<namespace>):
curl -X POST http://triage/v1/interfaces/classify/v1 \
  -H "Authorization: Bearer $(cat /var/run/crewkube/token)" \
  -H "Content-Type: application/json" \
  -d '{"title": "Checkout latency above 2s"}'
```

You need a Kubernetes cluster that enforces NetworkPolicies, `kubectl`, and Helm. No database, broker, or gateway.

## Get started

<!-- from docs/getting-started/install.md -->
```sh
helm install crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.7.0 \
  --namespace crewkube-system --create-namespace --wait \
  --set operator.replicas=1 --set flowEngine.replicas=1
```

The chart installs the CRDs, the operator, the flow engine, and an admission webhook. The operator manages the webhook's certificate itself, so you need no cert-manager. The two `--set` flags keep a test cluster small; leave them out in production, where each runs two replicas ([Production checklist](https://crewkube.com/guides/production/)).

The `kubectl crewkube` plugin calls agents from your machine and shows their status. Each [release](https://github.com/crewkube/crewkube/releases) has an archive for Linux and macOS (amd64, arm64) and Windows (amd64), plus `checksums.txt`.

[Getting started](https://crewkube.com/getting-started/) builds a first agent step by step, from a kind cluster to an agent that calls a tool; [Install](https://crewkube.com/getting-started/install/) has the plugin commands for each system.

## How it fits together

<!-- from docs/index.md, "How it fits together" -->
CrewKube packages an agent as a Kubernetes service with a typed contract, caller authorization, and telemetry.

![Agents as microservices: clients reach services and agents through the same API gateway, and an event broker delivers events to agents; each agent is its own service with interfaces, tools, skills, memory, a CrewKube gate, and a runner; an agent calls existing services as tools and other agents as peers; only the model gateway reaches model providers such as OpenAI, Anthropic, Google, and Azure outside the cluster](docs/assets/diagrams/core-architecture.svg)

## Learn more

| | |
|---|---|
| [Getting started](https://crewkube.com/getting-started/) | A first agent, step by step |
| [Guides](https://crewkube.com/guides/production/) | Hosted models, skills, the production checklist, troubleshooting, backup, upgrade |
| [Concepts](https://crewkube.com/concepts/) | How CrewKube works, in reading order, from the Agent to evaluation |
| [Blueprints](https://crewkube.com/blueprints/) | 26 complete agent applications, each with its YAML, a diagram, and an end-to-end test |
| [Reference](https://crewkube.com/reference/) | Every field of every kind, the HTTP API, errors and conditions, the `kubectl crewkube` plugin |
| [Community](https://crewkube.com/community/) | Contributing, the security policy, release notes, the roadmap |

## Where it stands

<!-- from docs/index.md, "Where it stands" -->
CrewKube serves the `crewkube.com/v1beta1` API: releases only add fields and kinds, and nothing changes without a new API version. `v1` follows once teams outside the project have run it in their clusters.

See the [roadmap](https://crewkube.com/community/roadmap/).

## Repository layout

| Path | Contents |
|---|---|
| `api/` | CRD types, the public API |
| `cmd/` | Operator, gate, kubectl plugin |
| `internal/` | Implementation, not importable |
| `charts/crewkube/` | Helm chart |
| `config/` | Kustomize manifests (CRDs, RBAC, samples) |
| `blueprints/` | Ready-to-run agent applications, one per use case, each with an end-to-end test |
| `runners/` | The built-in runner nano and two example custom runners (Pydantic AI, Codex), each published as an image ([runners/README.md](runners/README.md)) |
| `assistants/` | Instructions for AI coding assistants, published at `https://crewkube.com/assistants/crewkube.tar.gz` |
| `docs/` | The crewkube.com site |
| `sdk/python/` | The `crewkube` package on PyPI, a placeholder for now |
| `test/` | The scripted fake model, contract tests, end-to-end tests on kind |

To try CrewKube from a clone, `make demo` creates a kind cluster with the chart, a model, and a sample agent, and `make demo-call` calls it ([CONTRIBUTING.md](https://github.com/crewkube/crewkube/blob/main/CONTRIBUTING.md) lists every make target).

## Contributing

See [CONTRIBUTING.md](https://github.com/crewkube/crewkube/blob/main/CONTRIBUTING.md) for building, testing, and proposing changes, and [SECURITY.md](https://github.com/crewkube/crewkube/blob/main/SECURITY.md) for reporting vulnerabilities. Questions and feedback: the [Community](https://crewkube.com/community/) page.

## License and trademark

<!-- from docs/community/index.md, "License and trademark" -->
CrewKube is licensed under the [Apache License 2.0](https://www.apache.org/licenses/LICENSE-2.0); the [NOTICE](https://github.com/crewkube/crewkube/blob/main/NOTICE) file names the copyright holder, Expava GmbH. CrewKube and the CrewKube logo are trademarks of Expava GmbH: you may name the project to describe your use of it, but not use the name or logo for your own product.
