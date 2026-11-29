---
title: Crewkube documentation
hide:
  - navigation
  - toc
---

<div class="ck-hero" markdown>

# AI agents as Kubernetes services

Crewkube is an open-source, Kubernetes-native framework for defining, deploying, and connecting task-focused AI agents. Start with one agent, grow into a multi-agent application, and run each agent like any other service in your cluster.

</div>

!!! warning "Design phase"
    Crewkube has no runnable release yet. These docs describe the planned design, and the API may change. Design feedback is welcome: see [Community](community/index.md).

<div class="grid cards" markdown>

-   :lucide-rocket: **Getting started**

    ---

    See what deploying and calling an agent will look like.

    [:octicons-arrow-right-24: Getting started](getting-started/index.md)

-   :lucide-boxes: **Concepts**

    ---

    Agents, interfaces, tools, harnesses, and how they fit together.

    [:octicons-arrow-right-24: Concepts](concepts/index.md)

-   :lucide-book-open: **Reference**

    ---

    API reference for the `Agent` and `Application` resources and the runtime contract.

    [:octicons-arrow-right-24: Reference](reference/index.md)

-   :lucide-file-text: **Proposals**

    ---

    The numbered design documents that shape Crewkube.

    [:octicons-arrow-right-24: Proposals](proposals/index.md)

</div>

## Why Crewkube

Most agent frameworks are libraries or platforms of their own: the agent lives inside one process or a special runtime, and integrating, securing, and operating it is left to you. Crewkube makes each agent an ordinary Kubernetes service with a typed contract.

<div class="grid cards" markdown>

-   **Callable like any microservice**

    Agents speak plain HTTP and JSON. Services, CronJobs, CI pipelines, and workflow engines call them like any other API, with no agent protocol or SDK required.

-   **Typed contracts**

    Every interface is named and versioned, with input and output schemas, whichever harness runs the agent.

-   **Plain Kubernetes**

    Each agent is a regular Deployment and Service with its own identity and scaling. No extra runtime layer or sandbox platform to operate.

-   **Secure by default**

    Callers must be explicitly allowed, and an agent can only reach the tools and peers it declares.

</div>
