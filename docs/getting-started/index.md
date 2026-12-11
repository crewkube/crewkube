# Getting started

!!! warning "Not yet installable"
    CrewKube is in its design phase. The examples below show the planned API and are not runnable yet. Installation instructions will appear here with the first release (v0.1).

## What you will need

- A Kubernetes cluster with working ingress and egress NetworkPolicy enforcement. For local testing, use [kind](https://kind.sigs.k8s.io/) with a network plugin that enforces those policies.
- `kubectl`
- Credentials for a model provider, stored in a Kubernetes Secret named `model-credentials`; the first step below allows the agents on this page to use it

## First synchronous agent (planned for v0.1)

This walkthrough assumes you have an installed v0.1 chart, a namespace where you can create an Agent, a model credential, and permission to create a token for the caller ServiceAccount and port-forward to the agent. Cluster and credential setup are separate from the five-minute deployment target.

In the same namespace, create an ordinary caller ServiceAccount and annotate the existing Secret so the gate can use it for both agents on this page:

```sh
kubectl create serviceaccount demo-caller
kubectl annotate secret model-credentials --overwrite \
  crewkube.com/usable-by=agent/classifier,agent/triage
```

Save this as `classifier.yaml`. The Secret contains the provider key under `api-key`.

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: classifier
spec:
  instructions: Classify this request as billing or support. Return only the category.
  model:
    provider: openai
    name: gpt-5
    credentialsRef:
      name: model-credentials
      key: api-key
  callers:
    - serviceAccount: demo-caller
  workload:
    allowInternetEgress: true
```

The example opts in to Pod-wide HTTPS for the hosted model. An in-cluster model endpoint avoids that opt-in.

```sh
kubectl apply -f classifier.yaml
kubectl wait --for=condition=Ready agent/classifier --timeout=120s
echo '{"prompt":"Please send me a copy of my invoice."}' | \
  kubectl crewkube call classifier ask/v1 --caller demo-caller -f -
```

A successful call returns a JSON object with a string `text`, for example `{"text":"billing"}`. If readiness times out, inspect `kubectl describe agent classifier` for reference or workload conditions, then check the gate and runner container logs. If a call is rejected, check the selected namespace, ServiceAccount allowlist, and token and port-forward permissions.

## Define an agent with a peer tool (planned for v0.2)

The smallest agent needs only instructions, a model, and its allowed callers; see [the smallest agent](../concepts/agent.md#the-smallest-agent). This example shows the planned v0.2 peer-tool path. A first v0.1 agent uses the default interface without a peer target.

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
      inputSchema:
        type: object
        required: [title]
        properties:
          title:
            type: string
      outputSchema:
        type: object
        required: [severity]
        properties:
          severity:
            enum: [low, high, critical]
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

CrewKube creates a Deployment, Service, ServiceAccount, and configuration for the agent. Try it from your machine; the `kubectl crewkube` plugin borrows the identity of an allowed caller (you need permission to create tokens for it):

```sh
echo '{"title": "Checkout latency above 2s"}' | \
  kubectl crewkube call triage classify/v1 --caller incident-api -f -
```

In the cluster, the allowed caller sends its ServiceAccount token, issued for the agent's namespace, and the input as the body:

```yaml title="incident-api Pod (excerpt)"
spec:
  serviceAccountName: incident-api
  containers:
    - name: app
      volumeMounts:
        - name: crewkube-token
          mountPath: /var/run/crewkube
  volumes:
    - name: crewkube-token
      projected:
        sources:
          - serviceAccountToken:
              audience: crewkube.com/default   # crewkube.com/<namespace of the agent>
              path: token
```

```sh
curl -X POST http://triage/v1/interfaces/classify/v1 \
  -H "Authorization: Bearer $(cat /var/run/crewkube/token)" \
  -H "Content-Type: application/json" \
  -d '{"title": "Checkout latency above 2s"}'
```

One token works for every agent in that namespace. Callers that are not on the agent's `allowedCallers` are rejected.

## Next steps

- Learn the building blocks in [Concepts](../concepts/index.md).
