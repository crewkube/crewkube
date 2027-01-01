# Benchmarks

What CrewKube itself costs: the latency the gate and the built-in runner add to a call, their CPU and memory, and how the operator copes with many agents. The model is a fake that answers at once, so only CrewKube's own cost shows; a real model adds its own time on top.

## How they run

`make bench` builds the images from the working tree and runs `test/bench/` in its own kind cluster, which it deletes at the end:

1. **10 and 100 real agents** on one kind node: each is an Agent with the built-in runner and the fake model. The benchmark measures the time from the apply to Ready, then 200 calls one at a time and 800 calls eight at a time, both to the model directly and through the agents, and reads each container's CPU and memory from metrics-server.
2. **1,000 agents on 5 simulated nodes**: the Pods run on [KWOK](https://kwok.sigs.k8s.io/) nodes, so the operator does all its work (9,000 generated objects) without 1,000 real Pods. The benchmark measures the time to Ready, how long one change takes to reach its Deployment, and the operator's CPU and memory.

The report goes to `/tmp/crewkube-bench.md` (`BENCH_OUT` to change it). The benchmark is rerun on every release candidate and this page updated.

## Results

Run on 2027-01-01 from main before v0.7.0, on an Intel Core i9-11900H laptop (8 CPUs) with WSL 2 (16 GB), Docker 29.10, kind 0.33, with the operator's two replicas at the chart's defaults.

### 10 real agents

All Ready 7 s after the apply; per agent from creation to Ready: p50 4 s, p95 5 s, max 5 s.

| Calls (ms) | n | p50 | p95 | p99 | max |
|---|---|---|---|---|---|
| model directly, 1 at a time | 200 | 1.1 | 1.4 | 1.6 | 1.6 |
| agent, 1 at a time | 200 | 3.5 | 4.7 | 5.3 | 8.0 |
| model directly, 8 at a time | 800 | 2.1 | 5.3 | 7.5 | 11.2 |
| agents, 8 at a time | 800 | 6.9 | 12.2 | 17.5 | 18.8 |

| Container | Pods | CPU p50 / max | Memory p50 / max |
|---|---|---|---|
| crewkube-gate | 10 | 17 m / 59 m | 10 MiB / 11 MiB |
| runner | 10 | 9 m / 28 m | 6 MiB / 7 MiB |
| manager | 2 | 33 m / 33 m | 35 MiB / 35 MiB |

### 100 real agents

All Ready 52 s after the apply; per agent from creation to Ready: p50 45 s, p95 48 s, max 49 s.

| Calls (ms) | n | p50 | p95 | p99 | max |
|---|---|---|---|---|---|
| model directly, 1 at a time | 200 | 1.6 | 2.4 | 3.8 | 10.5 |
| agent, 1 at a time | 200 | 5.9 | 8.4 | 14.0 | 24.8 |
| model directly, 8 at a time | 800 | 2.9 | 7.0 | 11.5 | 14.8 |
| agents, 8 at a time | 800 | 13.0 | 23.8 | 32.8 | 53.4 |

| Container | Pods | CPU p50 / max | Memory p50 / max |
|---|---|---|---|
| crewkube-gate | 100 | 1 m / 25 m | 8 MiB / 11 MiB |
| runner | 100 | 1 m / 24 m | 4 MiB / 8 MiB |
| manager | 2 | 260 m / 260 m | 51 MiB / 51 MiB |

### 1000 agents on 5 simulated nodes

Applied in 13 s; all Ready 382 s after the apply; per agent from creation to Ready: p50 249 s, p95 352 s, max 367 s. One change reconciled in 37.1 s. Generated objects: 9004. Operator restarts: 0; its peak memory, sampled every 15 s: 171 MiB.

| Operator | Pods | CPU p50 / max | Memory p50 / max |
|---|---|---|---|
| idle | 2 | 40 m / 40 m | 49 MiB / 49 MiB |
| 1000 agents | 2 | 541 m / 541 m | 171 MiB / 171 MiB |

## Reading them

- **Latency.** A call through an agent adds about 2.5 ms at p50 over calling the model directly with 10 agents, and about 4 ms with 100 agents on the same node; most of it is the two extra hops (caller to gate, gate to runner, runner back to the gate for the model).
- **Per agent Pod.** The gate and the built-in runner together take about 15 MiB of memory and close to no CPU when idle. The chart requests 50m/64Mi for the gate and 100m/128Mi for the runner, which leaves room for real traffic.
- **The operator.** With 1,000 Agents in one namespace it peaked at 171 MiB (the chart's limit is 512Mi); it reconciles one Agent at a time, so a change to one Agent took 37 s while it was still catching up with the others. Raise `operator.resources.limits.memory` for a few thousand agents.

Your numbers depend on the cluster: rerun `make bench` on hardware like yours before you size a large install ([Contributing](../community/contributing.md) has the toolchain).
