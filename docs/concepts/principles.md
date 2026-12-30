# Design principles

*Simple by default. Scalable by design. Secure by construction. Extensible by contract. Kubernetes-native by choice.*

Every design decision in CrewKube is checked against these principles.

<figure markdown="span" id="figure-15-1">
  ![Design principles in four groups: an agent is a service (one agent, one service; contract first; deterministic where you can), trust and safety (nothing open by default; enforced outside the agent; people decide what matters), bounded and reliable (everything has a limit; safe to repeat; fail predictably), and operations (every call is a run; declarative; tested, not assumed)](../assets/diagrams/principles-overview.svg)
  <figcaption>Figure 15.1 · Seventeen principles in four groups</figcaption>
</figure>

## An agent is a service

1. **One agent, one service.** Each agent has its own workload, identity, interfaces, scaling, and lifecycle, and is called like any other service.
2. **Contract first.** Callers see typed, versioned interfaces over plain HTTP and JSON. A change that would break callers needs a new version; the gate validates input and output against the schema.
3. **What, not how.** The Agent declares what it does; the runner decides how it reasons. Runners are replaceable behind the runtime contract without any change for callers.
4. **Deterministic where you can.** Known steps belong in services, tools, and Flows; the model decides only where judgment is needed. Prefer a Flow when you know the steps in advance.

## Trust and safety

5. **Nothing open by default.** Every agent has its own identity; no one can call it, and it can call nothing, until both sides allow it.
6. **Enforced outside the agent.** Authorization, schemas, budgets, guardrails, and credentials live in the [gate](gate.md), never in runner code. Nothing the model writes changes a permission.
7. **No keys in the agent.** Credentials stay in the gate and the [model gateway](models.md#the-model-gateway). The gate is the agent's only way in and out; the model gateway is the only way out of the cluster.
8. **Model output is untrusted.** Output is validated against its schema, guardrails check input, output, and tool results, and tool and peer results are treated as untrusted input.
9. **People decide what matters.** Consequential actions can require approval, on a tool call or as a Flow step.

## Bounded and reliable

10. **Everything has a limit.** Budgets cover the whole call chain, every repetition has a maximum, and calls cannot go in a circle. The largest possible run is known before it starts.
11. **Safe to repeat.** Every call carries an idempotency key; retries and repeated steps must not repeat side effects. Work that changes something comes last, after review or approval.
12. **Fail predictably.** Stable error codes say whether a retry helps; overload is refused early with `Retry-After` instead of slowing everyone down.
13. **State has one owner.** The runner keeps nothing between requests. Sessions, memory, and knowledge are scoped by the gate, never by the model.

## Operations

14. **Every call is a run.** Each call has an ID, a timeline, a trace, and the agent revision that served it, so any answer can be explained afterwards.
15. **Declarative.** Everything is a Kubernetes resource that GitOps can manage; the operator reconciles it and records revisions.
16. **Out of the request path.** The operator configures; it never proxies traffic.

<figure markdown="span" id="figure-15-2">
  ![The operator configures through the Kubernetes API; callers and agents talk directly](../assets/diagrams/operator-out-of-path.svg)
  <figcaption>Figure 15.2 · The operator stays out of the request path</figcaption>
</figure>

17. **Tested, not assumed.** Runners pass contract tests, agents are evaluated against test cases, and portability across models is tested.

## Scope

18. **Kubernetes-native.** CRDs, controllers, ServiceAccounts, NetworkPolicies, and GitOps. No parallel control plane.
19. **Small core.** A handful of resource kinds. A new kind is added only when it has its own owner, lifecycle, or permission boundary.
20. **Start small.** One agent needs no database, broker, or workflow engine. Features come in [tiers](index.md#core-and-optional), and a lower level never needs a higher one.
21. **Standards over inventions.** MCP for tools, OpenTelemetry GenAI conventions for telemetry, CloudEvents for events, plain HTTP for invocation.
22. **Integrate, don't rebuild.** Model gateways, brokers, workflow engines, service meshes, and dashboards stay what the cluster already runs. CrewKube's own views are Grafana dashboards and a read-only local dashboard in the kubectl plugin.
