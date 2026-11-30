# Security

Crewkube is secure by default: every agent has its own identity, every call is checked at the destination, and nothing is open unless declared.

| Area | Design |
|---|---|
| Workload identity | Each agent gets its own ServiceAccount. The default token is not automounted. |
| Caller authorization | Callers send a ServiceAccount token issued for the target agent. The destination verifies it and checks the caller against the interface's `allowedCallers`. Unlisted callers are rejected. |
| Revocation | Removing a caller from `allowedCallers` revokes access without touching the caller. |
| Native tools | The built-in runner has no file or shell tools. For custom runners that have them, they are denied unless listed in `policy.nativeTools`. |
| Pod hardening | Non-root, read-only root filesystem, no privilege escalation, dropped capabilities, read-only skill mounts. |
| Network | A default-deny egress NetworkPolicy that allows only the model endpoint and declared targets, where the platform supports it. |
| Prompt injection | Tool and peer outputs are treated as untrusted input. Destination authorization and bounded delegation depth limit what an injected instruction can reach. |
| Secrets and telemetry | Secret values stay out of resources, status, and logs. Prompts and tool payloads stay out of default telemetry. |

## Example

```yaml
interfaces:
  - name: summarize
    version: v1
    allowedCallers:
      - agent: triage            # a peer agent
      - serviceAccount: ops-cron # an ordinary workload
```

Only `triage` and workloads running as `ops-cron` can call `summarize`. Every other caller is rejected.
