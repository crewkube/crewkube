# Ticket triage

> Placeholder: the code follows once v0.1 is implemented.

**Use case.** Route incoming support tickets to the right team (billing, technical, account, sales) and flag the unclear ones for a person.

**Shows.**

- A decision interface: `decision.options` with descriptions instead of an output schema
- A small local model (for example Qwen3 4B on vLLM, which returns token probabilities) through a `ModelProvider` of type `openai-compatible`
- From v0.2: `minConfidence` with `whenUnsure`, and per-option metrics in Grafana

**Planned files.** `ollama.yaml` (local model server), `model-provider.yaml`, `agent.yaml`, `tickets.json` (sample tickets), `README.md`.

**Needs.** v0.1; confidence and metrics v0.2.
