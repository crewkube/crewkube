# Changelog

All notable changes to CrewKube, starting with its first public release. Each release lists what was added, changed, fixed, and removed; see [API versioning](https://crewkube.com/reference/versioning/) for what each version number promises. The release workflow takes a release's notes from its section here.

## Unreleased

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
