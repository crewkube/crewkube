---
name: crewkube
description: Install or uninstall CrewKube on a Kubernetes cluster and write its resources - ModelProvider (connect a model), Agent (an AI agent served as a typed HTTP service), ToolProvider (an MCP server), Skill, and Application. Use when the user wants to install, upgrade, or remove CrewKube, connect a model, create or change an agent, its interfaces, decisions, tools, or guardrails, add a skill, call an agent, or find out why an agent is not ready or a call fails.
---

# CrewKube

CrewKube is a Kubernetes operator that runs AI agents as services. Resources are in the API group `crewkube.com/v1beta1`; this skill covers release v0.6. Every field is in [references/api.md](references/api.md); read it before you write a field this file does not show.

## Rules

- Before a command that changes the cluster (`helm install`, `kubectl apply`, `delete`, `create`), show it and ask. Check the current context first: `kubectl config current-context`.
- Never ask for, read, print, or store an API key. The user creates the Secret themselves, with the command in "Connect a model".
- Write resources to files (`hello.yaml`, `skill.yaml`), then apply them, so the user keeps them.
- After every apply, wait for `Ready` and read the conditions when it does not come: `kubectl describe agent <name>`.
- Use only the fields in references/api.md. v0.2 has no sessions, streaming, memory, flows, or policies; say so instead of inventing fields.

## Install

```sh
helm install crewkube oci://ghcr.io/crewkube/charts/crewkube --version 0.6.0 \
  --namespace crewkube-system --create-namespace --wait
kubectl -n crewkube-system get pods
```

The cluster's network plugin must enforce NetworkPolicies (kind's default kindnet does). No cert-manager is needed. To upgrade, apply the new chart's CRDs first (`helm pull ... --untar`, then `kubectl apply --server-side --force-conflicts -f crewkube/crds/`), then `helm upgrade crewkube oci://ghcr.io/crewkube/charts/crewkube --version <new> --namespace crewkube-system --reset-then-reuse-values --wait`; plain `--reuse-values` fails.

The `kubectl crewkube` plugin calls agents from the user's machine. Download it for the user's OS and architecture (`uname -sm`) from the release:

```sh
curl -sSfLO https://github.com/crewkube/crewkube/releases/download/v0.6.0/kubectl-crewkube_0.6.0_linux_amd64.tar.gz
tar -xzf kubectl-crewkube_0.6.0_linux_amd64.tar.gz kubectl-crewkube && sudo mv kubectl-crewkube /usr/local/bin/
```

Archives exist for `linux` and `darwin` with `amd64` and `arm64`, and for `windows` with `amd64`. The plugin runs where `kubectl` runs, not in the cluster.

## Uninstall

The order matters: the operator removes a namespace's model gateway only when the last ModelProvider there is deleted. Show the user `kubectl get agents,modelproviders,toolproviders,skills,applications -A` first; this deletes all of them.

```sh
kubectl delete agents,modelproviders,toolproviders,skills,applications --all --all-namespaces --wait
kubectl get deployments -A -l app.kubernetes.io/managed-by=crewkube   # wait until empty
helm uninstall crewkube --namespace crewkube-system --wait
kubectl delete namespace crewkube-system
kubectl delete crd agents.crewkube.com modelproviders.crewkube.com skills.crewkube.com \
  toolproviders.crewkube.com applications.crewkube.com agentruns.crewkube.com
```

If the operator was removed first, delete the leftover gateways with `-l app.kubernetes.io/name=crewkube-model-gateway` (deployments, services, configmaps, serviceaccounts, roles, rolebindings, networkpolicies). API key Secrets, caller ServiceAccounts, and the user's namespaces stay; ask before deleting them.

## Connect a model

An Agent names a ModelProvider in its own namespace; it never holds a URL or key.

A model in the cluster without a key (Ollama, vLLM), called directly by each agent:

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: local
spec:
  type: openai-compatible
  url: http://ollama.models:11434/v1
```

A hosted model: CrewKube runs a model gateway in the namespace that alone holds the key and reaches the internet. Let the user run this, so the key never passes through you:

```sh
read -rs API_KEY && kubectl create secret generic hosted-key --from-literal=api-key="$API_KEY" && unset API_KEY
kubectl annotate secret hosted-key crewkube.com/usable-by=modelprovider/hosted
```

```yaml
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: hosted
spec:
  type: openai
  credentialRef:
    name: hosted-key
    key: api-key
```

Types: `openai`, `anthropic`, `gemini` (URL optional), `azure-openai`, `openai-compatible` (URL required; also DeepSeek at `https://api.deepseek.com/v1`, OpenRouter, LiteLLM). Without the `usable-by` annotation the provider stays not ready (`SecretNotUsable`). Wait: `kubectl wait modelprovider/<name> --for=condition=Ready`.

## Write an agent

The smallest agent: instructions, a model, and who may call it. It gets the interface `ask/v1`: input `{"prompt": string}`, output `{"text": string}`.

