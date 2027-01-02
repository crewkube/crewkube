# Changelog

All notable changes to CrewKube, starting with its first public release. Each release lists what was added, changed, fixed, and removed; see [API versioning](https://crewkube.com/reference/versioning/) for what each version number promises. The release workflow takes a release's notes from its section here.

## 0.7.1

Fixes from the first weeks on 0.7.0. Nothing to change before upgrading; if a script waits for an Agent's `Ready` after changing it, wait for `WorkloadReady` instead (see below).

### Fixed

- An AgentEvaluation's candidate never reads or writes live knowledge or memory: its knowledge and memory tools take mocks like any other tool, answer as an empty store without one, and appear in `run.toolCalls`. Before, a mock for such a tool ended the run in `Error`, and the candidate searched the live records.
- A Flow's `route` step needs no case for an option its `when` skips, in the forms `steps.<step>.output.decision != '<option>'` and `!(steps.<step>.output.decision in [...])`. Before, the Flow was not Ready without a `default` that was never called.
- An Agent stays `Ready` during a rollout while a replica serves calls. Before, every change and every upgrade turned `Ready` False with `RollingOut` for a few seconds, while calls kept succeeding. `WorkloadReady` still reports `RollingOut` until the new revision has rolled out: wait for it after a change.
- A call that reached an agent Pod while it stopped, in a rollout, an upgrade, or a node drain, could fail with `500` "the runner did not answer": the runner stopped at once while the gate still took calls for its 5 s drain delay. The runner now gets `SIGTERM` 6 seconds later (a `preStop` sleep); every agent Pod rolls once.
- The Temporal blueprint updates grpc-gateway (HTTP method override, critical) and x/net; `make vulncheck` now scans its module.

### Changed

- Docs: an evaluation's candidate and what it keeps, when a changed `casesFrom` ConfigMap counts, and Flow `retries` (each retry has its own idempotency key).

## 0.7.0

The first public release: the `crewkube.com/v1beta1` API, runtime contract 1.0.

### Added

- Kinds: Agent, ModelProvider, Skill, ToolProvider, InterfaceContract, AgentPolicy, AgentProfile, AgentRun, AgentTrigger, Flow and FlowRun, AgentEvaluation, Application, StateStore, AgentMemory, AgentKnowledge.
- The CrewKube gate in every agent Pod: caller authorization, input and output schemas, guardrails, budgets across call chains, sessions, runs, MCP and A2A adapters; a model gateway and an egress gateway per namespace.
- The built-in runner nano (image `runner-nano`), and the runtime contract for custom runners, with two example runner images, `runner-pydantic-ai` and `runner-codex` (examples, not covered by the security policy's fix promise).
- The test fakes as images, `fakemodel` (a scripted model server) and `fakemcp` (an MCP server), to test agents against a released CrewKube without a real model ([Test your agents](https://crewkube.com/guides/testing/)).
- FlowRun steps name the agent runs they started (`status.steps[].runs`), the Flow endpoint relays their timelines and artifacts (`…/runs/<run>/steps/<step>/events` and `…/artifacts/<name>`), and a run's answer carries each succeeded step's output while the run goes on.
- Each release's notes carry its evaluation results on a hosted and a local model; [Benchmarks](https://crewkube.com/reference/benchmarks/) shows what the gate and runner add, measured with `make bench`.
- The `kubectl crewkube` plugin with a local dashboard; the Helm chart; signed images with SBOMs.
- 26 blueprints, each with an end-to-end test.
