# Getting started

!!! warning "Not yet installable"
    Crewkube is in its design phase. The examples below show the planned API and are not runnable yet. Installation instructions will appear here with the first release (v0.1).

## What you will need

- A Kubernetes cluster (any conformant distribution, or [kind](https://kind.sigs.k8s.io/) for local testing)
- `kubectl`
- Credentials for a model provider, stored in a Kubernetes Secret
- A runner image for the harness you want to use

## Define an agent

An agent is one YAML resource. It declares what the agent does, which model and harness run it, which interfaces callers can invoke, and which tools it may use.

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
    credentialsRef: { name: model-credentials, key: api-key }
  harness: # (2)!
    adapter: claude-code
    image: registry.example.com/crewkube/claude-triage:0.1.0
  interfaces: # (3)!
    - name: classify
      version: v1
      allowedCallers:
        - serviceAccount: incident-api
  tools: # (4)!
    - name: summarizeLogs
      description: Summarize incident log evidence.
      target:
        agent: { name: log-summary, interface: summarize }
  policy:
    requestTimeoutSeconds: 45
    maxToolCalls: 5
```

1.  The system prompt handed to the harness.
2.  The runner image that executes the agent loop. Any image implementing the [runtime contract](../concepts/harness.md) works.
3.  Operations callers can invoke. Only listed callers are allowed.
4.  Operations the agent may call. Each tool has exactly one target.

## Deploy and call it

```sh
kubectl apply -f triage.yaml
```

Crewkube creates a Deployment, Service, ServiceAccount, and configuration for the agent. Any allowed caller in the cluster can then invoke it over plain HTTP:

```sh
curl -X POST http://triage/v1/interfaces/classify \
  -H "Content-Type: application/json" \
  -d '{"input": {"title": "Checkout latency above 2s"}}'
```

## Next steps

- Learn the building blocks in [Concepts](../concepts/index.md).
- Read the full design in [Proposal 0001](../proposals/0001-architecture.md).
