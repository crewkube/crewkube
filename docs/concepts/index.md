# Concepts

CrewKube adds AI agents to applications that already run on Kubernetes as **agentic microservices**: probabilistic reasoning behind a versioned, typed service interface. Each agent is declared as a custom resource, deployed as its own workload, and called like any other service.

<figure markdown="span" id="figure-1-1">
  ![Agents as microservices: clients reach services and agents through the same API gateway, and an event broker delivers events to agents; each agent is its own service with interfaces, tools, skills, memory, a CrewKube gate, and a runner; an agent calls existing services as tools and other agents as peers; only the model gateway reaches model providers such as OpenAI, Anthropic, Google, and Azure outside the cluster](../assets/diagrams/core-architecture.svg)
  <figcaption>Figure 1.1 · An agentic microservice</figcaption>
</figure>

An agent fits into a microservice architecture the way a service does. Each part has a counterpart:

| Microservice architecture | CrewKube |
|---|---|
| A service with its own Deployment, scaling, and identity | An [Agent](agent.md) |
| A versioned API contract | [Interfaces](interfaces.md): named and versioned, each synchronous, an asynchronous run, a session with streaming, an event, or a decision |
| A service mesh sidecar: identity, policy, telemetry | The [CrewKube gate](gate.md), which also knows schemas, budgets, guardrails, and the user |
| Business logic | The [runner](runner.md) and its [model](models.md) |
| Calls to other services | [Tools](tools.md): deterministic operations of services and MCP servers |
| Requests to another team's service | Peer agents: delegation, with a share of the budget and the call chain |
| A database per service | [Sessions and memory](memory.md), scoped by the gate |
| Events from a message broker | CloudEvents posted to an interface; CrewKube has no broker of its own |
| Orchestration and sagas | [Flows](flows.md) |
| An egress gateway for external APIs | The [model gateway](models.md#the-model-gateway) for model traffic |

Inside the cluster, it looks like this:

<figure markdown="span" id="figure-1-2">
  ![CrewKube architecture inside the cluster: each Agent Pod has a CrewKube gate and a runner; the gate calls peer agents, services, MCP servers, optional state stores, and the model gateway, the only way out to model providers; the operator turns CrewKube resources into Kubernetes objects outside the request path](../assets/diagrams/architecture.svg)
  <figcaption>Figure 1.2 · CrewKube target architecture: execution plane and control plane</figcaption>
</figure>

The **operator** watches CrewKube resources and creates the native Kubernetes objects for each agent. It stays out of the request path: callers talk to agents directly, and existing agents can keep serving their last applied configuration while their runtime dependencies are available. In every agent Pod, the **CrewKube gate** receives the calls and enforces policy, and the **runner** does the reasoning.

## Who it is for

CrewKube is for teams that already run services on Kubernetes and want to add agents as governed, typed services next to them. It is not a chat interface, a notebook tool, or an agent library: it runs agents built with one, and it needs a Kubernetes cluster.

## Start small

You can deploy and call one agent without installing a database, message broker, workflow engine, or gateway. Everything else is optional and comes in levels; a lower level never requires a higher one.

<figure markdown="span" id="figure-1-3">
  ![Capability levels: core, distributed applications, optional integrations](../assets/diagrams/capability-levels.svg)
  <figcaption>Figure 1.3 · Capability levels</figcaption>
</figure>

## Building blocks

<figure markdown="span" id="figure-1-4">
  ![Resource model: the Agent with embedded configuration, Skill, Flow, the optional AgentPolicy, AgentMemory, and AgentKnowledge, optional Application, and the generated Kubernetes resources](../assets/diagrams/resource-model.svg)
  <figcaption>Figure 1.4 · Resource model</figcaption>
</figure>

| Concept | What it is |
|---|---|
| [Agent](agent.md) | One deployable agent: instructions, model, runner, interfaces, tools, limits, workload. |
| [Skill](skills.md) | Reusable know-how: a description, instructions, and files that agents load on demand, checked against every agent that uses it. |
| [Flow](flows.md) | Steps that call agents and services in order, in parallel, or after approval. Each run is a `FlowRun`. |
| [ModelProvider](models.md#model-providers) | One connection to a model service: its type, URL, and key. Agents name it; a generated model gateway holds the key. |
| [AgentPolicy](policies.md) | Rules a namespace admin sets for its agents: allowed models, limit ceilings, required guardrails. |
| [AgentMemory](memory.md#long-term-memory) | Long-term memory that agents share, kept per user or per calling service, scoped by the gate. |
| [AgentKnowledge](memory.md#knowledge) | Shared knowledge: curated facts that are the same for every user, read-only for agents. |
| Application | Optional grouping of agents with aggregate status. |
| [Interface](interfaces.md) | A named, versioned operation an agent offers to callers. |
| [Tool](tools.md) | An operation an agent may use, bound to one target: a peer agent, an HTTP service, an MCP tool, or a local handler. |
| [Model](models.md) | A model an agent uses, connected through a `ModelProvider`; keys stay in a generated model gateway. |
| [Runner](runner.md) | The container that runs the agent loop. Built in by default; custom runner images are an advanced option. |
| [Runtime contract](runner.md#runtime-contract) | The versioned HTTP contract every runner implements, so the `Agent` API does not depend on one agent library. |
| [CrewKube gate](gate.md) | A sidecar in every agent Pod, the same for every runner. It serves the agent's external API and mediates the runner's configured remote calls. It enforces identity, schemas, guardrails, budgets, and policies, holds all credentials, and keeps runs, sessions, and memory scoped to their owners. |
| [Run](interfaces.md#runs) | One execution of an interface, with an ID and a revision: synchronous, asynchronous, or triggered by an event. |
| [Session](interfaces.md#sessions) | A conversation with an agent. The gate keeps each user's history in a session store; the runner stays stateless. |
| [Memory](memory.md) | What an agent remembers: within one run, within one session, across sessions in an `AgentMemory`, and the shared knowledge in an `AgentKnowledge`. |

## Agents decide, flows order

Tools describe what an agent *may* call. When steps *must* happen in a fixed order, in parallel, or with approval, define a [Flow](flows.md). CrewKube runs it with a simple built-in engine, or hands it to Argo Workflows.

## Agent engineering

The planned lifecycle includes more than serving calls: define it in YAML, validate schemas and capabilities, evaluate it against test cases, deploy it through GitOps, observe it, and improve it.

<figure markdown="span" id="figure-1-5">
  ![Agent engineering lifecycle: define, validate, evaluate, deploy, observe, improve](../assets/diagrams/engineering-lifecycle.svg)
  <figcaption>Figure 1.5 · Agent engineering lifecycle</figcaption>
</figure>

## Design principles

*Simple by default. Scalable by design. Secure by construction. Extensible by contract. Kubernetes-native by choice.*

1. **Kubernetes-native.** CRDs, controllers, ServiceAccounts, NetworkPolicies, and GitOps. No parallel control plane.
2. **Standards over inventions.** MCP for tools, OpenTelemetry GenAI conventions for telemetry, plain HTTP for invocation.
3. **Small core.** A handful of resource kinds. A new kind is added only when it has its own owner, lifecycle, or permission boundary.
4. **Secure by default.** Per-agent identity, caller allowlists, native tools denied unless allowed, restricted Pods.
5. **Enforced outside the agent.** Authorization, budgets, and credentials live in the CrewKube gate, never in runner code.
6. **Out of the request path.** The operator configures; it never proxies traffic.

    <figure markdown="span" id="figure-1-6">
      ![The operator configures through the Kubernetes API; callers and agents talk directly](../assets/diagrams/operator-out-of-path.svg)
      <figcaption>Figure 1.6 · The operator stays out of the request path</figcaption>
    </figure>

7. **Integrate, don't rebuild.** Model gateways, brokers, workflow engines, service meshes, and dashboards stay what the cluster already runs. CrewKube's own views come as a read-only Headlamp plugin and Grafana dashboards (planned).

## Reading the diagrams

Every diagram uses the same colours and line styles. Each concept-page diagram has a figure number, so you can refer to it, for example "Figure 3.1", and link to it with `#figure-3-1`.

<figure markdown="span" id="figure-1-7">
  ![Diagram legend: slate for callers, external systems, and Kubernetes objects; blue for agents, runners, and CrewKube resources; teal for the gate and interfaces; violet for models, tools, and state; amber for events, approvals, and highlights; red for blocked; dashed for optional](../assets/diagrams/diagram-legend.svg)
  <figcaption>Figure 1.7 · Diagram legend</figcaption>
</figure>
