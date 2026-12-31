# Codex runner

An example of a custom CrewKube runner for a coding agent: OpenAI's [Codex CLI](https://github.com/openai/codex) (`codex exec`, Apache-2.0) behind the runtime contract 1.0. A Go wrapper starts Codex once per execution in a fresh directory under `/workspace`. Codex speaks the Responses API to the gate's model route and reaches the agent's tools over the gate's tool route over MCP. It is an example to copy, not a supported CrewKube component (each release publishes it as `ghcr.io/crewkube/runner-codex`, with the CLI's LICENSE and NOTICE in `/usr/share/doc/codex`); [Custom runners](https://crewkube.com/reference/custom-runners/#coding-agents) explains the setup.

```sh
docker build -f runners/codex/Dockerfile -t registry.example.com/team/codex-runner:1.0.0 .   # from the repository root
make contract IMAGE=registry.example.com/team/codex-runner:1.0.0
```

The Dockerfile pins the Codex release by version and checksum (`CODEX_VERSION`, `CODEX_SHA256_AMD64`, `CODEX_SHA256_ARM64`). Run the Agent in `Job` mode, on a sandboxing RuntimeClass where the cluster has one, with about 1 GiB of memory for the runner.

What it supports: OpenAI-compatible providers that serve the Responses API (`openai-responses`), structured output (`--output-schema`), tools over MCP, model settings. Not supported: sessions, streaming, skills, checkpoints, artifacts.
