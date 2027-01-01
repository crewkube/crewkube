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

## Core and optional

You can deploy and call one agent with nothing but the chart: no database, message broker, workflow engine, or gateway. Everything else is optional, in three tiers, and a lower tier never needs a higher one. Every concept and reference page says which tier it belongs to.

<figure markdown="span" id="figure-1-3">
  ![Capability levels: core, distributed applications, optional integrations](../assets/diagrams/capability-levels.svg)
  <figcaption>Figure 1.3 · Capability levels</figcaption>
</figure>

| Tier | Needs | What it covers |
|---|---|---|
| **Core** | The chart | [Agent](agent.md), [ModelProvider](models.md), [interfaces](interfaces.md) with decisions, callers, the [gate](gate.md), the built-in [runner](runner.md), the model gateway |
| **Built in** | Nothing more | [Tools](tools.md) and ToolProviders, [Skills](skills.md), guardrails, limits and budgets, asynchronous [runs](runs.md) and schedules, [AgentPolicy and AgentProfile](policies.md), shared interface contracts, [evaluations](evaluation.md), [Flows](flows.md) on the built-in engine, the egress gateway, MCP and A2A for callers, Applications, the local dashboard |
| **Integrations** | One external system each | See the table below |

Each integration serves one feature. Install it only when you use that feature; without it, everything else keeps working, and an Agent that asks for the feature is not deployed and says what is missing.

| Integration | Needed only for | Without it |
|---|---|---|
| Redis or PostgreSQL, as a [StateStore](memory.md#state-stores) | [Sessions](memory.md#sessions), long-term memory, knowledge, the durable run store | Calls without sessions; asynchronous runs are kept as Kubernetes objects |
| S3-compatible storage, as a StateStore | Artifacts: files a run writes | Outputs in the JSON body only |
| KEDA with its HTTP add-on | Scale to zero (`OnDemand`) | Agents run as Deployments with at least one replica |
| Knative Eventing or Argo Events | Starting agents from [events](runs.md#events) | Call agents over HTTP, or on a schedule |
| Argo Workflows | A `Flow` with `engine: argo` | The built-in flow engine; agents are plain HTTP services for any engine, Temporal included |
| Prometheus and Grafana | Metrics and the ready-made dashboards | `kubectl get` columns, status conditions, and the local dashboard |
| An OpenTelemetry collector | Traces | No traces; the audit log is written anyway |
| An OIDC issuer | [Callers outside the cluster](security.md#callers-outside-the-cluster) and verified end users | Callers with ServiceAccount tokens; users asserted by trusted callers |
| A custom runner image | Another agent library or a coding agent behind the same contract | The built-in runner |

GitOps tools such as Argo CD or Flux work with CrewKube like with any Kubernetes resource, and none is needed: `kubectl apply` is enough.

## Building blocks

<figure markdown="span" id="figure-1-4">
  ![Resource model: the Agent with embedded configuration, Skill, Flow, the optional AgentPolicy, AgentMemory, and AgentKnowledge, optional Application, and the generated Kubernetes resources](../assets/diagrams/resource-model.svg)
  <figcaption>Figure 1.4 · Resource model</figcaption>
</figure>

The only kind every application needs is the Agent, and almost every Agent names a ModelProvider. Each other kind comes with one feature: create it when you use that feature, and not before.

| Kind | Tier | What it is | You need it when |
|---|---|---|---|
| [Agent](agent.md) | Core | One deployable agent: instructions, model, interfaces, tools, limits, workload. | Always: it is the agent. |
| [ModelProvider](models.md#model-providers) | Core | One connection to a model service: its type, URL, and key. Agents name it; a generated model gateway holds the key. | Almost always: an Agent names one for its model. |
| [Skill](skills.md) | Built in | Reusable know-how: a description, instructions, and files that agents load on demand. | Several agents share know-how, or it is too long for the instructions. |
| [ToolProvider](tools.md#tool-providers) | Built in | One connection to an MCP server or A2A agent, and which agents may use it. | An agent uses an MCP server or a remote A2A agent. |
| [InterfaceContract](interfaces.md#define-an-interface) | Built in | An interface's schemas, shared by every agent or service that implements it. | Several agents or services implement the same interface. |
| [AgentPolicy](policies.md) | Built in | Rules a namespace admin sets for its agents: allowed models, limit ceilings, required guardrails. | A namespace admin sets rules for the agents of others. |
| [AgentProfile](policies.md#profiles) | Built in | Shared defaults for agents: model, runner, limits, resources. | Many agents share the same model, runner, or limits. |
| [AgentTrigger](runs.md#schedules) | Built in | Calls an agent interface on a schedule. | An agent runs on a schedule. |
| [AgentEvaluation](evaluation.md) | Built in | Checks an interface against a dataset of cases with mocked tools, and again on every new revision. | An interface is checked before each new revision rolls out. |
| [Flow and FlowRun](flows.md) | Built in | Steps that call agents and services in order, in parallel, or after approval. | Fixed steps call agents and services, or a person approves. |
| Application | Built in | An optional grouping of agents with aggregate status. | You want one status for a group of agents. |
| AgentRun | Built in | A stored asynchronous run. | Never written by you: the gate keeps asynchronous runs in it. |
| [StateStore](memory.md#state-stores) | Integration | The Redis, PostgreSQL, or S3 storage a namespace uses for sessions, memory, knowledge, runs, and artifacts. | Sessions, long-term memory, knowledge, a durable run store, or artifacts. |
| [AgentMemory](memory.md#long-term-memory) | Integration | Long-term memory, kept per user or per calling service, scoped by the gate. | An agent remembers a user or caller across conversations. |
| [AgentKnowledge](memory.md#knowledge) | Integration | Curated facts that are the same for every user, read-only for agents. | Agents search facts that editors keep. |

## Reading order

The concept pages build on each other. Read [Agent](agent.md) first; then the parts an agent is made of ([Models](models.md), [Interfaces](interfaces.md), [Tools](tools.md), [Skills](skills.md)); then how a call runs ([Gate](gate.md), [Runner](runner.md), [Security](security.md)); then what a team adds around its agents ([Policies and profiles](policies.md), [Runs and events](runs.md), [State and memory](memory.md), [Flows](flows.md), [Evaluation](evaluation.md)). The [design principles](principles.md) explain why it works this way.

Tools describe what an agent *may* call. When steps *must* happen in a fixed order, in parallel, or with approval, use a [Flow](flows.md).

## Agent engineering

An agent's lifecycle is more than serving calls: define it in YAML, validate schemas and capabilities, evaluate it against test cases, deploy it through GitOps, observe it, and improve it.

<figure markdown="span" id="figure-1-5">
  ![Agent engineering lifecycle: define, validate, evaluate, deploy, observe, improve](../assets/diagrams/engineering-lifecycle.svg)
  <figcaption>Figure 1.5 · Agent engineering lifecycle</figcaption>
</figure>

## Reading the diagrams

Every diagram uses the same colours and line styles. Each concept-page diagram has a figure number, so you can refer to it, for example "Figure 4.1", and link to it with `#figure-4-1`.

<figure markdown="span" id="figure-1-6">
  ![Diagram legend: slate for callers, external systems, and Kubernetes objects; blue for agents, runners, and CrewKube resources; teal for the gate and interfaces; violet for models, tools, and state; amber for events, approvals, and highlights; red for blocked; dashed for optional](../assets/diagrams/diagram-legend.svg)
  <figcaption>Figure 1.6 · Diagram legend</figcaption>
</figure>

[Next: Agent](agent.md){ .md-button .md-button--primary }
