# CrewKube

**The Kubernetes-native platform for agentic microservices.**

[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)
![Status](https://img.shields.io/badge/status-beta-yellow.svg)

CrewKube is an open-source, Kubernetes-native platform for defining, deploying, connecting, and governing task-focused AI agents as **agentic microservices**: probabilistic reasoning behind a versioned, typed service interface, next to the deterministic microservices you already run. Teams can start with a single agent and grow into a multi-agent application, with each agent deployed and scaled independently. Kubernetes custom resources define what each agent does, how callers invoke it, and which tools, services, and peer agents it can use. A built-in runner works with any major model provider, and teams that need a different agent library can bring their own runner image without changing their application-facing interfaces. CrewKube is designed to work alongside existing microservices, deterministic tools, and workflow engines, so teams can add agents to applications they already run on Kubernetes.

> **Status: beta (v0.6).** The `crewkube.com/v1beta1` API follows the Kubernetes deprecation policy: no field changes without a new API version. See the [roadmap](#roadmap) for what each version contains and what comes next.

## Why CrewKube

CrewKube packages an agent as a Kubernetes service with a typed contract, caller authorization, and telemetry:

- **Callable like any microservice.** Agents speak plain HTTP and JSON. Your services, CronJobs, CI pipelines, and workflow engines call them like any other API, with no agent protocol or SDK required.
- **Typed contracts.** Every interface is named and versioned, with input and output schemas, whichever model runs the agent. Callers get data in a predictable structure, not free-form text.
- **Plain Kubernetes.** Each agent is a regular Deployment and Service with its own identity and scaling. No extra runtime layer or sandbox platform to install and operate.
- **Secure by default.** Every agent has its own identity. Callers must be explicitly allowed, and the CrewKube gate checks declared remote tools and peers and holds their credentials. Network reachability depends on Pod-level controls and destination authentication.
- **LLM-agnostic.** Use Anthropic, OpenAI, Gemini, Bedrock, or a local model; the caller contract can stay stable when supported models change. Check credentials, structured output, tool use, and quality for the new model. Advanced teams can bring their own runner image through the open runtime contract.
- **GitOps-ready.** An agent is a YAML resource. Review it in a pull request, deploy it with GitOps, and roll it back like any Deployment.

## Quickstart

You need a Kubernetes cluster whose network plugin enforces NetworkPolicies (on kind, the default kindnet does), `kubectl`, and Helm.

```sh
helm install crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.6.0   --namespace crewkube-system --create-namespace --wait
```

Connect a model and deploy an agent. This example uses an OpenAI-compatible model already running in the cluster, such as Ollama or vLLM; for a hosted provider, see [model providers](docs/concepts/models.md).

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: local
spec:
  type: openai-compatible
  url: http://ollama.models:11434/v1
---
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: hello
spec:
  instructions: Answer in one sentence.
  model:
    provider: local
    name: qwen3:0.6b
  callers:
    - serviceAccount: demo-caller
```

```sh
kubectl create serviceaccount demo-caller
kubectl apply -f hello.yaml
kubectl wait agent/hello --for=condition=Ready --timeout=2m
echo '{"prompt":"Say hello"}' | kubectl crewkube call hello ask/v1 --caller demo-caller -f -
```

The `kubectl crewkube` plugin is attached to each [release](https://github.com/crewkube/crewkube/releases); put it on your `PATH`. It requests a short-lived token for the caller ServiceAccount, port-forwards to the agent, and prints the answer. Without it, any Pod running as `demo-caller` can `POST http://hello/v1/interfaces/ask/v1` with a token of audience `crewkube.com/<namespace>`.

To try CrewKube from a clone instead, `make demo` creates a kind cluster with the chart, a model, and this agent (`MODEL=ollama` for a real small model), and `make demo-call` calls it.

## A quick look

> Runs on v0.2 once `log-summary` and the ToolProvider `incident-tools` exist. The API is `v1beta1` and can still change.

```yaml
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: triage
spec:
  instructions: |
    Classify incidents and recommend next steps.
  model:
    provider: anthropic
    name: claude-sonnet-5-5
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
  tools:
    - name: summarizeLogs
      description: Summarize incident log evidence.
      target:
        agent:
          name: log-summary
          interface: summarize
          version: v1
    - name: normalizeSeverity
      description: Map a severity label to our severity scale.
      target:
        toolProvider:             # a ToolProvider: one connection to an MCP server
          name: incident-tools
          tool: normalize-severity
  limits:
    budget:
      maxDuration: 45s
      maxToolCalls: 5
```

```sh
kubectl apply -f triage.yaml
# TOKEN: a ServiceAccount token of an allowed caller, audience crewkube.com/<namespace>
curl -X POST http://triage/v1/interfaces/classify/v1 \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"title": "Checkout latency above 2s"}'
```

From your machine, the `kubectl crewkube` plugin calls as an allowed caller: it requests a short-lived token for the ServiceAccount (you need permission to create tokens for it), port-forwards to one of the agent's Pods, and prints the output. Build it with `make build-plugin` and put `bin/` on your `PATH`:

```sh
echo '{"title": "Checkout latency above 2s"}' | \
  kubectl crewkube call triage classify/v1 --caller incident-api -f -
```

## Core concepts

![CrewKube architecture inside the cluster: each Agent Pod has a CrewKube gate and a runner; the gate calls peer agents, services, MCP servers, optional state stores, and the model gateway, the only way out to model providers; the operator turns CrewKube resources into Kubernetes objects outside the request path](docs/assets/diagrams/architecture.svg)

| Concept | What it is |
|---|---|
| **Agent** | One deployable agent: instructions, model, runner, interfaces, tools, limits, workload. |
| **Application** | Optional grouping of agents with aggregate status. |
| **Skill** | Know-how an agent loads when a task needs it: a description, instructions, and files, inline or as a digest-pinned OCI artifact, checked on apply and shared by the agents that name it. |
| **ToolProvider** | One connection to an existing MCP server; agents use its tools by name. |
| **ModelProvider** | One connection to a model service: type, URL, the Secret key that holds its API key, and which Agents may use it. Keys stay in a generated model gateway per namespace, the only workload that reaches providers outside the cluster. A Secret is usable only if its `crewkube.com/usable-by` annotation names the provider. |
| **Interface** | A named, versioned operation an agent offers to callers. |
| **Tool** | An operation an agent may use, bound to one target: a peer agent, an HTTP service, or a tool of a ToolProvider (an MCP server). |
| **Runner** | The container that runs the agent loop. Built in by default (nano, written in Go); custom runner images are an advanced option. |
| **Runtime contract** | The versioned HTTP contract every runner implements, so the `Agent` API does not depend on one agent library. |
| **CrewKube gate** | A sidecar in every agent Pod that authenticates callers, validates schemas, enforces budgets, records runs, and holds the credentials, whichever runner is used. |
| **Run** | One execution of an interface, with an ID and a revision. Synchronous, or asynchronous with status and cancellation. |
| **Session** | A conversation with an agent: the gate keeps the history of each user's session, so runners stay stateless. |

**Agents decide, flows order.** Tools describe what an agent *may* call. When steps *must* happen in a fixed order, in parallel, or with approval, define a `Flow`. CrewKube runs it with a simple built-in engine, or hands it to Argo Workflows; any other workflow engine can call agent interfaces directly.

## Design principles

1. **Kubernetes-native, not Kubernetes-flavored.** CRDs, controllers, ServiceAccounts, NetworkPolicies, GitOps — no parallel control plane.
2. **Standards over inventions.** MCP for tools, OpenTelemetry GenAI conventions for telemetry, plain HTTP for invocation.
3. **Small core.** A handful of resource kinds. A new kind is added only when it has its own owner, lifecycle, or permission boundary.
4. **Secure by default.** Per-agent identity, caller allowlists, native tools denied unless allowed, restricted Pods.
5. **Out of the request path.** The operator configures; it never proxies traffic. Existing agents can keep serving their last applied configuration while their runtime dependencies are available.

## Roadmap

| Milestone | Goal |
|---|---|
| **v0.1** | Foundation: operator, `Agent` and `Skill`, model providers with a built-in model gateway, built-in runner (nano, written in Go), CrewKube gate, versioned typed interfaces with OpenAPI, decision interfaces, a `kubectl` plugin to call agents, graceful shutdown, OpenTelemetry, Helm chart. Target: first agent in five minutes on a prepared cluster. |
| **v0.2** | Distributed agents: support for existing model gateways, peer calls, MCP tools through tool providers, skills as OCI artifacts, asynchronous runs with cancellation, user context, budgets across the whole call tree, backpressure and rate limiting, guardrails, decision confidence and metrics, revisions, `Application` status, runtime contract tests, Argo Workflows and Temporal examples, Grafana dashboards. |
| **v0.3** | Interoperability and conversation: a runner outside CrewKube passing the contract tests (custom runners supported, with the gate's tool route over MCP for harnesses that need it), sessions (including group sessions and session state) on Redis state stores, and streaming, live run events, tool search for agents with many tools, scheduled agents, shared interface contracts, agent evaluation as a deployment gate, `Flow` with the built-in engine and Argo Workflows, event integrations, verified user tokens, guard agents, agent policies, scale to zero with KEDA. |
| **v0.4** | State and governance: PostgreSQL state stores for sessions and durable runs, runner checkpoints, long-term memory (`AgentMemory`), shared knowledge (`AgentKnowledge`), erasing and exporting one user's data, agent profiles, tool approval, cost budgets, `Job` mode, sandbox runtime classes, evaluation as a rollout gate. |
| **v0.5** | Reaching outside the cluster: egress gateway, tool providers outside the cluster and egress rules in agent policies, A2A agents as tools, A2A and MCP adapters, artifacts by reference, a read-only dashboard, memory and knowledge on Redis 8. |
| **v0.6** *(now)* | The `crewkube.com/v1beta1` API with a compatibility guarantee, runtime contract `1.0`, high availability of the operator and flow engine, security verification, benchmarks with up to 1,000 agents, backup and recovery, a release evaluation on a local and a hosted model. |

Later candidates: event sources for `AgentTrigger`, a shared skill catalog, and reusable agent packages.

## Layout

| Path | Contents |
|---|---|
| `api/` | CRD types — the public API |
| `cmd/` | Operator and reference runtime binaries |
| `internal/` | Implementation |
| `config/` | Kustomize manifests (CRDs, RBAC, samples) |
| `docs/` | Concepts, reference, and the crewkube.com site |
| `blueprints/` | Ready-to-run agent applications, one per use case |
| `assistants/` | Instructions for AI coding assistants (install CrewKube, write agents); published at crewkube.com/assistants/crewkube.tar.gz |
| `sdk/python/` | Python package placeholder for the planned client |
| `test/e2e/` | End-to-end tests on kind |

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for building, testing, and proposing changes, and [SECURITY.md](SECURITY.md) for reporting vulnerabilities. Feedback on the API and your use cases is especially welcome while the API is `v1beta1`.

## License

[Apache License 2.0](LICENSE)
