# Threat model

What CrewKube protects, from whom, how, and what is left to the cluster operator. Written for the v0.6 security step ([implementation-v0.6.md](implementation-v0.6.md) step 4). Update it with every change to a trust boundary.

## Assets

| Asset | Where it lives |
|---|---|
| Model provider keys, tool credentials | Secrets, mounted only into the model gateway, the egress gateway, or the gate (never the runner) |
| Caller and user identity | Projected ServiceAccount tokens, verified user tokens (OIDC), issuer bearer tokens |
| Run payloads: input, output, tool results | Gate memory; async runs in the run store (AgentRun status or PostgreSQL) |
| Sessions, memory, knowledge | StateStore (Redis or PostgreSQL), one ACL prefix and index per namespace |
| Artifacts | StateStore of type s3, key prefix per namespace |
| Agent configuration | Agent and related resources, ControllerRevisions, generated ConfigMaps |
| The cluster itself | The operator's ClusterRole; agent Pods must never widen anyone's access |

## Actors

| Actor | Trust |
|---|---|
| Platform admin | Installs the chart, holds cluster-admin. Trusted. |
| Agent author | `crewkube-author` in a namespace: writes Agents and related kinds. Trusted for the namespace, never beyond it: every Secret reference is checked against the author (SubjectAccessReview) and the `crewkube.com/usable-by` annotation. |
| Caller | A workload or user with a token. Trusted only for the interfaces `allowedCallers` admits. |
| End user | Named by a caller with `assertsUser: true`, or by a verified token. Trusted only through that caller or issuer. |
| Model | Untrusted output: it chooses tool calls and writes text. Prompt injection is assumed. |
| Runner | Untrusted code in the Pod (custom runners, coding agents): loopback only, no credentials, every outbound call through the gate with a per-run execution token. |
| Tool server, peer agent, outside A2A or MCP server | Untrusted answers: checked against the tool's output schema and guardrails. |
| Anyone else on the network | Untrusted. |

## Trust boundaries and their controls

| Boundary | Threat | Control | Tested by |
|---|---|---|---|
| Caller → gate | Spoofed caller, replayed or wrong-audience token | Local JWKS verification of audience `crewkube.com/<namespace>` and expiry, TokenReview fallback, `allowedCallers` per interface version | gate unit tests (invalid tokens), e2e Authorization rows |
| Caller → gate | Malformed or oversized input | Body limit, JSON Schema 2020-12 input check, one JSON value only, RFC 9457 errors | `FuzzPublic`, schema unit tests |
| Caller → gate | Forged user | `Crewkube-User` only from callers with `assertsUser`; verified tokens checked against issuer keys the operator fetched | e2e Verified user, User context |
| Caller → gate | Denial of service | Per-replica concurrency, bounded queue, 429/503 with Retry-After, run deadlines, distributed budgets | backpressure unit tests, e2e Budgets |
| Gate → runner | Runner escapes the gate | Runner listens on loopback; ingress NetworkPolicy admits only gate ports; the runner holds no credentials | e2e runner bypass, NetworkPolicy specs |
| Runner/model → tools | Model calls a tool it may not, or with bad arguments | Tool list from the Agent; arguments checked against the tool's input schema; execution token per run; budgets; approvals; guardrails on tool results | gate unit tests, e2e Tools, Approvals |
| Runner → models | Key theft, unbounded spend | Keys only in the model gateway; gate token audience `crewkube.com/<ns>/model-gateway`; model allowlist (AgentPolicy); token and cost budgets; provider-run tools refused unless listed | e2e Model gateway, Provider-run tools |
| Agent Pod → network | Exfiltration, SSRF | Egress NetworkPolicy: DNS, the API server, declared destinations; outside hosts only through the egress gateway with its host allowlist and private-network refusal | e2e Egress, gateway egress spec |
| Agent → agent | Call loops, budget amplification | Call chain with cycle refusal, depth budget, equal share of the remaining budget, child-reported use | e2e Budgets, No cycles |
| Gate → stores | Cross-tenant reads | Per-namespace ACL user and key prefix (Redis), schema and role (PostgreSQL), key prefix (S3); `StoreNotIsolated` check every 10 min; partitions set by the gate, never by the model | e2e State store, Memory |
| Gate → artifacts | Reading another caller's artifact | Reference must name the namespace in four plain segments, match the stored metadata exactly, and belong to the caller and user | `FuzzArtifactReference`, artifact unit tests, e2e Artifacts |
| Author → cluster | Using a Secret the author may not read, privilege escalation through generated objects | SubjectAccessReview on every Secret reference, `usable-by` annotation, operator-owned ServiceAccounts, Roles the API server refuses to widen | envtest, e2e refused-apply specs |
| Operator | Over-broad access | ClusterRole without Secret writes; Secret watches metadata only, data read uncached for store probes; RBAC bind only on named ClusterRoles | kind e2e (envtest runs as admin, so a missing or extra verb shows only there) |
| Supply chain | Vulnerable dependency or image | govulncheck in CI and release; Trivy image scan in the release (fails on a fixed high or critical); signed images and chart, SBOM and provenance | release workflow |

## Findings of the v0.6 security step

| # | Finding | Severity | Resolution |
|---|---|---|---|
| S1 | A body with a stray `}` or `]` after the JSON value passed the gate's input check; the runner refused it, so the caller got 500 `Internal` instead of 400 `InvalidInput` (found by `FuzzPublic`). The same check guards tool arguments, MCP arguments, and outputs. | Medium | Fixed: `schema.Validate` accepts only the end of the data after the value |
| S2 | An artifact reference with `.`, `..`, or an empty agent or run segment passed `keyOf`; S3 keys are literal, but a store that resolves segments could map it to another object (found by `FuzzArtifactReference`) | Low | Fixed: every segment after the namespace must be a plain name |
| S3 | `klauspost/compress` v1.19.2 (CVE-2026-116591, zstd denial of service) in the operator and gate images; govulncheck did not report it (not reachable), Trivy did | Low | Fixed: v1.20.2; the release now scans the images |
| S4 | The call chain keeps its first 64 entries, so a caller that pads it can hide an earlier visit and pass cycle detection | Low | Accepted: a direct caller can always start a new chain; the depth budget bounds every call tree, so cycle detection is a safety net, not a security control |
| S5 | DNS stays open to every agent Pod: a custom runner that executes code can leak data through lookups | Low | Accepted and documented: the built-in runner executes no code; for coding runners the cluster's DNS policy (or a filtering resolver) is the control |
| S6 | Caller token verification on a managed cluster (B2) | — | Open: needs a managed cluster (EKS, GKE, or AKS); waits for the user |

## Left to the cluster operator

- A CNI that enforces NetworkPolicy; without it, the network boundary does not exist. The operator cannot detect this, so the install page says it.
- Protecting etcd and Secrets at rest; CrewKube never stores keys anywhere else.
- Node isolation for runners that execute code: a RuntimeClass (gVisor, Kata) through `workload.runtimeClassName` and AgentPolicy `runtime`.
- Who may hold `crewkube-author`, and the trusted OIDC issuers in Helm values.
