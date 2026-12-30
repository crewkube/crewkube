# Why CrewKube?

Most teams that put an agent into production write a small web service around an agent library: a FastAPI app with an endpoint, a prompt, a model key in an environment variable, and a loop that calls tools. It works for one agent. CrewKube is for when it has to work for many agents, run by several teams, next to the services they already operate on Kubernetes.

<figure markdown="span">
  ![A hand-built service keeps the model key in its environment and implements its own auth, schemas, retries, metrics, and audit next to the agent's logic; an Agent in CrewKube runs the gate, which checks callers, schemas, budgets, and writes the audit, next to a runner with only the agent's logic, no keys, and no internet access; only the namespace's model gateway holds the key](../assets/diagrams/why-crewkube.svg)
  <figcaption>The same agent, hand-built and in CrewKube</figcaption>
</figure>

## Compared with a hand-built service

| | A FastAPI service around an agent library | An Agent in CrewKube |
|---|---|---|
| Contract | Whatever the code returns; schemas only if you add them | Versioned interfaces with JSON Schemas for input and output, checked on every call; a breaking change is refused |
| Who may call it | Your own auth code, or none | Kubernetes ServiceAccounts listed per interface; everyone else gets `403` |
| Model keys | In the Pod's environment, readable by the agent's code | In a generated model gateway; agent Pods never see a key and never reach the internet |
| What it can reach | Anything the Pod's network allows | Only its declared tools, enforced by NetworkPolicies the operator writes |
| Limits | Your own timeouts and retries | Deadlines, token, tool, and model-call budgets across the whole call chain, concurrency limits, fast `503` with `Retry-After` |
| Observability | What you instrument | An audit line per call, OpenTelemetry traces, Prometheus metrics, ready-made dashboards |
| Deployment | A Dockerfile, a Deployment, a Service, and the glue, per agent | One YAML resource; the operator creates the rest and rolls it out on every change |

The code you would write for each of these rows lives once in the CrewKube gate, the sidecar in every agent Pod, so it is the same for every agent and every agent library.

## Compared with Python agent frameworks

Agent frameworks such as LangGraph, Pydantic AI, or the OpenAI Agents SDK decide *how an agent reasons*: its loop, its memory within a run, how it plans. CrewKube does not replace them. It decides *how an agent runs as a service*: who may call it, what it may reach, what it may spend, and which contract it keeps.

- **Without a framework.** The built-in runner covers the common case: instructions, structured output, tools, decisions, skills, sessions. Most agents need nothing more.
- **With a framework.** Package your agent as a runner image that implements the [runtime contract](../concepts/runner.md#runtime-contract), and callers see the same interfaces, limits, and security as with the built-in runner. The repository has runners on Pydantic AI and on a coding agent CLI.

## When not to use it

- You have no Kubernetes cluster, or one agent that a single service serves well.
- You want a chat interface or a notebook: CrewKube serves agents to other software, not to people directly.
- You need an agent that runs code freely on the internet: CrewKube's agents reach only what they declare.

[Get started](index.md){ .md-button .md-button--primary }
