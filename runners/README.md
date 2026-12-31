# Runners

A runner runs an agent's model loop behind the [runtime contract](https://crewkube.com/reference/custom-runners/). Each release publishes three runner images, each signed, with an SBOM, scanned, and contract-tested:

| Folder | Image | What it is |
|---|---|---|
| [`nano/`](nano/) | `ghcr.io/crewkube/runner-nano` | The built-in runner, CrewKube's default: one static Go binary, its code in `internal/runner`. Covered by the [security policy](../SECURITY.md). |
| [`pydantic-ai/`](pydantic-ai/) | `ghcr.io/crewkube/runner-pydantic-ai` | An example custom runner in Python on Pydantic AI. |
| [`codex/`](codex/) | `ghcr.io/crewkube/runner-codex` | An example custom runner for a coding agent: OpenAI's Codex CLI behind a Go wrapper. |

The two examples are meant to be copied and adapted. Their images are published with each release so you can try them as they are, but they are not CrewKube components: the security policy's promise to fix vulnerabilities does not cover them.

```sh
make docker-build IMAGES="runner-nano=./runners/nano"   # nano
make docker-build-examples                              # the two examples
make contract IMAGE=ghcr.io/crewkube/runner-codex:dev   # the contract tests against one image
```
