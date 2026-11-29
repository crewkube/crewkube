---
title: Kubernetes-native AI agents
description: Open-source, Kubernetes-native framework for defining, deploying, and connecting task-focused AI agents.
hide:
  - navigation
  - toc
---

<div class="ck-hero" markdown>

<span class="ck-badge">Design phase · Apache 2.0</span>

# AI agents as Kubernetes services with a typed contract

Crewkube is an open-source framework for defining, deploying, and connecting task-focused AI agents. Start with one agent, grow into a multi-agent application, and deploy and scale each agent independently, alongside the microservices and workflow engines you already run.

[Get started](getting-started/index.md){ .md-button .md-button--primary }
[Learn the concepts](concepts/index.md){ .md-button }

</div>

## Why Crewkube

Most agent frameworks are libraries or platforms of their own: the agent lives inside one process or a special runtime, and integrating, securing, and operating it is left to you. Crewkube makes each agent an ordinary Kubernetes service with a typed contract.

<div class="grid cards" markdown>

-   :lucide-plug: **Callable like any microservice**

    ---

    Agents speak plain HTTP and JSON. Services, CronJobs, CI pipelines, and workflow engines call them like any other API, with no agent protocol or SDK required.

-   :lucide-file-json: **Typed contracts**

    ---

    Every interface is named and versioned, with input and output schemas, whichever harness runs the agent. Callers get predictable data, not free-form text.

-   :lucide-container: **Plain Kubernetes**

    ---

    Each agent is a regular Deployment and Service with its own identity and scaling. No extra runtime layer or sandbox platform to install and operate.

-   :lucide-shield-check: **Secure by default**

    ---

    Every agent has its own identity. Callers must be explicitly allowed, and an agent can only reach the tools and peers it declares.

-   :lucide-repeat: **Harness-agnostic**

    ---

    Bring the agent runtime you prefer. Any runner image that implements the runtime contract works; your callers see the same API.

-   :lucide-git-branch: **GitOps-ready**

    ---

    An agent is a YAML resource. Review it in a pull request, deploy it with GitOps, and roll it back like any Deployment.

</div>

## A quick look

!!! note "Illustrative only"
    The API is a draft and not yet implemented.

=== "Define"

    ```yaml title="triage.yaml"
    apiVersion: crewkube.com/v1alpha1
    kind: Agent
    metadata:
      name: triage
    spec:
      instructions: |
        Classify incidents and recommend next steps.
      harness:
        adapter: claude-code
        image: registry.example.com/crewkube/claude-triage:0.1.0
      interfaces:
        - name: classify
          version: v1
          allowedCallers:
            - serviceAccount: incident-api
      tools:
        - name: summarizeLogs
          target:
            agent: { name: log-summary, interface: summarize }
    ```

=== "Deploy"

    ```sh
    kubectl apply -f triage.yaml
    ```

=== "Call"

    ```sh
    curl -X POST http://triage/v1/interfaces/classify \
      -H "Content-Type: application/json" \
      -d '{"input": {"title": "Checkout latency above 2s"}}'
    ```

[Walk through the example](getting-started/index.md){ .md-button }

## Roadmap

| Milestone | Goal |
|---|---|
| **Design** *(now)* | Accept the architecture and runtime contract proposals. |
| **v0.1** | Operator, `Agent` CRD, reference harness: a single callable agent. |
| **v0.2** | Multi-agent: peer calls, MCP tools, caller authorization, Helm chart. |
| **v0.3** | Second harness passing the runtime contract tests; workflow engine example. |
| **v1beta1** | Stable API with a compatibility guarantee. |

[Full roadmap](community/roadmap.md){ .md-button }
