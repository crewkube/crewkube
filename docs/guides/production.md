# Production checklist

What to set before agents serve real traffic. Each section is independent.

!!! info "What you need"

    A cluster with CrewKube installed ([Install](../getting-started/install.md)), and the agents you plan to run.

## The cluster

- **NetworkPolicy enforcement.** Agent Pods reach only what their NetworkPolicies allow; without a network plugin that enforces them (Calico, Cilium, kindnet), that boundary does not exist.
- **High availability.** Install the chart without `--set operator.replicas=1 --set flowEngine.replicas=1`.

The operator and the flow engine run two replicas each, so one can stop, for example in a node drain, without a gap: one replica leads (leader election) and takes over at once, and both serve the admission webhook and the Flow endpoint. A PodDisruptionBudget lets a drain take one at a time. Their replicas, and those of every agent and generated gateway, are spread over the nodes (a soft `topologySpreadConstraints` on `kubernetes.io/hostname`), so one node going away leaves the others serving; on a single node they still all run.

## Sizing

Measured with the benchmark in `test/bench/` (`make bench`) on one kind node, with a fake model so only CrewKube's own cost shows; the [Benchmarks](../reference/benchmarks.md) page has the method, the machine, and all results:

| Measure | Result |
|---|---|
| Latency a call adds over calling the model directly | about 2.5 ms at p50 with 10 agents (one call at a time), about 4 ms with 100 agents |
| Gate per agent Pod | 8–10 MiB memory, about 1m CPU idle |
| Built-in runner per agent Pod | 4–6 MiB memory, about 1m CPU idle |
| Time to Ready | 10 agents in 7 s, 100 agents in 52 s, 1,000 agents in about 6 minutes |
| Operator with 1,000 agents in one namespace | 171 MiB memory at its peak (the chart's limit is 512Mi), 9,000 generated objects |

Raise `operator.resources.limits.memory` for a cluster with a few thousand agents. The operator reconciles one Agent at a time: with 1,000 Agents, a change to one of them took 37 s to apply while the operator was still catching up.

## Limits and scaling

Defaults: 60 seconds per call, 4 calls at once per replica, one replica. A call beyond the concurrency limit gets a fast `503 Overloaded` with `Retry-After`, never a timeout. Set your own:

```yaml
spec:
  limits:                     # the agent's own limits
    concurrency: 8            # calls one replica serves at once
    budget:                   # per call
      maxDuration: 30s        # deadline, then 504 DeadlineExceeded
      maxModelCalls: 5        # then 422 BudgetExceeded
      maxTokens: 20000        # then 422 BudgetExceeded
  workload:
    replicas: 2               # two Pods behind the agent's Service
```

An [AgentPolicy](../concepts/policies.md) sets ceilings for every agent of a namespace.

During a rolling update or a Pod shutdown, running calls finish within the termination grace period. Deployed agents keep serving when the operator is stopped.

## Monitoring

Every call writes one audit line in the gate's log. Metrics, the ready-made Grafana dashboards, and traces need Prometheus and an OpenTelemetry collector: see [Telemetry](../reference/telemetry.md).

## Data

Sessions, memory, knowledge, and durable runs live in the stores you run. See [Back up and restore](backup.md).
