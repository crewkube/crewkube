# Pydantic AI runner

An example of a custom CrewKube runner: [Pydantic AI](https://ai.pydantic.dev) behind the runtime contract 1.0, in one file. It reaches the agent's tools through the gate's tool route over MCP. It is an example to copy, not a supported CrewKube component (each release publishes it as `ghcr.io/crewkube/runner-pydantic-ai`); [Custom runners](https://crewkube.com/reference/custom-runners/) explains the contract.

```sh
docker build -t registry.example.com/team/pydantic-ai-runner:1.0.0 runners/pydantic-ai
make contract IMAGE=registry.example.com/team/pydantic-ai-runner:1.0.0
```

What it supports: Chat Completions models (`openai-chat`), structured output, tools, sessions (`history`). Not yet: the Anthropic Messages API, streaming, skills, decision confidence.
