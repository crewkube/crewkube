# Getting started

!!! warning "Not yet installable"
    CrewKube is in its design phase. The examples below show the planned API and are not runnable yet. Installation instructions will appear here with the first release (v0.1).

## What you will need

- A Kubernetes cluster (any conformant distribution, or [kind](https://kind.sigs.k8s.io/) for local testing)
- `kubectl`
- Credentials for a model provider, stored in a Kubernetes Secret

## Define an agent

The smallest agent needs only instructions, a model, and its allowed callers; see [the smallest agent](../concepts/agent.md#the-smallest-agent). This example shows more of what an agent can declare.

An agent is one YAML resource. It declares what the agent does, which model runs it, which interfaces callers can invoke, and which tools it may use.

```yaml title="triage.yaml"
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: triage
spec:
  instructions: | # (1)!
    Classify incidents and recommend next steps.
  model:
    provider: anthropic
    name: claude-sonnet-5-5
    credentialsRef:
      name: model-credentials
      key: api-key
  interfaces: # (2)!
    - name: classify
      version: v1
      allowedCallers:
        - serviceAccount: incident-api
  tools: # (3)!
    - name: summarizeLogs
      description: Summarize incident log evidence.
      target:
        agent:
          name: log-summary
          interface: summarize
          version: v1
  limits:
    budget:  # (4)!
      maxDuration: 45s
      maxToolCalls: 5
  workload:
    allowInternetEgress: true   # the model is hosted outside the cluster
```

1.  The system prompt. No `runner` section is needed: the built-in [runner](../concepts/runner.md) runs the agent with the model you name.
2.  Operations callers can invoke. Only listed callers are allowed.
3.  Operations the agent may call. Each tool has exactly one target.
4.  Limits for the whole request, including calls the agent makes to other agents.

## Deploy and call it

```sh
kubectl apply -f triage.yaml
```

CrewKube creates a Deployment, Service, ServiceAccount, and configuration for the agent. Any allowed caller in the cluster can then invoke the interface by name and version over plain HTTP:

```sh
curl -X POST http://triage/v1/interfaces/classify/v1 \
  -H "Content-Type: application/json" \
  -d '{"input": {"title": "Checkout latency above 2s"}}'
```

## Next steps

- Learn the building blocks in [Concepts](../concepts/index.md).
