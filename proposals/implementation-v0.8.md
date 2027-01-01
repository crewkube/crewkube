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

## Open decisions

| # | Question | Recommendation |
|---|---|---|
| O1 | Step 1: what does an evaluation's candidate do with a gate-served tool (knowledge `<name>_search`, memory `<name>_search/_save/_forget`) that has no mock? | Mocks accept gate-served tools like any other tool. Without a mock, the candidate gets an empty knowledge and memory: a search answers no records, a save is accepted and dropped. So a case never reads or writes live records (as the docs promise), and every such call is in `run.toolCalls` |
| O2 | Step 2: how does the route check know that a step's `when` skips an option? | Whether any CEL expression excludes an option cannot be decided in general. So the check counts an option as covered when the step's `when` has one of two plain forms over the same decision: `steps.<d>.output.decision != '<option>'` or `!(steps.<d>.output.decision in [...])`; the Flows page shows these forms. An explicit skip case (a case without a target) would be a new field: v0.8 if the two forms are too narrow |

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
