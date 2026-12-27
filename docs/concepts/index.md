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

No integration is required. Each one serves one feature; install it only when you use that feature. Without it, everything else keeps working, and an Agent that asks for the feature is not deployed and says what is missing.

| Integration | Needed only for | Without it |
|---|---|---|
| Redis (v0.3), PostgreSQL (v0.4) | [Sessions](memory.md), long-term memory, the durable run store | Calls without sessions; asynchronous runs use Kubernetes objects |
| KEDA with its HTTP add-on | Scale to zero (`OnDemand`, v0.3) | Agents run as Deployments with at least one replica |
| Knative Eventing or Argo Events | Starting agents from events (v0.3) | Call agents over HTTP, or on a schedule with an `AgentTrigger` |
| Argo Workflows | `Flow` with `engine: argo` (v0.3), or calling agents from existing workflows | The built-in flow engine; agents are plain HTTP services for any engine, Temporal included |
| Prometheus and Grafana | Metrics and the ready-made dashboards | `kubectl get` columns and status conditions |
| An OpenTelemetry collector | Traces | No traces; the audit log is written anyway |
| An egress gateway (v0.5) | Tools and skills outside the cluster | In-cluster tools and registries only; hosted models always work through the model gateway |

GitOps tools such as Argo CD or Flux work with CrewKube like with any Kubernetes resource, and none is needed: `kubectl apply` is enough.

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
| [ToolProvider](tools.md#tool-providers) | One connection to an MCP server: its address, an optional credential, and which agents may use it. Agent tools pick one of its tools. |
| [StateStore](memory.md#state-stores) | The Redis or PostgreSQL a namespace uses for sessions, memory, and knowledge. |
| [AgentTrigger](../reference/agenttrigger.md) | Calls an agent interface on a schedule. |
| [AgentEvaluation](../reference/agentevaluation.md) | Checks an agent interface against a dataset of cases with mocked tools, and again on every new revision. |
| [InterfaceContract](interfaces.md#define-an-interface) | An interface's schemas, shared by every agent or service that implements it. |
| AgentProfile | Shared defaults for agents: model, runner, limits, resources. |
| [Interface](interfaces.md) | A named, versioned operation an agent offers to callers. |
| [Tool](tools.md) | An operation an agent may use, bound to one target: a peer agent, an HTTP service, a tool of a ToolProvider, or a local handler. |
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

Every design decision in CrewKube is checked against these principles.

### An agent is a service

1. **One agent, one service.** Each agent has its own workload, identity, interfaces, scaling, and lifecycle, and is called like any other service.
2. **Contract first.** Callers see typed, versioned interfaces over plain HTTP and JSON. A change that would break callers needs a new version; the gate validates input and output against the schema.
3. **What, not how.** The Agent declares what it does; the runner decides how it reasons. Runners are replaceable behind the runtime contract without any change for callers.
4. **Deterministic where you can.** Known steps belong in services, tools, and Flows; the model decides only where judgment is needed. Prefer a Flow when you know the steps in advance.

### Trust and safety

5. **Nothing open by default.** Every agent has its own identity; no one can call it, and it can call nothing, until both sides allow it.
6. **Enforced outside the agent.** Authorization, schemas, budgets, guardrails, and credentials live in the [gate](gate.md), never in runner code. Nothing the model writes changes a permission.
7. **No keys in the agent.** Credentials stay in the gate and the [model gateway](models.md#the-model-gateway). The gate is the agent's only way in and out; the model gateway is the only way out of the cluster.
8. **Model output is untrusted.** Output is validated against its schema, guardrails check input, output, and tool results, and tool and peer results are treated as untrusted input.
9. **People decide what matters.** Consequential actions can require approval, on a tool call or as a Flow step.

### Bounded and reliable

10. **Everything has a limit.** Budgets cover the whole call chain, every repetition has a maximum, and calls cannot go in a circle. The largest possible run is known before it starts.
11. **Safe to repeat.** Every call carries an idempotency key; retries and repeated steps must not repeat side effects. Work that changes something comes last, after review or approval.
12. **Fail predictably.** Stable error codes say whether a retry helps; overload is refused early with `Retry-After` instead of slowing everyone down.
13. **State has one owner.** The runner keeps nothing between requests. Sessions, memory, and knowledge are scoped by the gate, never by the model.

### Operations

14. **Every call is a run.** Each call has an ID, a timeline, a trace, and the agent revision that served it, so any answer can be explained afterwards.
15. **Declarative.** Everything is a Kubernetes resource that GitOps can manage; the operator reconciles it and records revisions.
16. **Out of the request path.** The operator configures; it never proxies traffic.

    <figure markdown="span" id="figure-1-6">
      ![The operator configures through the Kubernetes API; callers and agents talk directly](../assets/diagrams/operator-out-of-path.svg)
      <figcaption>Figure 1.6 · The operator stays out of the request path</figcaption>
    </figure>

17. **Tested, not assumed.** Runners pass contract tests, agents are evaluated against test cases, and portability across models is tested.

### Scope

18. **Kubernetes-native.** CRDs, controllers, ServiceAccounts, NetworkPolicies, and GitOps. No parallel control plane.
19. **Small core.** A handful of resource kinds. A new kind is added only when it has its own owner, lifecycle, or permission boundary.
20. **Start small.** One agent needs no database, broker, or workflow engine. Features come in [levels](#start-small), and a lower level never needs a higher one.
21. **Standards over inventions.** MCP for tools, OpenTelemetry GenAI conventions for telemetry, CloudEvents for events, plain HTTP for invocation.
22. **Integrate, don't rebuild.** Model gateways, brokers, workflow engines, service meshes, and dashboards stay what the cluster already runs. CrewKube's own views are Grafana dashboards and, planned, a read-only local dashboard in the kubectl plugin.

## Reading the diagrams

Every diagram uses the same colours and line styles. Each concept-page diagram has a figure number, so you can refer to it, for example "Figure 3.1", and link to it with `#figure-3-1`.

<figure markdown="span" id="figure-1-7">
  ![Diagram legend: slate for callers, external systems, and Kubernetes objects; blue for agents, runners, and CrewKube resources; teal for the gate and interfaces; violet for models, tools, and state; amber for events, approvals, and highlights; red for blocked; dashed for optional](../assets/diagrams/diagram-legend.svg)
  <figcaption>Figure 1.7 · Diagram legend</figcaption>
</figure>
