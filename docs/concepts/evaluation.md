# Evaluation

Built in · needs nothing more than the chart.
{ .ck-tier }

A schema guarantees the *structure* of an answer; an evaluation measures whether the answer is *right*. An **AgentEvaluation** checks one interface of one agent against a dataset of cases, the way tests check code, and runs again whenever the agent's revision changes, so a model change or a prompt edit shows its regressions before callers see them.

<figure markdown="span" id="figure-14-1">
  ![Evaluation: an AgentEvaluation holds cases and thresholds; a Job calls a candidate, the agent's revision rendered a second time that only the evaluation may call, whose tools are mocked and whose answers an optional judge agent rates; the verdict can gate the rollout of the live agent's new revision](../assets/diagrams/evaluation-overview.svg)
  <figcaption>Figure 14.1 · Cases run against a candidate; the verdict can gate the rollout</figcaption>
</figure>

## What a case checks

Each case is an input and what the answer must satisfy:

| Check | Example |
|---|---|
| A decision | `decision: billing` |
| An output field | a CEL expression such as `output.urgent == true` |
| The tools the agent used | `run.toolCalls.exists(c, c.name == 'lookup_customer')` |
| An expected error | `error: GuardrailViolation` for a prompt injection |
| A judgment | a judge agent rates the answer against a rubric |

Thresholds turn the cases into a verdict: a pass rate, a latency bound, and for decisions, the share of right answers per option.

## How it runs

The live agent is never called. The operator renders the agent's current revision a second time, as a **candidate** that only the evaluation may call and whose tools all point at mocked answers, its knowledge and memory included, so a case never reaches a real system and test calls never mix with production traffic, budgets, or audit lines. A Job calls the candidate once per case, the operator writes the result into the evaluation's status, and the candidate goes away.

```text
$ kubectl get agentevaluations
NAME             AGENT    REVISION   PHASE    PASS RATE   REASON            AGE
triage-quality   triage   5          Failed   0.667       ThresholdNotMet   2m
```

## Where it fits

- **On every revision.** By default, an evaluation runs again when the agent changes.
- **As a rollout gate.** An agent can wait for its evaluations before a new revision serves callers; an [AgentPolicy](policies.md) can require that for every agent of a namespace.
- **In CI.** `kubectl crewkube eval run <evaluation> --wait` runs an evaluation and exits non-zero when it fails.

Fields, judges, thresholds, and gating: [AgentEvaluation](../reference/agentevaluation.md).

[Next: Design principles](principles.md){ .md-button .md-button--primary }
