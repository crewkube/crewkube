# Operate

## 12. Limits and scaling

Defaults: 60 seconds per call, 4 calls at once per replica, one replica. A call beyond the concurrency limit gets a fast `503 Overloaded` with `Retry-After`, never a timeout. Set your own:

```yaml title="hello.yaml"
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: hello
spec:
  instructions: You summarize support tickets.
  model:
    provider: hosted
    name: gpt-4.1-mini        # with DeepSeek: deepseek-chat
  skills:
    - name: urgency-rules
  limits:                     # new: the agent's own limits
    concurrency: 8            # new: calls one replica serves at once
    budget:                   # new: per call
      maxDuration: 30s        # new: deadline, then 504 DeadlineExceeded
      maxModelCalls: 5        # new: then 422 BudgetExceeded
      maxTokens: 20000        # new: then 422 BudgetExceeded
  workload:                   # new
    replicas: 2               # new: two Pods behind the agent's Service
  interfaces:
    - name: summarize
      version: v1
      description: Summarize a ticket in one sentence and rate its urgency.
      inputSchema:
        type: object
        required: [subject, body]
        properties:
          subject:
            type: string
          body:
            type: string
      outputSchema:
        type: object
        required: [summary, urgent]
        properties:
          summary:
            type: string
          urgent:
            type: boolean
      allowedCallers:
        - serviceAccount: demo-caller
    - name: route
      version: v1
      description: Choose the team for a ticket.
      inputSchema:
        type: object
        required: [subject, body]
        properties:
          subject:
            type: string
          body:
            type: string
      decision:
        options:
          billing: Invoices, payments, refunds, prices
          technical: Errors, outages, bugs, how the product works
          account: Login, users, permissions
        reason: true
      allowedCallers:
        - serviceAccount: demo-caller
```

```sh
kubectl apply -f hello.yaml
kubectl get pods -l crewkube.com/agent=hello
```

During a rolling update or a Pod shutdown, running calls finish within the termination grace period. Deployed agents keep serving when the operator is stopped.

## When something goes wrong

Start with the Agent's conditions:

```sh
kubectl describe agent hello
```

| Condition | Means |
|---|---|
| `ResolvedRefs` | The spec is valid, and its ModelProvider and Skills exist, are ready, and admit this Agent. |
| `WorkloadReady` | The Deployment has rolled out and all replicas are available. |
| `Ready` | The agent accepts calls. |

`kubectl get agents` shows `Ready` and its reason. An invalid spec is never applied. A new agent waits, with the reason on `ResolvedRefs` and `Ready`, such as `ModelProviderNotFound`, `SkillNotReady`, `InvalidSchema`, or `NoAllowedCallers`. A running agent keeps serving its last valid configuration: `Ready` stays `True` with the reason `LastConfiguration`, and `ResolvedRefs` says what is wrong with the new spec. The [reference](../reference/conditions.md) lists all reasons.

If the agent is ready but calls fail, check the error code and detail in the answer, then the logs of the `crewkube-gate` container. The gate writes one audit line per call: agent, revision, interface, caller, run ID, status, error code, duration, model calls, and the skills loaded, never the input or output.

## Try it from a clone

To try CrewKube without a release, clone the repository and run:

```sh
make demo                # kind cluster, the chart, a fake model, and the sample agent
make demo-call PROMPT='Say hello'
MODEL=ollama make demo   # the same with Qwen3 0.6B on Ollama (downloads about 4 GB)
```

## Clean up

To remove this guide's agent and model, delete their namespaces:

```sh
kubectl delete namespace demo models
```

To keep what the agents store, see [Back up and restore](backup.md); to move to a new version, see [Upgrade](upgrade.md); to remove CrewKube itself, see [Uninstall](uninstall.md).

## Next steps

- Run a complete use case: the [Blueprints](../blueprints/index.md).
- Learn the building blocks in [Concepts](../concepts/index.md).
- See every field of the v0.2 API in the [reference](../reference/index.md).
- See what comes next on the [roadmap](../community/roadmap.md).
