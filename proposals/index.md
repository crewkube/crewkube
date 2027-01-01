# Proposals

Design proposals and implementation plans for CrewKube. Tracked in this repository and public with it from the launch, but never published on the site; their history before the launch is removed and the files start from one commit ([implementation-v0.7.md](implementation-v0.7.md) D1).

## Design proposals

Larger changes to CrewKube start as a numbered design proposal. Each proposal states the problem, the design, and the decisions still open.

| Number | Title | Status |
|---|---|---|
| [0001](0001-architecture.md) | Architecture: the whole design, its roadmap (§12), acceptance criteria (§13), and the one list of open decisions (§14) | Accepted, living |
| [0002](0002-runtime-contract.md) | Runtime contract | Accepted, contract 1.0 |
| [0003](0003-resource-kinds.md) | Resource kinds for tools, state, triggers, contracts, and profiles | Accepted, implemented |
| [0004](0004-agent-evaluation.md) | AgentEvaluation: datasets, assertions, and thresholds against a candidate instance | Decided |
| [0005](0005-flow-details.md) | Flow details: approvals, the HTTP endpoint, user context, the Argo adapter | Decided |
| [0006](0006-feature-overview.md) | Feature overview: one page summarizing the design | Reference |
| [0007](0007-use-cases.md) | Use cases: where CrewKube can act, for the vision, marketing, and new blueprints | Reference |
| [0008](0008-threat-model.md) | Threat model: assets, actors, trust boundaries, findings | Living |
| [0009](0009-docs-and-site.md) | Docs and site: constraints, requirements R1–R12, the docs structure, the site design | Built in v0.6 |
| [0010](0010-release-process.md) | Release process: what a release is, before the tag, the workflow, failures, proposed additions R1–R8 | Accepted (§1–4a) |
| [0011](0011-web-gateway.md) | WebGateway: an optional kind for web applications on agents (OIDC sign-in, cookie sessions, roles, routes); requirements and architecture | Draft, CrewKube v0.8 |
| [0012](0012-crewkubeops.md) | CrewKubeOps: a reference application for incident investigation and remediation, built on CrewKube | Draft, CrewKubeOps 0.1 (own repository) |

Process:

1. Open an issue describing the problem and the use case.
2. Write the proposal as `proposals/NNNN-short-title.md`, using the next free number.
3. Discuss it in a pull request until it is accepted or rejected.
4. Decisions taken on it go into 0001 §14 (the one numbered list) and into the sections they change.

## Implementation plans

One plan per release, named after the release, never after an API version: `implementation-vX.Y.md` (the API version, such as `crewkube.com/v1beta1`, is independent of the release number).

| Release | Theme | Plan |
|---|---|---|
| v0.1 | Production-oriented foundation; also the development cycle, test levels, and definition of done every later plan follows | [implementation-v0.1.md](implementation-v0.1.md) |
| v0.2 | Distributed agent applications | [implementation-v0.2.md](implementation-v0.2.md) |
| v0.3 | Interoperability and conversation | [implementation-v0.3.md](implementation-v0.3.md) |
| v0.4 | State and governance | [implementation-v0.4.md](implementation-v0.4.md) |
| v0.5 | Reaching outside the cluster | [implementation-v0.5.md](implementation-v0.5.md) |
| v0.6 | Stable platform, API `crewkube.com/v1beta1`; after the tag, the docs, diagrams, and site | [implementation-v0.6.md](implementation-v0.6.md) |
| v0.7 | Going public: repository cleanup and launch | [implementation-v0.7.md](implementation-v0.7.md) |
| v0.8 | The 0.7.1 fixes from CrewKubeOps, then web applications (WebGateway) | [implementation-v0.8.md](implementation-v0.8.md) |

How a plan is made and kept:

1. **When:** after the previous release is tagged, before the first step of the next one. Work that changes no shipped code after a tag (docs, plans) has no release of its own: it goes into the plan of the last release, as a section after its results. The scope comes from 0001 §12 and the open items of the previous plan.
2. **Contents**, in this order: the scope in one paragraph; the outline it started from, if any; a review of the previous release (quality, findings `F1…`, gaps `A1…`); the decisions the user takes before the first step (`D1…`, recorded afterwards in 0001 §14); the steps (`#`, step, what it builds, the tests it adds); the risks; the results.
3. **While it runs:** every step passes `make check` and a full e2e before it is pushed (the v0.1 development cycle); its row in **Results** is filled in when it is pushed, with what was built, what was found, and the tests.
4. **Done:** the release is tagged per [0010](0010-release-process.md), and its last Results row names the release and the test runs. Later changes to the release go into the next plan, not this one.

External architecture reviews (three on 2026-12-03, one on 2026-12-11) shaped the design; the proposals record what changed after them. The reviews themselves are not part of the repository.
