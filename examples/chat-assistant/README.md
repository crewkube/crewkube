# Chat assistant

> Placeholder: the code follows once v0.3 is implemented.

**Use case.** A chat assistant for an internal knowledge area, such as IT help, with a simple web UI.

**Shows.**

- A session-enabled interface: history kept by the gate, the runner stays stateless
- Streaming answers to the UI
- Guardrails on input and output (secrets, PII)
- From v0.4: long-term memory per user (`AgentMemory`) and shared facts (`AgentKnowledge`)

**Planned files.** `agent.yaml`, `session-store.yaml` (Redis), `web/` (a minimal chat page and backend that authenticates users and passes the user context), `README.md`.

**Needs.** v0.3; memory and knowledge v0.4.
