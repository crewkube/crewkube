# Security

Crewkube is secure by default: every agent has its own identity, every call is checked at the destination, every request is isolated, and nothing is open unless declared.

| Area | Design |
|---|---|
| Workload identity | Each agent gets its own ServiceAccount. The default token is not automounted. |
| Caller authorization | Callers send a ServiceAccount token issued for the target agent. The destination verifies it and checks the caller against the interface's `allowedCallers`. Unlisted callers are rejected. |
| Revocation | Removing a caller from `allowedCallers` revokes access without touching the caller. |
| End-user identity | A call can carry a `userContext` with the end user's username. It is accepted only from callers allowed to assert users, passed unchanged to tools and peer agents, and kept out of the prompt. |
| Request isolation | Requests are independent: no memory, files, or caches with user data carry over, and concurrent requests cannot see each other's data. |
| Native tools | The built-in runner has no file or shell tools. For custom runners that have them, they are denied unless listed in `policy.nativeTools`. |
| Pod hardening | Non-root, read-only root filesystem, no privilege escalation, dropped capabilities, read-only skill mounts. |
| Network | A default-deny egress NetworkPolicy that allows only the model endpoint and declared targets, where the platform supports it. |
| Prompt injection | Tool and peer outputs are treated as untrusted input. Destination authorization and bounded delegation depth limit what an injected instruction can reach. |
| Secrets and telemetry | Secret values stay out of resources, status, and logs. Prompts, tool payloads, and usernames stay out of default telemetry. |

## Example

```yaml
interfaces:
  - name: summarize
    version: v1
    allowedCallers:
      - agent: triage            # a peer agent
      - serviceAccount: ops-cron # an ordinary workload
      - flow: incident-report    # a flow
```

Only `triage`, workloads running as `ops-cron`, and the `incident-report` flow can call `summarize`. Every other caller is rejected.

## User context

Applications often call an agent on behalf of many users. The caller passes the user along, so the agent's tools can return only that user's data:

```json
{
  "input": { "orderId": "ORD-2031" },
  "userContext": { "username": "alice" }
}
```

A username alone could be claimed by anyone, so the agent accepts it only from callers you mark with `assertsUser`:

```yaml
interfaces:
  - name: answer
    version: v1
    requireUserContext: true       # calls without a user are rejected
    allowedCallers:
      - serviceAccount: shop-api
        assertsUser: true          # has logged the user in; may name them
      - serviceAccount: nightly-job  # may call, but not on a user's behalf
```

The agent passes the user context unchanged to every tool and peer agent, and each tool decides what that user may see. The username never enters the model prompt, so a prompt injection cannot change it. Verified user tokens are planned as a second, stricter level.