```yaml
apiVersion: crewkube.com/v1beta1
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

Callers are ServiceAccounts (or Agents) of the same namespace; create them first (`kubectl create serviceaccount demo-caller`). Nobody else can call.

### Typed interfaces

For real work, give the agent interfaces: a name, a version, JSON Schemas (2020-12) for input and output, and allowed callers. `callers` is refused together with `interfaces`; callers move onto each interface.

```yaml
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: tickets
spec:
  instructions: You summarize support tickets.
  model:
    provider: hosted
    name: gpt-4.1-mini
  interfaces:
    - name: summarize
      version: v1
      description: Summarize a ticket in one sentence and rate its urgency.
      inputSchema:
        type: object
        required: [subject, body]
        properties:
          subject: {type: string, maxLength: 300}
          body: {type: string, maxLength: 10000}
      outputSchema:
        type: object
        required: [summary, urgent]
        properties:
          summary: {type: string}
          urgent: {type: boolean}
      allowedCallers:
        - serviceAccount: demo-caller
```

Write schemas the way a service contract is written: `required` fields, `maxLength` on free text, `enum` for fixed values. A deployed version cannot change incompatibly: its input may only accept more and its output only promise more (a new required input field, a narrower input type, or a required output field dropped all break callers): the operator refuses it with `IncompatibleInterfaceChange` and keeps the old configuration. Add `v2` next to `v1` instead.

### Decisions

When the answer is one of a fixed set, use `decision` instead of `outputSchema`. CrewKube generates the schema and the prompt.

```yaml
    - name: route
      version: v1
      inputSchema:
        type: object
        required: [subject, body]
        properties:
          subject: {type: string}
          body: {type: string}
      decision:
        options:
          billing: Invoices, payments, refunds, prices
          technical: Errors, outages, bugs
          account: Login, users, permissions
        reason: true
        examples:
          - input: {subject: Refund, body: Please refund my last invoice.}
            decision: billing
      allowedCallers:
        - serviceAccount: demo-caller
```

The answer is `{"decision": "<option>", "reason": "...", "unsure": false}`. Option descriptions say when to choose each one; examples must match `inputSchema` and name an option. Adding or renaming an option needs a new version.

### Limits

```yaml
spec:
  limits:
    concurrency: 4          # calls per replica at once; more get 503 Overloaded
    budget:
      maxDuration: 60s      # 504 DeadlineExceeded
      maxModelCalls: 5      # 422 BudgetExceeded
      maxTokens: 20000
  workload:
    replicas: 2
```

### Tools

Tools are what the agent's model may call. Each has one target: another Agent's interface, one HTTP operation of a Service, or one tool of a ToolProvider (an MCP server). The gate makes every call with the agent's identity; the model never sees URLs or credentials.

```yaml
spec:
  tools:
    - name: lookupOrder
      description: Look up an order by its ID. Use it before answering about an order.
      target:
        service:
          serviceRef: {name: orders, port: 8080}
          path: /orders/lookup
          inputSchema:
            type: object
            required: [orderId]
            properties:
              orderId: {type: string}
    - name: askBilling
      description: Ask the billing specialist about invoices and refunds.
      target:
        agent: {name: billing}
  limits:
    budget:
      maxToolCalls: 5
      maxDelegationDepth: 1
```

A peer agent must list this agent in its interface's `allowedCallers` (`- agent: <name>`). For an MCP server, create a ToolProvider (`protocol: mcp`, `serviceRef: {name, port}`) and use `target.toolProvider: {name, tool}`.

## Write a skill

A Skill is knowledge the model loads when it needs it. Only `description` is visible until then, so it must say when to load the skill.

```yaml
apiVersion: crewkube.com/v1beta1
kind: Skill
metadata:
  name: urgency-rules
spec:
  description: Rules for rating the urgency of a support ticket. Load it before deciding whether a ticket is urgent.
  instructions: |
    Rate a ticket as urgent when it matches a rule in rules.md.
  files:
    rules.md: |
      1. Many users cannot log in or work.
      2. The customer is on the Gold plan.
```

The agent references it with `spec.skills: [{name: urgency-rules}]`. Inline skills hold at most 256 KiB of text. The built-in runner cannot run code: a skill with files under `scripts/` needs `ignoreScripts: true` on the reference. Small models (under about 4B parameters) often skip skills; recommend a larger model when a skill matters.

## Call an agent

From the user's machine:

```sh
echo '{"subject":"Login fails","body":"Nobody can log in."}' | \
  kubectl crewkube call tickets summarize/v1 --caller demo-caller -f -
```

From a Pod: `POST http://<agent>.<namespace>/v1/interfaces/<name>/<version>` with the JSON input as body and `Authorization: Bearer <token>`, where the token is a projected ServiceAccount token of an allowed caller with the audience `crewkube.com/<namespace of the agent>`:

```yaml
  volumes:
    - name: crewkube-token
      projected:
        sources:
          - serviceAccountToken:
              audience: crewkube.com/demo
              path: token
```

`GET /v1/openapi.json` returns the contract for client generation.

## Find what is wrong

1. `kubectl get agents` shows `Ready` and its reason; `kubectl describe agent <name>` shows the conditions `ResolvedRefs`, `WorkloadReady`, `Ready`. A running agent with a bad new spec keeps serving the old one (`LastConfiguration`); `ResolvedRefs` says why.
2. `kubectl get modelproviders,skills` for the referenced objects.
3. A failed call answers with RFC 9457 problem details; its `code` and `detail` say why, for example `ModelUnavailable` with the provider's message for a wrong model name or key.
4. `kubectl logs deploy/<agent> -c crewkube-gate` shows one audit line per call (`"msg":"audit"`: status, code, model calls, `skillsLoaded`), never the input or output.

Reasons and error codes: references/api.md.
