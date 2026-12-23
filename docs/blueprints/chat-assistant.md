# Chat assistant

!!! info "Planned for v0.3"
    Long-term memory and shared knowledge follow in v0.4. The YAML is illustrative.

Employees ask IT the same questions every day: how to reset a password, how to connect to the VPN, which laptop they may order. A chat assistant answers them around the clock. It keeps the conversation, remembers each employee's setup across conversations, and answers from the knowledge that IT curates.

<figure markdown="span" id="figure-16-1">
  ![Chat assistant: employees use a web chat that logs them in and passes the user to the it-helper agent; the agent has a session-enabled chat interface with streaming and guardrails; the gate keeps the conversation in the session store and the user memory and shared IT knowledge in the memory store; a sync job keeps the knowledge up to date; the model is reached through the model gateway](../assets/diagrams/blueprint-chat-assistant.svg)
  <figcaption>Figure 16.1 · The web chat names the user; the gate keeps the conversation</figcaption>
</figure>

## What you build

- A **web chat** that logs employees in and calls the agent on their behalf. It is the only caller allowed to name a user.
- An **Agent** `it-helper` with a `chat` interface that has a [session](../concepts/interfaces.md#sessions): the gate keeps the history, so the runner stays stateless and any replica can answer.
- **Guardrails** that redact personal data in questions and block secrets in answers.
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
    You help employees with IT questions. Answer from the IT knowledge first.
    Remember an employee's device and setup when they tell you.
  model:
    provider: openai
    name: gpt-5
  interfaces:
    - name: chat
      version: v1
      requireUserContext: true
      inputSchema:
        type: object
        required: [message]
        properties:
          message:
            type: string
      outputSchema:
        type: object
        required: [answer]
        properties:
          answer:
            type: string
      session:
        ttl: 8h
        maxTurns: 40
      guardrails:
        input:
          - check: pii
            action: redact
        output:
          - check: secrets
            action: block
      allowedCallers:
        - serviceAccount: web-chat
          assertsUser: true          # logs employees in; may name them
  memory:                            # from v0.4
    - name: employee
      mode: readWrite
  knowledge:                         # from v0.4
    - name: it-howto
```

The session store (Redis in v0.3, PostgreSQL from v0.4) is a [StateStore](../concepts/memory.md#state-stores) in the namespace that serves `sessions`; without one, an agent with sessions is not deployed.

## What happens

1. Alice opens the chat and asks *"My VPN stopped working after the update."* The web chat calls `POST /v1/interfaces/chat/v1` with her username and `Accept: text/event-stream`.
2. The gate accepts the username only because `web-chat` may assert users, redacts personal data in the message, and starts a new session.
3. The agent searches the IT knowledge for the VPN how-to and Alice's memory for her device, then answers. The text streams to the browser as it is written; the final event carries the validated output and the session ID.
4. Alice asks a follow-up with the session ID. Any replica loads the earlier turns from the session store.
5. Alice mentions her new laptop model; the agent saves it to her memory. Next week, in a new conversation, it already knows. Bob's conversations never see Alice's records: the gate picks the partition from the user, never the model.

## Concepts used

[Sessions](../concepts/interfaces.md#sessions) · [Guardrails](../concepts/interfaces.md#guardrails) · [User context](../concepts/security.md#user-context) · [Memory](../concepts/memory.md) · [Gate](../concepts/gate.md)
