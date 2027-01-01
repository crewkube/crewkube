# 0011: WebGateway

| | |
|---|---|
| **Status** | Draft: requirements and architecture. Planned for CrewKube v0.8 (user 2026-12-31), after CrewKubeOps 0.1 ([0012](0012-crewkubeops.md)) has shown what it needs; no implementation plan yet |
| **Applies to** | A new, optional namespaced kind `WebGateway`; the gate binary gets a `web` mode; StateStore gets a purpose |

## 1. Problem

A web application built on CrewKube agents, such as a UI for incident management, needs more than the agents: a browser sign-in, a session cookie, roles, and one place that routes the browser's API calls to agents and to the app's own services. Today every team builds this part itself, with an OIDC proxy, a back end for front end (BFF), and glue that turns the browser's user into a CrewKube user context. Getting it wrong exposes agents to the internet with the user's tokens in the browser.

CrewKube already has most of the pieces on the agent side:

- OIDC issuers in the Helm value `userIssuers` (name, issuer, audience, usernameClaim, groupsClaim); the gate verifies their tokens (`Crewkube-User-Token`) and admits outside callers with `allowedCallers[].issuer`.
- A trusted front end: a caller with `assertsUser: true` passes the user to agents (`Crewkube-User`, `Crewkube-User-Issuer`), and group sessions (`session.owner: caller`) exist for it.
- StateStore (Redis or PostgreSQL) for state with a purpose.
- Generated gateways from the gate binary: the model gateway and the egress gateway.

What is missing is the browser-facing part. This proposal adds it as one optional kind.

## 2. Goals and non-goals

Goals:

- G1 **Optional.** Nothing changes for a cluster that creates no WebGateway: no Pods, no routes, no state. Agents and their API are unchanged.
- G2 **The browser never holds a token that reaches an agent.** It holds one session cookie; tokens stay in the gateway.
- G3 **Agents see a verified user,** as with any trusted caller, so sessions, memory partitions, and audit work per user without new agent fields.
- G4 **One YAML resource** for sign-in, sessions, roles, and routes of one web application.
- G5 **Reuse:** the gate binary, `userIssuers`, StateStore, the operator's NetworkPolicies and Pod security.

Non-goals (the five points of the 2026-12-31 discussion):

1. **Not inside Application, but shown with it** (user 2027-01-01, after weighing an optional `Application.spec.web`). A separate kind because:
   - RBAC grants kinds, not fields: a cluster admin can let every team edit `applications` but only some create `webgateways`, the first CrewKube part reached from the internet;
   - one application can have several web entries (a portal and an admin UI with other issuers, origins, or roles), and a gateway also routes to services and agents outside any Application;
   - Application only groups agents and never creates workloads ([0001](0001-architecture.md) §2), which keeps it harmless and order-free.

   So that it still reads as part of the app: a WebGateway joins an Application with `spec.applicationRef`, as Agents do; the Application's status lists its web entries (name, URL, Ready); the docs present it on the Application concept page as "Give your application a web entry", not as a concept of its own.
2. **The BFF only.** CrewKube builds the part only it can do well: OIDC sign-in, the cookie session, roles to routes, the user context and caller identity toward agents. Everything else is left to existing tools.
3. **No front-end hosting.** A front end is an ordinary Deployment and Service (nginx and static files, or a server-rendered app). The WebGateway routes `/` to its Service; it has no `image` field. For rapid development the docs show a front-end example (an nginx Deployment with the static files), first in CrewKubeOps ([0012](0012-crewkubeops.md)).
4. **No TLS, domains, or ingress.** Gateway API or Ingress exposes the WebGateway's Service; certificates come from where they come today. No identity provider either: Keycloak and others stay the provider, CrewKube is only an OIDC client.
5. **Coarse authorization only.** Roles per route, from an OIDC claim. Which incident a user may see is the app's own logic. Routes to services are a plain pass-through with a role check, not an API gateway: no rate limiting, rewriting, plugins, or transformations.

## 3. Requirements

