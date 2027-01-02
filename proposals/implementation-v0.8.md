# Implementation plan: v0.8

What comes after v0.7.0, the first public release. Two parts: first the patch release **0.7.1**, fixes from CrewKubeOps' first weeks on 0.7.0, then **v0.8**, web applications on agents (WebGateway, [0011](0011-web-gateway.md)) with the features CrewKubeOps asked for. Written 2027-01-01 from the feedback in CrewKubeOps' `AGENTS.md` (items of 2027-01-01) and 0001 §12.

The [development cycle, test levels, and definition of done of v0.1](implementation-v0.1.md) apply unchanged. The release process is [0010](0010-release-process.md).

## Goals and constraints

- 0.7.1 holds fixes only (0012 D2: patch releases stay fixes only): no new field, kind, or route. A behavior that contradicts the docs is a fix; a new behavior waits for v0.8.
- 0.7.1 comes before the announcement if it is ready in time, so CrewKubeOps and the first users start on it.
- The upgrade test runs from v0.7.0 (`make upgrade-test FROM=v0.7.0`), the first release with published images.
- Every fix comes with a test that fails without it.

## Decisions

| # | Decision |
|---|---|
| D1 | Two parts in one plan (user 2027-01-01): 0.7.1 with items 1–3 and 6 of CrewKubeOps' feedback, v0.8 with items 4 and 5 beside WebGateway |
| D2 | O1 as recommended (user 2027-01-01): a candidate's gate-served tools take mocks; without one it gets an empty knowledge and memory (searches find nothing, saves are dropped), and the calls are in `run.toolCalls` |
| D3 | O2 as recommended (user 2027-01-01): the route check counts an option as covered by the two plain `when` forms; an explicit skip case waits for v0.8 if needed |

## Open decisions

None (O1 and O2 became D2 and D3).

## Steps

### 0.7.1

| Step | What | Done when |
|---|---|---|
| 1 | **Evaluations never reach live knowledge or memory** (feedback item 1). `prepare` (`internal/controller/evaluations.go`) accepts mocks for the Agent's gate-served tools, not only `spec.tools`; the candidate (`candidate()`) gets knowledge and memory per O1; the gate records these calls in the run's `toolCalls`. Docs: the evaluation page says what the candidate keeps and what it does not | envtest: a mock for `<knowledge>_search` is accepted; e2e: a case whose Agent has AgentKnowledge answers from the mock, the live records are never read (a record written for the test is not in the answer), and `run.toolCalls.exists(c, c.name == '<knowledge>_search')` is true |
| 2 | **Route steps and `when`** (feedback item 2): per O2 in `internal/controller/flows.go` (the check "option … has no case and there is no default") | envtest: CrewKubeOps' shape (`propose` routes on `classify` and skips `operator` by `when`) is Ready without a default; an option neither covered nor excluded is still refused |
| 3 | **A model call broken mid-answer** (feedback item 3, seen once in about eight runs). Find out whether the model gateway, or the gate's own model passthrough, closes in-flight upstream connections when its configuration changes (a candidate created or deleted in the namespace rewrites the gateway's configuration); if so, finish calls in flight on a change. Whatever the cause, answer CrewKubeOps: a Flow step already retries a failed agent call, `ModelUnavailable` included, with `retries` on the step | A test reproduces the broken call (a long streamed answer while the configuration changes) and passes with the fix; or the cause is shown to be elsewhere and written down here |
| 4 | **Docs** (feedback item 6): under `casesFrom`, a changed ConfigMap takes effect at the Agent's next revision, not at once; step 3's answer on `retries` in the Flows concept, if it is missing there | `zensical build --strict` |
| 5 | **Release 0.7.1** per 0010: CHANGELOG `## 0.7.1`, full `make e2e-parallel`, `make upgrade-test FROM=v0.7.0`, tag, release, published images checked without a login | Release green; CrewKubeOps told through its next session (it reads this plan) |

### v0.8

| Step | What | Done when |
|---|---|---|
| 6 | **The fake model's script** (feedback item 4): `fakemodel` reads an optional script file: entries matched by system prompt and user message, each with tool calls, an answer template that can use the tools' results, and a token probability; without a script it behaves as today. CrewKubeOps can then drop its own copy | Unit tests per entry kind; the guide "Test your agents" shows a script; the released image carries it |
| 7 | **Unsure decisions keep the model's pick** (feedback item 5): an unsure answer keeps the model's choice as `proposed` next to `decision: <whenUnsure>` and `unsure: true` (`decide` in `internal/gate/backpressure.go`); the generated output schema and the docs gain the field | Gate unit test; the decision e2e checks `proposed` |
| 8 | **WebGateway** ([0011](0011-web-gateway.md)): its own plan steps, written once 0011 is accepted, from what CrewKubeOps 0.1 has shown | Per 0011 |

## Results

| Step | Result |
|---|---|
| 1 | Done 2027-01-01. The candidate's knowledge and memory become mocked tools with the gate's own names, descriptions, and schemas (`gate.KnowledgeToolDefinition`, `gate.MemoryToolDefinitions`, shared with the gate); without a mock they answer as an empty store (`gate.EmptyMemoryAnswer`); `spec.knowledge` and `spec.memory` are dropped from the candidate, so it never reaches a store. Envtest (mocks accepted, empty answers, read-only memory has no save tool, the API server accepts the candidate) and e2e (`Memory isolation and Memory hygiene on PostgreSQL`: an evaluation of `reader` answers from the mock, never from the live `faq` record or alice's memory, and both searches are in `run.toolCalls`) |
| 2 | Done 2027-01-01. `excludedOptions` in `internal/controller/flows.go` reads the two `when` forms of D3; unit test over both forms and near misses, envtest of CrewKubeOps' shape (Ready without a default; an option neither covered nor excluded is still `InvalidStep`, checked to fail on the old code). The controller's route check had no test before |
| 3 | Cause not in the gateway's configuration: the gateway reads its file only at start (a change rolls it out), and a rollout lets streamed answers finish (`TestGatewayShutdownFinishesStreamedAnswers`). The two log lines fit a broken connection between the agent's gate and the gateway instead: the gateway's request ended, so its proxy closed the upstream connection ("use of closed network connection"), and the gate read a cut answer ("unexpected EOF"). Likely at the network layer while candidates and their NetworkPolicies come and go (kindnet), not confirmed. Answer to CrewKubeOps: set `retries` on the step; a Flow retries any failed call, `ModelUnavailable` included (Flows concept, corrected: each retry has its own idempotency key) |
| 4 | Done 2027-01-01: `casesFrom` (read at each run, a change starts no run), the candidate's knowledge and memory on the AgentEvaluation page and in the Evaluation concept, the two `when` forms and `retries` on the Flows page |
| 5 | The upgrade test from v0.7.0 found two bugs that 0.7.0 already had. (a) `Ready` turned False with `RollingOut` in every rollout, though the old replica served: `workloadReady` now also reports whether a replica serves, `Ready` follows that, and `WorkloadReady` reports the rollout (user chose this 2027-01-02; waits after a change, in e2e and the docs, use `WorkloadReady`). (b) A call reaching a stopping Pod got `500` "the runner did not answer": the gate takes calls for its 5 s drain delay, the runner stopped at once. The runner now has a `preStop` sleep of 6 s (not in Job mode, where it is a sidecar); 0002 §8 says so. This exposed a race in the PostgreSQL session e2e (the old Pod answered from the old store after `rollout status`): it waits until no Pod terminates. Upgrade test from v0.7.0 green; full e2e 56/56 + 78/79, the miss was that race; StateStore rerun 17/17 |
