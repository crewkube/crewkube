# Supervisor with specialist agents

> Placeholder: the code follows once v0.2 is implemented.

**Use case.** One agent answers broad questions by asking specialist agents, chosen by the model at run time: for example billing, shipping, and product agents behind one front agent.

**Shows.**

- Peer agents as tools; each specialist allows only the supervisor as caller
- A budget shared across the whole call tree
- `CallCycle`: specialists cannot call back into the supervisor
- One trace across all agents in the answer
- When to use this instead of a `Flow`

**Planned files.** `supervisor.yaml`, `specialists.yaml`, `README.md`.

**Needs.** v0.2.