| # | Requirement |
|---|---|
| W1 | Sign-in with the OIDC authorization code flow and PKCE as a confidential client; `state` and `nonce` checked; the issuer is a `userIssuers` entry by name, so the operator's key fetching and the gates' trust are the same |
| W2 | The client ID and secret come from a Secret annotated `crewkube.com/usable-by: webgateway/<name>`, as every other Secret reference |
| W3 | One session cookie: `__Host-` prefix, `Secure`, `HttpOnly`, `SameSite=Lax`, a random 256-bit ID; idle and absolute timeouts; nothing else in the browser |
| W4 | Sessions live in a StateStore with a new purpose `webSessions` (Redis or PostgreSQL); tokens in a session are encrypted with a key from a Secret, so the store alone does not reveal them |
| W5 | Access tokens refreshed server-side with the refresh token; a failed refresh ends the session |
| W6 | Sign-out ends the session in the store and, when the issuer offers it, OIDC RP-initiated logout |
| W7 | CSRF: unsafe methods (anything but GET, HEAD, OPTIONS) need an `Origin` that matches the gateway's configured origin; requests without the cookie get `401`, with a sign-in redirect only for top-level navigation |
| W8 | Roles come from a configured claim (default the issuer's `groupsClaim`) and are checked per route; a route without `roles` admits every signed-in user; `public: true` admits anyone, for the front end's static files |
| W9 | Agent routes name the agent, interface, and version; the gateway calls them with its own ServiceAccount token and the verified user (`Crewkube-User`, `Crewkube-User-Issuer`) as a trusted caller; the agent lists the gateway in `allowedCallers` with `assertsUser: true` |
| W10 | Agent sessions: `Crewkube-Session-Id`, `ETag`, `If-Match`, and streaming (`text/event-stream`) pass through; the agent's owner checks still apply, so a session ID from another user is `404 SessionNotFound` |
| W11 | Service routes pass through to a Service of the namespace on a port; the gateway strips every incoming `Crewkube-*` and identity header and adds the user as configured headers; no other changes to requests or responses |
| W12 | The gateway refuses headers and bodies above limits (1 MiB default, as agents), and answers with RFC 9457 problems in CrewKube's error codes |
| W13 | Audit line per request (user, route, status, duration; no payloads), metrics on port 9090, OpenTelemetry traces continued into agents, as the other gateways |
| W14 | Same namespace only: routes, the StateStore, and Secrets are in the WebGateway's namespace |
| W15 | Two replicas and a PodDisruptionBudget by default; state only in the StateStore, so any replica serves any session |
| W16 | `Ready` only when the issuer's discovery, the Secrets, and the StateStore are reachable; conditions name what is missing |

## 4. Architecture

```text
 browser ──HTTPS──> Ingress / Gateway API ──> WebGateway Service
                                                 │  gate binary, web mode, 2 replicas
                                                 ├── /          ──> front-end Service (public)
                                                 ├── /api/...   ──> app Service (roles)
                                                 └── /agents/.. ──> agent Service (roles, SA token + user)
                          OIDC issuer <── code exchange, refresh ┘
                          StateStore (webSessions) <── sessions ┘
```

The operator generates, per WebGateway, as it does for the model and egress gateways:

- a ServiceAccount `webgateway-<name>`, a Deployment of the gate image with `-web`, a Service (port 80 to 8080), a PodDisruptionBudget;
- a ConfigMap with the routes and settings, hot-reloaded like policies (route changes need no rollout);
- NetworkPolicies: ingress from anywhere on 8080 (it is the public entry) and from monitoring namespaces on 9090; egress only to the route targets, the StateStore, DNS, and the issuer (HTTPS, as the model gateway reaches its provider);
- the same restricted Pod security as every generated Pod.

**A request to an agent route:** the gateway finds the session by cookie, checks the role, refreshes the access token if needed, and calls `POST /v1/interfaces/{interface}/{version}` on the agent's Service with its ServiceAccount token (audience `crewkube.com/<namespace>`) and the user headers. The agent's gate checks the caller as for any trusted caller. The browser's body is the agent's input; the agent's output or problem is the response.

**A request to a service route:** the same session and role check, then a plain proxy with the identity headers replaced.

**The front end** is a route like any other, usually `public: true` on `/`.

**Why the gate binary:** it already verifies issuers, speaks the agent protocol, writes the audit line, metrics, and traces, and has the Redis and PostgreSQL stores. The web mode adds the OIDC client, the cookie session, and the router.

## 5. API sketch

```yaml
apiVersion: crewkube.com/v1beta1
kind: WebGateway
metadata:
  name: crewkubeops
  namespace: incidents
spec:
  origin: https://ops.example.com          # W7; also the redirect URI's base
  authentication:
    issuer: login                          # a userIssuers entry
    clientSecretRef: {name: oidc-client}   # keys clientID, clientSecret; usable-by webgateway/crewkubeops
    rolesClaim: groups                     # default: the issuer's groupsClaim
    scopes: [openid, profile, email, groups]
  applicationRef: {name: crewkubeops}      # optional: shown in the Application's status
  session:
    storeRef: valkey                       # a StateStore serving webSessions
    encryptionKeyRef: {name: web-session-key, key: key}
    idleTimeout: 30m
    maxAge: 12h
  routes:
    - path: /
      serviceRef: {name: frontend, port: 80}
      public: true
    - path: /api/incidents
      serviceRef: {name: incident-service, port: 8080}
      roles: [operator]
    - path: /api/investigate
      agentRef: {name: investigation-agent, interface: investigate, version: v1}
      roles: [operator, administrator]
status:
  conditions: [...]                        # Ready, IssuerReachable, StoreReachable, RoutesResolved
  url: https://ops.example.com
```

The agent admits the gateway:

```yaml
spec:
  interfaces:
    - name: investigate
      version: v1
      allowedCallers:
        - webGateway: crewkubeops      # new caller type, the ServiceAccount webgateway-crewkubeops
          assertsUser: true
```

Paths match by longest prefix; an agent route accepts only `POST` to the path itself (and `GET` for its runs, if async is allowed later, an open question).

## 6. Security

The WebGateway is the first CrewKube component meant to be reached from the internet. Before it is built, [0008](0008-threat-model.md) gets a section for it, and it needs an outside review before it is called stable. Threats to cover at least: session fixation and theft (W3, rotation on sign-in), CSRF (W7), open redirects (only same-origin return URLs after sign-in), token leakage (W2, W4, no tokens in logs or audit), header spoofing toward services and agents (W11; agents trust the user only from a caller with `assertsUser`), role confusion (claims read only from the verified ID or access token), and a compromised gateway (its ServiceAccount reaches only the agents that list it, its NetworkPolicy only its route targets).

## 7. Relation to existing parts

| Part | Change |
|---|---|
| Agent `allowedCallers` | A new caller type `webGateway: <name>` (or the existing `serviceAccount: webgateway-<name>`, open question O1) |
| StateStore | A new purpose `webSessions` |
| Helm `userIssuers` | Unchanged; reused by name |
| Gate binary | A `-web` mode |
| Application | `status.webGateways`: each member WebGateway's name, URL, and readiness (joined by the WebGateway's `spec.applicationRef`); `Ready` also needs them ready. Still creates nothing |
| Chart | The CRD; the operator's RBAC for the generated objects |

## 8. Open questions

- O1 A new caller type `webGateway`, or the existing `serviceAccount` field with the generated name. A type is clearer in `kubectl get` and checks that the gateway exists; the field needs no API change.
- O2 Forward the user's token to agents (`Crewkube-User-Token`, so agents verify the user themselves and pass it to peers) instead of, or in addition to, `assertsUser`. It needs the token's audience to match the issuer's `audience`.
- O3 Async runs through the gateway: `Prefer: respond-async` and `GET /v1/runs/{id}` pass through (the run belongs to the user), or only synchronous calls and streams.
- O4 Generate a Gateway API `HTTPRoute` when `spec.parentRefs` is set, or leave exposure entirely to the user.
- O5 The name: `WebGateway` (chosen 2026-12-31) against alternatives such as `Portal`; not "Application Gateway" (Azure) or "agentgateway" (Solo).
- O6 Before this kind: a blueprint with the same use case built from existing parts (the user's own BFF as a trusted caller, oauth2-proxy or a Gateway API route), to test the demand and to compare against.
