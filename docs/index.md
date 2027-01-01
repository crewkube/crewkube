---
template: home.html
title: Agentic microservices on Kubernetes
description: "Open-source, Kubernetes-native framework for building, deploying and operating agentic microservices: task-focused AI agents with typed, versioned service interfaces."
hero_badge: Beta · v0.7 · Apache 2.0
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

=== "Define"

    ```yaml title="triage.yaml"
    apiVersion: crewkube.com/v1beta1
    kind: ModelProvider
    metadata:
      name: openai
    spec:
      type: openai
      credentialRef:              # only the generated model gateway reads the key
        name: openai-key
        key: api-key
    ---
    apiVersion: crewkube.com/v1beta1
    kind: Agent
    metadata:
      name: triage
    spec:
      instructions: Classify incidents by severity.
      model:
        provider: openai
        name: gpt-4.1-mini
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
    read -rs OPENAI_API_KEY   # paste your key; it stays off the screen and out of the history
    kubectl create secret generic openai-key --from-literal=api-key="$OPENAI_API_KEY"
    kubectl annotate secret openai-key crewkube.com/usable-by=modelprovider/openai
    kubectl create serviceaccount incident-api
    kubectl apply -f triage.yaml
    kubectl wait agent/triage --for=condition=Ready --timeout=2m
    ```

=== "Call"

    ```sh
    # From your machine, as the allowed caller:
    echo '{"title":"Checkout latency above 2s"}' | \
      kubectl crewkube call triage classify/v1 --caller incident-api -f -
    # {"severity":"high"}

    # From a Pod that runs as incident-api, with its projected token (audience crewkube.com/<namespace>):
    curl -X POST http://triage/v1/interfaces/classify/v1 \
      -H "Authorization: Bearer $(cat /var/run/crewkube/token)" \
      -H "Content-Type: application/json" \
      -d '{"title": "Checkout latency above 2s"}'
    ```

You need a Kubernetes cluster that enforces NetworkPolicies, `kubectl`, and Helm. No database, broker, or gateway.

[Get started](getting-started/index.md){ .md-button .md-button--primary } [Why CrewKube?](getting-started/why.md){ .md-button }

## How it fits together

CrewKube packages an agent as a Kubernetes service with a typed contract, caller authorization, and telemetry.

<figure markdown="span" id="home-agentic-microservice">
  ![Agents as microservices: clients reach services and agents through the same API gateway, and an event broker delivers events to agents; each agent is its own service with interfaces, tools, skills, memory, a CrewKube gate, and a runner; an agent calls existing services as tools and other agents as peers; only the model gateway reaches model providers such as OpenAI, Anthropic, Google, and Azure outside the cluster](assets/diagrams/core-architecture.svg)
  <figcaption markdown="span">[Figure 1.1 · An agentic microservice](concepts/index.md#figure-1-1)</figcaption>
</figure>

## Blueprints

Complete agent applications, ready to run and to adapt, each with its YAML, a diagram, and an end-to-end test.

<div class="grid cards" markdown>

-   :lucide-ticket: **[Ticket triage](blueprints/ticket-triage.md)**

    ---

    Route support tickets to the right team with a decision interface and a small model in the cluster.

-   :lucide-git-pull-request: **[Pull request review](blueprints/pr-review.md)**

    ---

    A CI step sends the diff and gets typed findings back; a skill holds the team's review rules.

-   :lucide-headset: **[Customer support](blueprints/customer-support.md)**

    ---

    Answer questions about orders with existing services as tools, memory per customer, and shared policies.

-   :lucide-workflow: **[Incident flow](blueprints/incident-flow.md)**

    ---

    Fixed steps in a Flow: parallel checks, a route to the right specialist, and an approval before publishing.

</div>

[All 26 blueprints](blueprints/index.md){ .md-button }

## Where it stands

CrewKube serves the `crewkube.com/v1beta1` API: releases only add fields and kinds, and nothing changes without a new API version. `v1` follows once teams outside the project have run it in their clusters.

[Roadmap](community/roadmap.md){ .md-button }
