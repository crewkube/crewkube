# Ticket triage

!!! info "Runs on v0.1"
    Ready to run: the YAML, sample tickets, and a script that routes them are in the repository folder `blueprints/ticket-triage`. The repository version leaves out `minConfidence`, `whenUnsure`, and `capabilities`, because Ollama returns no token probabilities; add them for a provider that does (vLLM, OpenAI). Without them the answer has no `confidence`, and `unsure` is always `false`.

A helpdesk receives tickets for billing, technical problems, accounts, and sales. Today someone reads each one and moves it to the right queue. An agent can do the first pass: it picks one team, or says it is unsure so that a person decides.

<figure markdown="span" id="figure-13-1">
  ![Ticket triage: the helpdesk sends each new ticket to the ticket-triage agent, whose decision interface answers with one team or unsure; the agent uses a small model in the cluster; the helpdesk moves the ticket to the matching queue](../assets/diagrams/blueprint-ticket-triage.svg)
  <figcaption>Figure 13.1 · The helpdesk asks, the agent decides, the helpdesk routes</figcaption>
</figure>

## What you build

- A **ModelProvider** for a small model served in the cluster, such as Qwen3 4B on vLLM. No key, and no data leaves the cluster.
- An **Agent** with a [decision interface](../concepts/interfaces.md#decisions): the options and their descriptions replace an output schema.
- One change in the helpdesk: call the agent for each new ticket and route by the answer.

## The resources

```yaml
apiVersion: crewkube.com/v1alpha1
kind: ModelProvider
metadata:
  name: local
  namespace: helpdesk
spec:
  type: openai-compatible
  url: http://vllm.ai.svc:8000/v1      # in the cluster; no key needed
  capabilities: [tokenProbabilities]   # vLLM returns them; needed for minConfidence
---
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: ticket-triage
  namespace: helpdesk
spec:
  instructions: |
    You route helpdesk tickets to the team that can solve them.
  model:
    provider: local
    name: Qwen/Qwen3-4B
  interfaces:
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
          account: Login, users, permissions, contract owner
          sales: New contracts, upgrades, quotes
          triage: Unclear, or needs several teams
        reason: true
        minConfidence: 0.8          # needs token probabilities
        whenUnsure: triage          # required with minConfidence
      allowedCallers:
        - serviceAccount: helpdesk
```

With `minConfidence`, a decision the model is not sure about comes back as `triage` with `"unsure": true` instead of a guess, and the helpdesk sends it to the triage desk, where a person decides. Confidence comes from the model's token probabilities, never from the model's own claim.

## What happens

1. A ticket arrives. The helpdesk calls `POST /v1/interfaces/route/v1` with the subject and body.
2. The gate checks that the caller is the helpdesk and that the input matches the schema.
3. The runner asks the model to choose one option; the model can only answer with an option name.
4. The agent answers, for example:

    ```json
    { "decision": "billing", "reason": "Asks why the invoice shows two charges", "confidence": 0.94, "unsure": false }
    ```

5. The helpdesk moves the ticket to the billing queue; `triage` tickets go to the triage desk. Grafana shows how many tickets went to each team and how many were unsure.

## Concepts used

[Decision interfaces](../concepts/interfaces.md#decisions) · [Models](../concepts/models.md) · [Small and local models](../concepts/models.md#small-and-local-models) · [Gate](../concepts/gate.md)
