# Crewkube

**Kubernetes-native framework for defining, deploying, and connecting task-focused AI agents.**

[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)
![Status](https://img.shields.io/badge/status-design%20phase-orange.svg)

Crewkube is an open-source, Kubernetes-native framework for defining, deploying, and connecting task-focused AI agents. Teams can start with a single agent and grow into a multi-agent application, with each agent deployed and scaled independently. Kubernetes custom resources define what each agent does, how callers invoke it, and which tools, services, and peer agents it can use. A built-in runner works with any major model provider, and teams that need a different agent library can bring their own runner image without changing their application-facing interfaces. Crewkube is designed to work alongside existing microservices, deterministic tools, and workflow engines, so teams can add agents to applications they already run on Kubernetes.

> **Status: design phase.** There is no runnable code yet. The architecture is being shaped in public in [`proposals/`](proposals/) — this is the best time to influence it.

## Why Crewkube

Most agent frameworks are libraries or platforms of their own: the agent lives inside one process or a special runtime, and integrating, securing, and operating it is left to you. Crewkube makes each agent an ordinary Kubernetes service with a typed contract:

- **Callable like any microservice.** Agents speak plain HTTP and JSON. Your services, CronJobs, CI pipelines, and workflow engines call them like any other API, with no agent protocol or SDK required.
- **Typed contracts.** Every interface is named and versioned, with input and output schemas, whichever model runs the agent. Callers get predictable data, not free-form text.
- **Plain Kubernetes.** Each agent is a regular Deployment and Service with its own identity and scaling. No extra runtime layer or sandbox platform to install and operate.
- **Secure by default.** Every agent has its own identity. Callers must be explicitly allowed, and an agent can only reach the tools and peers it declares. Nothing is open by default.
- **LLM-agnostic.** Use Anthropic, OpenAI, Gemini, Bedrock, or a local model; switching models changes one field, not your callers. Advanced teams can bring their own runner image through the open runtime contract.
- **GitOps-ready.** An agent is a YAML resource. Review it in a pull request, deploy it with GitOps, and roll it back like any Deployment.

## A quick look

> Illustrative only — the API is a draft and not yet implemented.

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: triage
spec:
  instructions: |
    Classify incidents and recommend next steps.
  model:
    provider: anthropic
    name: claude-sonnet-5-5
    credentialsRef: { name: model-credentials, key: api-key }
  interfaces:
    - name: classify
      version: v1
      allowedCallers:
        - serviceAccount: incident-api
  tools:
    - name: summarizeLogs
      description: Summarize incident log evidence.
      target:
        agent: { name: log-summary, interface: summarize }
    - name: normalizeSeverity
      description: Map a severity label to our severity scale.
      target:
        mcp:
          serviceRef: { name: incident-tools, port: http }
          path: /mcp
          tool: normalize-severity
  policy:
    requestTimeoutSeconds: 45
    maxToolCalls: 5
```

```sh
kubectl apply -f triage.yaml
curl -X POST http://triage/v1/interfaces/classify -d '{"input": {...}}'
```

## Core concepts

| Concept | What it is |
|---|---|
| **Agent** | One deployable agent: instructions, model, runner, interfaces, tools, policy, workload. |
| **Application** | Optional grouping of agents with aggregate status. |
| **Interface** | A named, versioned operation an agent offers to callers. |
| **Tool** | An operation an agent may use, bound to one target: a peer agent, an HTTP service, an MCP tool, or a local handler. |
| **Runner** | The container that runs the agent loop. Built in by default (Pydantic AI); custom runner images are an advanced option. |
| **Runtime contract** | The versioned HTTP contract every runner implements, so the `Agent` API does not depend on one agent library. |

**Agents decide, flows order.** Tools describe what an agent *may* call. When steps *must* happen in a fixed order, in parallel, or with approval, define a `Flow`. Crewkube runs it with a simple built-in engine, or hands it to Argo Workflows; any other workflow engine can call agent interfaces directly.

## Design principles

1. **Kubernetes-native, not Kubernetes-flavored.** CRDs, controllers, ServiceAccounts, NetworkPolicies, GitOps — no parallel control plane.
2. **Standards over inventions.** MCP for tools, OpenTelemetry GenAI conventions for telemetry, plain HTTP for invocation.
3. **Small core.** A handful of resource kinds. A new kind is added only when it has its own owner, lifecycle, or permission boundary.
4. **Secure by default.** Per-agent identity, caller allowlists, native tools denied unless allowed, restricted Pods.
5. **Out of the request path.** The operator configures; it never proxies traffic. Agents keep serving if it goes down.

## Roadmap

| Milestone | Goal |
|---|---|
| **Design** *(now)* | Accept the [architecture](proposals/0001-architecture.md) and runtime contract proposals. |
| **v0.1** | Operator, `Agent` CRD, built-in runner (Pydantic AI): a single agent is callable, returns schema-validated output, and uses local tools. |
| **v0.2** | Multi-agent: peer calls, MCP tools, caller authorization, `Flow` with the built-in engine, `Application` status, Helm chart. |
| **v0.3** | Second runner passing the runtime contract tests, opening custom runners; Argo Workflows as a flow engine. |
| **v1beta1** | Stable API with conversion and a compatibility guarantee. |

Later candidates: asynchronous and streaming invocation (`AgentRun`), shared model and runner profiles, an egress proxy for out-of-process policy enforcement, and skills as OCI artifacts. See the [extension roadmap](proposals/0001-architecture.md#9-extension-roadmap).

## Repository layout

| Path | Contents |
|---|---|
| `api/` | CRD types — the public API |
| `cmd/` | Operator and reference runtime binaries |
| `internal/` | Implementation |
| `config/` | Kustomize manifests (CRDs, RBAC, samples) |
| `docs/` | Concepts, reference, and the crewkube.com site |
| `examples/` | End-to-end scenarios |
| `sdk/python/` | Python client, published as [`crewkube` on PyPI](https://pypi.org/project/crewkube/) |
| `test/e2e/` | End-to-end tests on kind |

## Contributing

Crewkube is in its design phase, and design feedback is the most valuable contribution right now:

- **Review a proposal.** Read [`proposals/`](proposals/) and open an issue with questions, objections, or use cases it doesn't cover.
- **Share your use case.** Tell us how you would use agents on Kubernetes — it shapes the API.
- **Bring a runner.** If you maintain an agent library or runtime, help shape the runtime contract so it fits.

Larger changes start as a numbered proposal in `proposals/`.

## License

[Apache License 2.0](LICENSE)
