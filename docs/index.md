---
template: home.html
title: Agentic microservices on Kubernetes
description: "Open-source, Kubernetes-native framework for building, deploying and operating agentic microservices: task-focused AI agents with typed, versioned service interfaces."
hero_badge: Alpha · v0.4 · Apache 2.0
hero_title: Agentic microservices on Kubernetes
hero_lead: Build, deploy and operate task-focused AI agents as independent services with typed, versioned interfaces.
hide:
  - navigation
  - toc
---

## Why CrewKube

Start with a single agent and evolve into multi-agent applications without unnecessary infrastructure. Integrate agents with your existing microservices, APIs and workflow engines, and keep the freedom to choose your AI models and agent frameworks.

<div class="grid cards" markdown>

-   :lucide-plug: **Callable like any microservice**

    ---

    Agents speak plain HTTP and JSON. Services, CronJobs, CI pipelines, and workflow engines call them like any other API, with no agent protocol or SDK required.

-   :lucide-file-json: **Typed contracts**

    ---

    Every interface is named and versioned, with input and output schemas, whichever model runs the agent. Callers get data in a predictable structure, not free-form text.

-   :lucide-container: **Plain Kubernetes**

    ---

    Each agent is a regular Deployment and Service with its own identity and scaling. No extra runtime layer or sandbox platform to install and operate.

-   :lucide-shield-check: **Secure by default**

    ---

    Every agent has its own identity. Callers must be explicitly allowed, and the CrewKube gate holds credentials and mediates declared remote tool calls. Pod-level network controls govern direct reachability.

-   :lucide-repeat: **Bring your own model and agent**

    ---

    **Bring your own model:** Anthropic, OpenAI, Gemini, Azure OpenAI, or any OpenAI-compatible server, including local models. **Bring your own agent:** run an agent built with another framework as a runner image. The caller contract stays the same either way.

-   :lucide-git-branch: **GitOps-ready**

    ---

    An agent is a YAML resource. Review it in a pull request, deploy it with GitOps, and roll it back like any Deployment.

</div>

## A quick look

!!! note "Illustrative only"
    The API is a draft and can still change.

=== "Define"

    ```yaml title="triage.yaml"
    apiVersion: crewkube.com/v1alpha1
    kind: Agent
    metadata:
      name: triage
    spec:
      instructions: |
        Classify incidents and recommend next steps.
      model:
        provider: anthropic
        name: claude-sonnet-5-5
      interfaces:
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
    ```

=== "Deploy"

    ```sh
    kubectl apply -f triage.yaml
    ```

=== "Call"

    ```sh
    # TOKEN: a ServiceAccount token of an allowed caller, audience crewkube.com/<namespace>
    curl -X POST http://triage/v1/interfaces/classify/v1 \
      -H "Authorization: Bearer $TOKEN" \
      -H "Content-Type: application/json" \
      -d '{"title": "Checkout latency above 2s"}'
    ```

[Walk through the example](getting-started/index.md){ .md-button .md-button--primary }

## How it fits together

CrewKube packages an agent as a Kubernetes service with a typed contract, caller authorization, and telemetry.

<figure markdown="span" id="home-agentic-microservice">
  ![Agents as microservices: clients reach services and agents through the same API gateway, and an event broker delivers events to agents; each agent is its own service with interfaces, tools, skills, memory, a CrewKube gate, and a runner; an agent calls existing services as tools and other agents as peers; only the model gateway reaches model providers such as OpenAI, Anthropic, Google, and Azure outside the cluster](assets/diagrams/core-architecture.svg)
  <figcaption markdown="span">[Figure 1.1 · An agentic microservice](concepts/index.md#figure-1-1)</figcaption>
</figure>

## Roadmap

| Milestone | Goal |
|---|---|
| **v0.4** *(now)* | Durable runs on PostgreSQL, long-term memory and shared knowledge, tool approval, profiles, cost budgets, sandboxes. |
| **v0.5** *(next)* | Egress gateway, A2A and MCP adapters, A2A agents as tools, artifacts, a dashboard, memory on Redis. |

[Full roadmap](community/roadmap.md){ .md-button }
