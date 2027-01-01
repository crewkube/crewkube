# Regression-test your agent

A change to an agent's instructions, model, or options can make it worse at its job without any error. An [AgentEvaluation](../reference/agentevaluation.md) catches that: it runs labelled cases against a copy of the agent, never the one your callers use, and passes only when the results meet your thresholds. This guide uses the [ticket triage](../blueprints/ticket-triage.md) blueprint, a decision interface that routes support tickets to a team.

[Test your agents](testing.md) checks what CrewKube does, with a fake model. An evaluation checks what the model does, so it runs against the real one.

## Write the cases

Each case is an input and what the answer must be. For a decision interface that is the expected option; for other interfaces, CEL assertions on the output, or a judge agent ([Cases](../reference/agentevaluation.md#cases)):

```yaml
--8<-- "blueprints/ticket-triage/evaluation.yaml"
```

Apply it after the Agent. It runs when it is created, then again whenever the Agent gets a new revision (`rerun: OnRevision`, the default):

```sh
kubectl apply -n helpdesk -f blueprints/ticket-triage/evaluation.yaml
kubectl -n helpdesk get agentevaluation triage-quality
kubectl -n helpdesk get agentevaluation triage-quality -o jsonpath='{.status.confusion}'
```

For a decision interface, `status.confusion` shows which team each ticket went to instead. A run that does not pass creates a Warning Event on the Agent.

## Check a change before it rolls out

On its own, an evaluation only reports: the new revision serves whatever the result. To hold a change until it passes, add an [AgentPolicy](../reference/agentpolicy.md) that requires evaluations for the agents of the namespace:

```yaml
apiVersion: crewkube.com/v1beta1
kind: AgentPolicy
metadata:
  name: evaluated
  namespace: helpdesk
spec:                       # no agentSelector: every Agent of the namespace
  evaluations:
    required: true
```

A change to the Agent now runs the evaluation on a candidate first, while the previous configuration keeps serving: `status.pendingDigest` names the change, and `Ready` gives the reason `EvaluationPending`, then `EvaluationFailed` if it did not pass. Only a passing change rolls out ([Gating rollouts](../reference/agentevaluation.md#gating-rollouts)).

## Run it in CI

A pipeline that changes the Agent applies the change and waits for the evaluation:

```sh
kubectl apply -k blueprints/ticket-triage
kubectl crewkube eval run triage-quality -n helpdesk --wait
```

`--wait` prints the result and the failed cases and exits `0` when the run passed, `1` when it failed, and `2` when it could not run, so the job fails with it. The same command works as an Argo CD `PostSync` hook.

## Keep it growing

Every ticket the agent routed wrong in production is a case: add it with the team it belongs to, so a fix stays fixed. Raise `thresholds` as the agent gets better; a threshold that is too low passes a regression.

Evaluations call the real model, so each run has a cost: `status.metrics` reports the tokens and, when the ModelProvider has prices, the cost.
