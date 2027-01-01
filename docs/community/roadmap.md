# Roadmap

## Now: v0.7, the first public release

The API is `crewkube.com/v1beta1`: within it, releases only add fields and kinds ([API versioning](../reference/versioning.md)). Everything in these docs works in the current release, with the [integrations](../concepts/index.md#core-and-optional) a feature names.

## Planned: v0.8, web applications

A new, optional kind, `WebGateway`, for web applications built on agents, such as a UI for incident management. It signs users in with OIDC, keeps their session in a cookie and a [state store](../reference/statestore.md), checks roles per route, and routes the browser's calls to agents and to the application's own services. The browser never holds a token for an agent: agents see the gateway as a trusted caller and the signed-in user as the user context. It joins an [Application](../reference/application.md), so the application's status shows its web entry, and it stays optional: a cluster without a `WebGateway` runs nothing new. TLS, domains, and the identity provider stay with the tools you use today.

## Next: `crewkube.com/v1`

The API becomes `v1` once teams outside the project have installed and run it, and their feedback shows it can stay as it is. Until then, releases keep `v1beta1` and add what that feedback asks for. [Tell us](index.md) how you use it.

## Candidates

Ideas that wait for a use case that needs them:

- Event sources for `AgentTrigger`, beyond schedules
- A shared skill catalog that agents in other namespaces can use
- Reusable agent packages distributed through Helm, OCI, or Git
- An in-cluster dashboard with sign-in
