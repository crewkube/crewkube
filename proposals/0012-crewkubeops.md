# 0012: CrewKubeOps

| | |
|---|---|
| **Status** | Draft: requirements and architecture. Its own repository and version numbers (user 2026-12-31): 0.1 on CrewKube v0.7, 0.2 with the WebGateway of CrewKube v0.8 ([0011](0011-web-gateway.md)) |
| **Applies to** | The CrewKube side of CrewKubeOps, a reference application in its own repository; the CrewKube changes it needs come as their own proposals or plan steps |

## 1. What it is

CrewKubeOps is incident investigation and remediation for Kubernetes, built as a reference application on CrewKube in its own repository, `crewkube/crewkubeops`. Its goals, requirements, modules, and architecture live there once (`docs/architecture.md`, D3); this proposal keeps only the CrewKube side: what CrewKube should learn from it and the decisions taken here.

Why it exists for CrewKube: the blueprints each show a few features in a few files, and nobody has yet built a whole application on CrewKube (a UI, a deterministic back end, several agents, a Flow, approvals, outputs into other systems) and run it for weeks. CrewKubeOps is that test; every CrewKube gap it finds becomes an issue or a plan step in CrewKube, not a workaround in CrewKubeOps.

## 2. What CrewKube should learn from it

These are the questions CrewKubeOps 0.1 answers for CrewKube, before CrewKube v0.8; each answer becomes an issue, a plan step, or a decision:

- Approval on behalf of a signed-in user, recorded in the FlowRun (O1).
- Whether a Flow's limits (20 steps, 256 KiB output, no loops) fit a real investigation.
- Whether small models classify reliably, and what a hosted model costs per incident.
- What the WebGateway ([0011](0011-web-gateway.md)) must do, measured against the OIDC proxy and the Incident API's own BFF code (0011 O6).
- How long investigations take, and where the time goes.

## 3. Decisions

- D1 Its own repository (user 2026-12-31), `crewkube/crewkubeops` (created by the user 2026-12-31, private): it consumes released CrewKube exactly as an adopter does.
- D2 Its own version numbers (user 2026-12-31): 0.1 on CrewKube v0.7, 0.2 with the WebGateway of CrewKube v0.8; CrewKube's patch releases stay fixes only.
- D3 No duplicate information (user 2026-12-31): CrewKubeOps documents only itself and links to crewkube.com for every CrewKube concept, kind, and field; CrewKube's docs link to CrewKubeOps as a blueprint and never describe its internals. Once the repository has its architecture document, this proposal keeps only what CrewKube must learn from it (§2) and points there for the rest: done 2026-12-31.
- D4 Modular (user 2026-12-31): each part is its own module: investigation agents, classifier, specialists (one module each, so a new specialist is a new folder), the Flow, the Incident API, the UI, and stand-ins for kind; each module deploys on its own with Kustomize and is wired to the others only through CrewKube interfaces and the Incident API's REST API.
- D5 A mature blueprint of CrewKube (user 2026-12-31): built only on released CrewKube, with its own end-to-end tests on kind, and listed among the blueprints on crewkube.com with a link to its repository.
- D6 The UI uses Vue.js and a Tailwind admin UI (user 2026-12-31), in TypeScript; the template, if one is used, needs a licence compatible with Apache 2.0.
- D7 Site and naming (user 2026-12-31, [0009](0009-docs-and-site.md)): CrewKubeOps is a CrewKube **App**; its docs at `crewkube.com/crewkubeops/` (`/crewkubeops/dev/` until 0.1 is released), published by its own pipeline into its own folder only.

## 4. Open questions

- O1 Approval for a signed-in user: the Incident API approves as itself (what 0.1 does, see its architecture), Kubernetes impersonation (the Incident API impersonates the operator; needs `impersonate` RBAC and operators as Kubernetes users), or a CrewKube change that lets a trusted approver name the user it approves for.
