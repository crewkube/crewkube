# Chat assistant

!!! info "Runs on v0.3"
    Ready to run: the YAML and a Redis for the sessions are in the repository folder `blueprints/chat-assistant`. For long-term memory and shared knowledge, see `blueprints/customer-support`.

Employees ask IT the same questions every day: how to reset a password, how to connect to the VPN, which laptop they may order. A chat assistant answers them around the clock, keeps the conversation going over several turns, and streams its answers as they are written.

<figure markdown="span" id="figure-16-1">
  ![Chat assistant: employees use a web chat that logs them in and passes the user to the it-helper agent; the agent has a session-enabled chat interface with streaming and guardrails; the gate keeps the conversation in the session store and the user memory and shared IT knowledge in the memory store; a sync job keeps the knowledge up to date; the model is reached through the model gateway](../assets/diagrams/blueprint-chat-assistant.svg)
  <figcaption>Figure 16.1 · The web chat names the user; the gate keeps the conversation</figcaption>
</figure>

## What you build

- An **Agent** `it-helper` with a `chat` interface that has a [session](../concepts/interfaces.md#sessions): the gate keeps the history, so the runner stays stateless and any replica can answer.
- A **StateStore** `sessions`: a Redis whose user may reach only the namespace's keys, which the operator checks.
- **Guardrails**: a pasted password or key is refused before it reaches the model or the store; card numbers and IBANs in answers are flagged.
- A **web chat** backend, yours, that signs employees in and calls the agent on their behalf as `web-chat`, the only caller allowed to name a user.
- From v0.4, an **AgentMemory** per employee (their laptop, their usual problems) and an **AgentKnowledge** with IT's how-tos, written by a sync job, never by the agent.

## The agent

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: it-helper
  namespace: it
spec:
  instructions: |
    You are the IT help desk of the company. You help employees with laptops, accounts, VPN,
    printers, and the usual office software. Ask one question at a time when you need more
    details. Never ask for passwords. When something needs an administrator, such as new
    permissions or hardware, tell the employee to open a ticket in the IT portal.
    Answer in plain language, in five sentences at most.
  model:
    provider: model
    name: qwen3:4b
  interfaces:
    - name: chat
      version: v1
      description: One turn of a signed-in employee's IT help conversation.
      requireUserContext: true
      inputSchema:
        type: object
        required: [message]
        properties:
          message:
            type: string
            maxLength: 4000
      # The plain-text shape {text}: the built-in runner streams it as it is written.
      outputSchema:
        type: object
        required: [text]
        properties:
          text:
            type: string
      session:
        ttl: 8h
        maxTurns: 40
        maxHistoryTokens: 6000
      guardrails:
        input:
          # A pasted password or key never reaches the model or the session store.
          - check: secrets
            action: block
        output:
          # flag records matches and keeps the stream; block or redact would send only the checked answer.
          - check: pii
            types: [iban, card]
            action: flag
      allowedCallers:
        - serviceAccount: web-chat
          assertsUser: true
  limits:
    budget:
      maxDuration: 60s
```

The output is the plain-text shape `{text}`, which the built-in runner streams as it is written. An output guardrail that blocks or redacts would turn the deltas off: text already shown cannot be taken back.

## What happens

1. Alice opens the chat and asks *"My VPN drops every few minutes."* The backend calls `POST /v1/interfaces/chat/v1` with her username in `Crewkube-User`.
2. The gate accepts the username only because `web-chat` may assert users, checks the input guardrail, and starts a new session. The answer carries `Crewkube-Session-Id` and `ETag: "1"`.
3. Alice answers the follow-up question. The backend sends the session ID, `If-Match: "1"`, and `Accept: text/event-stream`; any replica loads the earlier turns from Redis. `delta` events stream to the browser, then one `output` event with the validated answer and the new turn count.
4. Bob, or the backend without Alice's username, gets `404 SessionNotFound` for her session. A second turn while one is running gets `409 SessionBusy`.
5. From v0.4, Alice mentions her new laptop model and the agent saves it to her memory; next week, in a new conversation, it already knows. The gate picks the memory partition from the user, never the model.

## Concepts used

[Sessions](../concepts/interfaces.md#sessions) · [Streaming](../concepts/interfaces.md#streaming) · [Guardrails](../concepts/interfaces.md#guardrails) · [User context](../concepts/security.md#user-context) · [State stores](../concepts/memory.md#state-stores) · [Gate](../concepts/gate.md)
