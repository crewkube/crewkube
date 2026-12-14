# Hello agent

> Placeholder: the code follows once v0.1 is implemented.

**Use case.** The first agent in five minutes: answer a question with one model call.

**Shows.** A minimal `Agent` (instructions, model, callers) with the default interface `ask`, a `ModelProvider` with its key, and a call with `kubectl crewkube call`.

**Planned files.**

- `model-provider.yaml`: the `ModelProvider` and its Secret (key from an environment variable, never committed)
- `agent.yaml`: the `Agent`
- `README.md`: install, apply, call, clean up

**Needs.** v0.1.
