# 0009: Docs and site

The structure of the docs and the design of crewkube.com. How they were built: [implementation-v0.6.md](implementation-v0.6.md#after-the-release-docs-diagrams-and-site); what is still open: [implementation-v0.7.md](implementation-v0.7.md).

## Constraints

One Zensical site in this repository; no third-party requests (no web fonts, no CDN, no mermaid); diagrams as hand-written SVG checked in light and dark mode. The docs describe what exists, never release history: no version notes outside versioning, upgrade, install, the roadmap, and the home badge.

## Requirements

Set by the user on 2026-12-27, R7–R12 added on 2026-12-29.

- **R1 Core and optional.** A clear line between the core CRDs and features every agent needs and the optional ones, so readers can decide what to use. Every page and reference entry says which side it is on; optional ones name what they need (a `StateStore`, KEDA, Argo, …) and what a reader gets without them.
- **R2 Clear concepts with smooth transitions.** The concepts section is rewritten for clarity; each page ends by leading to the next one, and the order builds on what came before.
- **R3 Diagram first.** Every concept page opens with a top-level diagram, then goes deeper into the architecture, step by step.
- **R4 Logical structure.** The parts of the docs (getting started, guides, concepts, reference, blueprints) relate in an order a reader can follow; no page depends on one that comes later without linking it.
- **R5 Concepts map to reference.** Each concept page links the reference pages of its kinds and fields, and each reference page links back to its concept; the same names and the same grouping on both sides (today's split is slightly misleading).
- **R6 Getting started step by step.** One page per step (prerequisites, install, first agent, call it, add a tool, next steps), each with a clear goal, snippets ready to copy and paste, and what the reader should see.
- **R7 Accurate hero & positioning.** The homepage "A quick look" YAML is copy-pasteable against the final API with a valid model identifier and clear `$TOKEN` origin, and a one-line prerequisite bar sits near "Get started." A concise "Why CrewKube?" comparison page contrasts CrewKube against plain HTTP/FastAPI microservices and Python agent frameworks.
- **R8 Community & Apache 2.0 launch readiness.** The Community section includes a contributing guide (with DCO/CLA note), a security policy for private vulnerability reports, GitHub/Issues/Discussions links, and consistent Apache License 2.0 + `NOTICE` (`Copyright 2026 Expava GmbH`) and trademark language across the site.
- **R9 Standardized blueprints & troubleshooting.** Every blueprint follows the same structure (use case, SVG diagram, prerequisites, YAML, test command, customization), and a troubleshooting page covers the top failure modes (image pull, `ModelProvider` secrets, token audience mismatch, `outputSchema` validation).
- **R10 Final QA.** Every hand-written SVG has a `<title>`/`aria-label` and passes light/dark mode checks; every internal link resolves with no 404s; every shell/YAML snippet is copy-paste safe.
- **R11 Responsive header QA (logo & 3-dot/overflow menu).** Inspect the header on both **small** (mobile, e.g., 375px–414px) and **large** (desktop, e.g., 1280px–1920px) viewports in light and dark mode. Verify:
  - The CrewKube logo stays vertically centered, properly aligned with the site title/nav bar, and never clips, wraps, or overlaps adjacent icons.
  - The 3-dot/overflow menu (and hamburger/search buttons on mobile) aligns cleanly on the right edge with consistent spacing and clickable tap targets (at least 40×40px on mobile).
  - No horizontal scrollbar or header overflow appears when resizing between mobile, tablet (~768px), and desktop breakpoints.
  - Opening the 3-dot menu renders the dropdown completely inside the viewport without clipping off the right or bottom edge.
- **R12 Opaque background on scroll:** Give the header a solid opaque background matching the theme surface color (e.g., `background-color: var(--md-default-bg-color)` or your theme's light/dark surface token, **no low opacity / transparency**), plus a subtle bottom border or shadow when scrolled and a high `z-index` (e.g., `>= 100`) so page text, code blocks, and SVGs never bleed through or overlap behind/over the header. (If using `backdrop-filter: blur(...)`, keep background opacity at least `0.95` or drop the blur for a solid fill.)

## Structure

### Tiers (R1)

Three tiers, the same as the capability levels (Figure 1.3). Every page and reference entry names its tier; optional ones also name what they need and what you get without them.

| Tier | Needs | Kinds and features |
|---|---|---|
| **Core** | The chart only | `Agent`, `ModelProvider`; interfaces (synchronous, decisions), callers, the gate, the built-in runner, the model gateway |
| **Built in** | Nothing more | `Skill`, `ToolProvider`, tools (services, peer agents, MCP, A2A), guardrails, limits and budgets, asynchronous runs (`AgentRun`), `Flow` (built-in engine), `AgentTrigger`, `AgentPolicy`, `AgentProfile`, `InterfaceContract`, `AgentEvaluation`, `Application`, the egress gateway, A2A and MCP adapters, the dashboard |
| **Integrations** | One external system each | `StateStore` with Redis or PostgreSQL (sessions, streaming turns, `AgentMemory`, `AgentKnowledge`, the durable run store), S3 (artifacts), KEDA (`OnDemand`), Knative Eventing or Argo Events (events), Argo Workflows (`engine: argo`), Prometheus and Grafana (metrics, dashboards), an OpenTelemetry collector (traces), an OIDC issuer (callers outside the cluster, verified users), a custom runner image |

### Concept-to-reference map (R5)

| Concept page | Reference pages |
|---|---|
| Overview | — |
| Agent | Agent |
| Models | ModelProvider |
| Interfaces | Agent (interfaces), InterfaceContract, HTTP API |
| Tools | Agent (tools), ToolProvider |
| Skills | Skill |
| Gate | HTTP API, Telemetry |
| Runner | Custom runners (runtime contract) |
| Security | Agent (callers), HTTP API (headers) |
| Policies and profiles | AgentPolicy, AgentProfile |
| Runs and events | AgentRun, AgentTrigger, HTTP API (runs) |
| State and memory | StateStore, AgentMemory, AgentKnowledge |
| Flows | Flow and FlowRun |
| Evaluation | AgentEvaluation |

### Reader paths

| Reader wants to | Path |
|---|---|
| Try it in five minutes | Home → Getting started 1–4 |
| Build a first application | Getting started → a blueprint → the guides it links |
| Operate it in production | Guides: production checklist, monitoring, backup, troubleshooting |
| Look up a field | Reference, grouped like the concepts |

### Navigation

```text
Home
Getting started   Why CrewKube?, then one page per step: 1 Prerequisites, 2 Install, 3 First agent, 4 Call it,
                  5 Typed interface, 6 Add a tool, 7 Next steps
Guides            Use a hosted model, Add a skill, Production checklist, Troubleshooting, Back up and restore,
                  Upgrade, Uninstall
Concepts          Overview, Agent, Models, Interfaces, Tools, Skills, Gate, Runner, Security, Policies and profiles,
                  Runs and events, State and memory, Flows, Evaluation, Design principles
Blueprints        Overview, then one page per blueprint, grouped: Start here, Customers and sales,
                  Engineering and operations, Documents and content, Business processes, Patterns
Reference         Overview; Core, Built in, Integrations (one page per kind, the same tiers as the concepts);
                  APIs and tools (HTTP API, Custom runners, Errors and conditions, Telemetry, kubectl crewkube,
                  API versioning, Coding assistants)
Community         Overview, Contributing, Security policy, Release notes, Roadmap
```

Moved pages keep their old URL as a redirect.

## Site design

### Visual design

- Brand palette: navy `#0b1a4a` header text, blue `#0035fa` links and buttons, mint `#0ee699` accents; white header in light mode, the dark surface in dark mode.
- Inter for text, JetBrains Mono for code, both self-hosted (no third-party requests).
- Landing page: the full-height hero with the hexagon scene, then value cards, a quick look (ModelProvider and Agent, deploy and call tabs), the architecture (Figure 1.1), blueprints, and where it stands.
- Sidebar icons for every page (Lucide), numbered figures with captions, diagrams in the docs style.
- Tables, admonitions, and code blocks keep the theme's styles in the brand colors; no custom components.
- The hero badge, title, and lead are the front matter of `docs/index.md` and stay as the user wrote them.

### Header

- The header is solid (`--md-default-bg-color`, no blur), so text and diagrams never show through it while scrolling (R12). The landing page keeps a transparent header over the hero until the reader scrolls past it.
- On phones (below 45em) the wordmark is 1.25rem high and the menu button sits on the left edge, so the wordmark, the menu, the theme toggle, and search fit at 375px (R11). Every header button is 2.4rem (48px), above the 40px tap target.

### Pages

- The tier line under each concept title is a small mint badge (`.ck-tier`), so readers see at a glance whether a page is Core, Built in, or an Integration (R1).
- The landing page has a Blueprints section: four cards and a link to all.

### Release notes and versions

- `CHANGELOG.md` starts at the first public release (its `Unreleased` section becomes that version's) and is the site's Release notes page. The release workflow takes the draft release's notes from the version's section, and falls back to GitHub's generated notes without one.
- Versioned docs (user 2026-12-30, from v0.6 on, not only at the public release): one version per minor release under `/<major.minor>/`, the newest release also at the root (built without a version, so URLs stay stable), `main` under `/dev/` once it describes the next release, a version selector in the header from `versions.json` (Zensical's mike provider). Process: [0010 §4a](0010-release-process.md#4a-docs-versions).
- Apps on the site (user 2026-12-31): CrewKube stays at the root (`/`, `/<X.Y>/`; not `/core/`: 37 files outside `docs/` and the released 0.6.0 link to root paths, Pages has no redirects, and "Core" is already a concept tier). Each app built on CrewKube gets `/<app>/` with the same layout inside (`/<app>/`, `/<app>/<X.Y>/`, `/<app>/dev/`, its own `versions.json`), first `/crewkubeops/`. Small use cases stay under Blueprints. Separate pipelines: each repository publishes only its own folder into `crewkube/website` (`hack/publish_docs.py` with the app as fifth argument; a folder with its own `versions.json` is an app's and CrewKube's pipeline keeps it), each with its own deploy key, a push retried after a rebase when another pipeline published first, and no pipeline triggers another. The home page gets a "CrewKube apps" section and the header an item linking to them. An app's docs reuse CrewKube's theme without a copy (open: how, e.g. a pinned checkout of `overrides/` and the assets).
- Naming (user 2026-12-31): **Blueprint** = a minimal use case in this repository (YAML and an e2e test, a page under Blueprints); **App** = a mature one with its own repository, versions, and docs folder, such as CrewKubeOps. Apps are named `CrewKube<Domain>` with the CrewKube mark, one family rather than separate brands, and get a name only when mature; each name gets a trademark and domain check. Not "Crew" (CrewAI's term) or "Solution".
