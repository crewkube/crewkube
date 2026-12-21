# Getting started

This guide installs CrewKube v0.1, connects a model, deploys an agent, and calls it. It then gives the agent a typed interface, a decision interface, and a skill, and calls it from a Pod in the cluster.

Everything on this page works in v0.1. Features of later versions are described in [Concepts](../concepts/index.md) and the [roadmap](../community/roadmap.md).

## What you need

- A Kubernetes cluster whose network plugin enforces NetworkPolicies. On [kind](https://kind.sigs.k8s.io/), the default network plugin kindnet does.
- `kubectl` and [Helm](https://helm.sh/).
- A model: either a small model in the cluster (this guide runs one with Ollama) or a key for OpenAI, Anthropic, Gemini, or Azure OpenAI.

On a prepared cluster, installing the chart, applying an agent, and the first call take well under five minutes. On kind with an in-cluster model, they take about 30 seconds. Pulling the model is extra.

## 1. Install CrewKube

```sh
helm install crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.1.0 \
  --namespace crewkube-system --create-namespace --wait
```

The chart installs the operator, the CRDs `Agent`, `ModelProvider`, and `Skill`, and an admission webhook. The operator manages the webhook's certificate itself, so you do not need cert-manager.

## 2. Install the kubectl plugin

Each [release](https://github.com/crewkube/crewkube/releases) has an archive of the `kubectl crewkube` plugin for Linux, macOS, and Windows, plus `checksums.txt`. For example, on Linux amd64:

```sh
curl -sSfLO https://github.com/crewkube/crewkube/releases/download/v0.1.0/kubectl-crewkube_0.1.0_linux_amd64.tar.gz
tar -xzf kubectl-crewkube_0.1.0_linux_amd64.tar.gz kubectl-crewkube
sudo mv kubectl-crewkube /usr/local/bin/
kubectl crewkube -h
```

The plugin is optional. It calls an agent from your machine: it creates a short-lived token for an allowed caller's ServiceAccount, port-forwards to the agent, and prints the answer. You need permission to create tokens for that ServiceAccount and to port-forward to Pods.

## 3. Create a namespace

```sh
kubectl create namespace demo
kubectl config set-context --current --namespace demo
```

## 4. Connect a model

An Agent never holds a model endpoint or key. It names a **ModelProvider** in its namespace. Pick one of the two options.

=== "Model in the cluster"

    Run Ollama with Qwen3 0.6B, a small model that also works on a laptop. Save this as `ollama.yaml`:

    ```yaml title="ollama.yaml"
    apiVersion: v1
    kind: Namespace
    metadata:
      name: models
    ---
    apiVersion: apps/v1
    kind: Deployment
    metadata:
      name: ollama
      namespace: models
    spec:
      selector:
        matchLabels:
          app: ollama
      template:
        metadata:
          labels:
            app: ollama
        spec:
          containers:
            - name: ollama
              image: ollama/ollama:0.40.22
              ports:
                - containerPort: 11434
              resources:
                requests:
                  cpu: 500m
                  memory: 1Gi
                limits:
                  memory: 3Gi
    ---
    apiVersion: v1
    kind: Service
    metadata:
      name: ollama
      namespace: models
    spec:
      selector:
        app: ollama
      ports:
        - port: 11434
    ```

    ```sh
    kubectl apply -f ollama.yaml
    kubectl -n models rollout status deployment/ollama --timeout=10m
    kubectl -n models exec deployment/ollama -- ollama pull qwen3:0.6b
    ```

    Then create the ModelProvider. The gate calls an in-cluster model without a key directly:

    ```yaml title="provider.yaml"
    apiVersion: crewkube.com/v1alpha1
    kind: ModelProvider
    metadata:
      name: local
    spec:
      type: openai-compatible
      url: http://ollama.models:11434/v1
    ```

    Any server with an OpenAI-compatible API works the same way, such as vLLM.

=== "Hosted provider"

    Store the key in a Secret and allow the ModelProvider to use it. Without the `crewkube.com/usable-by` annotation, the provider is not ready (`SecretNotUsable`).

    ```sh
    kubectl create secret generic openai-key --from-literal=api-key="$OPENAI_API_KEY"
    kubectl annotate secret openai-key crewkube.com/usable-by=modelprovider/local
    ```

    ```yaml title="provider.yaml"
    apiVersion: crewkube.com/v1alpha1
    kind: ModelProvider
    metadata:
      name: local   # the name the Agents below use
    spec:
      type: openai
      credentialRef:
        name: openai-key
        key: api-key
    ```

    CrewKube now runs a small **model gateway** in the namespace. Only the gateway reads the key and reaches the internet; agent Pods never see the key and never leave the cluster. See [Models](../concepts/models.md).

    | `type` | `url` |
    |---|---|
    | `openai` | Optional, default `https://api.openai.com/v1` |
    | `anthropic` | Optional, default `https://api.anthropic.com`; the built-in runner speaks the Anthropic Messages API |
    | `gemini` | Optional, default Gemini's OpenAI-compatible endpoint |
    | `azure-openai` | Required: your resource's endpoint |
    | `openai-compatible` | Required: any OpenAI-compatible server, in the cluster or outside |

    Use the provider's model names in the Agents below, for example `gpt-5` instead of `qwen3:0.6b`.

```sh
kubectl apply -f provider.yaml
kubectl wait modelprovider/local --for=condition=Ready --timeout=2m
```

## 5. Deploy your first agent

Create the ServiceAccount that may call the agent:

```sh
kubectl create serviceaccount demo-caller
```

The smallest agent needs instructions, a model, and its allowed callers:

```yaml title="hello.yaml"
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: hello
spec:
  instructions: Answer in one sentence.
  model:
    provider: local
    name: qwen3:0.6b
  callers:
    - serviceAccount: demo-caller
```

```sh
kubectl apply -f hello.yaml
kubectl wait agent/hello --for=condition=Ready --timeout=2m
```

The operator creates a ServiceAccount, a ConfigMap with the effective configuration, a Deployment, a Service, and NetworkPolicies for the agent. Each Pod runs two containers: the [CrewKube gate](../concepts/gate.md), the only way in and out, and the built-in [runner](../concepts/runner.md) nano, which listens on loopback only.

## 6. Call it

```sh
echo '{"prompt":"Say hello"}' | kubectl crewkube call hello ask/v1 --caller demo-caller -f -
```

An Agent without `interfaces` has the default interface `ask`, version `v1`: input `{"prompt": string}`, output `{"text": string}`. The answer looks like this:

```json
{"text":"Hello! How can I help you today?"}
```

Callers that are not allowed are refused:

```sh
kubectl create serviceaccount stranger
echo '{"prompt":"Say hello"}' | kubectl crewkube call hello ask/v1 --caller stranger -f -
# error: the agent answered 403 Forbidden: {"title":"Forbidden","status":403,"detail":"the caller is not allowed","code":"Forbidden"}
```

## 7. Give it a typed interface

Interfaces are the operations callers can invoke. Each has a name, a version, a JSON Schema (2020-12) for its input and output, and its own allowed callers. The gate checks the input before the runner sees it and the output before the caller sees it.

```yaml title="hello.yaml"
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: hello
spec:
  instructions: You summarize support tickets.
  model:
    provider: local
    name: qwen3:0.6b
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
```

```sh
kubectl apply -f hello.yaml
kubectl wait agent/hello --for=condition=Ready --timeout=2m
echo '{"subject":"Login fails","body":"Since this morning no one in our team can log in."}' | \
  kubectl crewkube call hello summarize/v1 --caller demo-caller -f -
```

```json
{"summary":"No one in the team can log in since this morning.","urgent":true}
```

An input that does not match the schema gets `400 InvalidInput`. If the model's output does not match, the runner asks the model once to repair it; if it still fails, the caller gets `502 InvalidOutput`.

Versions are contracts. Once a version is deployed, the operator refuses a change that would break its callers, such as a new required input field, with the reason `IncompatibleInterfaceChange`, and the agent keeps serving the old configuration. Add a new version, such as `v2`, next to the old one instead.

## 8. Let it decide

A **decision interface** answers with exactly one option from a fixed list. You name the options and describe them; CrewKube generates the output schema and the prompt.

Add this interface to the `interfaces` list in `hello.yaml`, below `summarize`:

```yaml
  interfaces:
    - name: summarize
      # ... as in step 7
    - name: route
      version: v1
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

Apply it and send a ticket:

```sh
kubectl apply -f hello.yaml
kubectl wait agent/hello --for=condition=Ready --timeout=2m
echo '{"subject":"Login fails","body":"Since this morning no one in our team can log in."}' |   kubectl crewkube call hello route/v1 --caller demo-caller -f -
```

```json
{"decision":"account","reason":"The team cannot log in.","unsure":false}
```

Adding or renaming an option changes the contract, so it needs a new version. In v0.1, `unsure` is always `false`; confidence from token probabilities follows in v0.2.

## 9. Add a skill

A **Skill** is knowledge an agent loads when it needs it: a description, instructions, and optional text files. The model sees only the description until it loads the skill.

```yaml title="skill.yaml"
apiVersion: crewkube.com/v1alpha1
kind: Skill
metadata:
  name: urgency-rules
spec:
  description: Rules for rating the urgency of a support ticket. Load it before deciding whether a ticket is urgent.
  instructions: |
    Rate a ticket as urgent when it matches a rule in rules.md.
    Otherwise it is not urgent.
  files:
    rules.md: |
      1. Many users cannot log in or work.
      2. Payments fail.
      3. Data is lost or exposed.
      4. The customer is on the Gold plan (the ticket mentions "Gold").
```

Rule 4 is one the model cannot guess, so the answer shows whether the skill was used. Reference the skill in `hello.yaml`, below `model`:

```yaml
spec:
  instructions: You summarize support tickets.
  model:
    provider: local
    name: qwen3:0.6b
  skills:
    - name: urgency-rules
  interfaces:
    # ... as before
```

Apply both and send a ticket that is urgent only because of rule 4:

```sh
kubectl apply -f skill.yaml -f hello.yaml
kubectl get skills
kubectl wait agent/hello --for=condition=Ready --timeout=2m
echo '{"subject":"Invoice layout","body":"We are a Gold customer and want the invoice in a different format."}' |   kubectl crewkube call hello summarize/v1 --caller demo-caller -f -
```

```json
{"summary":"A Gold customer wants a different invoice format.","urgent":true}
```

Without "Gold" in the body, the same ticket is not urgent. The model decides itself whether to load a skill, by calling nano's `load_skill` tool. The gate's audit line records which skills were loaded:

```sh
kubectl logs deploy/hello -c crewkube-gate | grep '"msg":"audit"'
```

`"skillsLoaded":["urgency-rules"]` means the model read the rules; `"skillsLoaded":[]` means it answered without them. Very small models such as Qwen3 0.6B often skip the skill; a larger one, such as `qwen3:4b`, loads it more reliably.

You can apply the Skill and the Agent in any order; they converge to the same state. Changing a skill rolls out only the agents that use it. The built-in runner cannot run code, so an agent that uses a skill with files under `scripts/` is not rolled out (`UnsupportedCapability`) unless its skill reference sets `ignoreScripts: true`. See [Skills](../concepts/skills.md).

## 10. Call it from the cluster

In the cluster, a caller sends its ServiceAccount token as a bearer token and the input as the body. The token's audience is `crewkube.com/<namespace of the agent>`; one token works for every agent in that namespace.

```yaml title="client.yaml"
apiVersion: v1
kind: Pod
metadata:
  name: client
spec:
  serviceAccountName: demo-caller
  containers:
    - name: curl
      image: curlimages/curl:8.11.1
      command: ["sleep", "infinity"]
      volumeMounts:
        - name: crewkube-token
          mountPath: /var/run/crewkube
  volumes:
    - name: crewkube-token
      projected:
        sources:
          - serviceAccountToken:
              audience: crewkube.com/demo
              path: token
```

```sh
kubectl apply -f client.yaml
kubectl wait pod/client --for=condition=Ready
kubectl exec client -- sh -c 'curl -sS http://hello/v1/interfaces/summarize/v1 \
  -H "Authorization: Bearer $(cat /var/run/crewkube/token)" \
  -H "Content-Type: application/json" \
  -d "{\"subject\":\"Invoice\",\"body\":\"Please send me a copy.\"}"'
```

The same token reads the agent's contract, so client code can be generated from it:

```sh
kubectl exec client -- sh -c 'curl -sS http://hello/v1/openapi.json \
  -H "Authorization: Bearer $(cat /var/run/crewkube/token)"'
```

`GET /v1/interfaces` lists the interfaces the caller may call. Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details; see the [reference](../reference/index.md#http-api).

## Limits and scaling

Defaults: 60 seconds per call, 4 calls at once per replica, one replica. A call beyond the concurrency limit gets a fast `503 Overloaded` with `Retry-After`, never a timeout. Change them on the Agent:

```yaml
spec:
  limits:
    concurrency: 8
    budget:
      maxDuration: 30s
      maxModelCalls: 5
      maxTokens: 20000
  workload:
    replicas: 2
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

`kubectl get agents` shows `Ready` and its reason. An invalid spec is never applied. A new agent waits, with the reason on `ResolvedRefs` and `Ready`, such as `ModelProviderNotFound`, `SkillNotReady`, `InvalidSchema`, or `NoAllowedCallers`. A running agent keeps serving its last valid configuration: `Ready` stays `True` with the reason `LastConfiguration`, and `ResolvedRefs` says what is wrong with the new spec. The [reference](../reference/index.md#condition-reasons) lists all reasons.

If the agent is ready but calls fail, check the error code in the answer, then the logs of the `crewkube-gate` container. The gate writes one audit line per call: agent, revision, interface, caller, run ID, status, error code, duration, model calls, and the skills loaded, never the input or output.

## Try it from a clone

To try CrewKube without a release, clone the repository and run:

```sh
make demo                # kind cluster, the chart, a fake model, and the sample agent
make demo-call PROMPT='Say hello'
MODEL=ollama make demo   # the same with Qwen3 0.6B on Ollama (downloads about 4 GB)
```

## Clean up

```sh
kubectl delete namespace demo models
helm uninstall crewkube --namespace crewkube-system
```

Helm keeps the CRDs. Delete them with `kubectl delete crd agents.crewkube.com modelproviders.crewkube.com skills.crewkube.com`.

## Next steps

- Learn the building blocks in [Concepts](../concepts/index.md).
- See every field of the v0.1 API in the [reference](../reference/index.md).
- See what comes next on the [roadmap](../community/roadmap.md).
