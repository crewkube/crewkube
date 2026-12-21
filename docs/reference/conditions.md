# Condition reasons

Agent:

| Reason | Condition | Meaning |
|---|---|---|
| `Ready` | `Ready` | The agent accepts calls. |
| `LastConfiguration` | `Ready` (True) | The agent serves its last valid configuration; `ResolvedRefs` says what is wrong with the current spec. |
| `NoAllowedCallers` | `Ready` | Deployed, but no interface has an allowed caller. |
| `RollingOut`, `Available` | `WorkloadReady` | The Deployment is rolling out, or all replicas are available. |
| `ModelProviderNotFound`, `ModelProviderNotReady`, `ModelProviderAccessDenied` | `ResolvedRefs` | The ModelProvider is missing, not ready, or does not admit this Agent. |
| `SkillNotFound`, `SkillNotReady`, `SkillsTooLarge` | `ResolvedRefs` | A skill is missing or invalid, or the skills together are too large. |
| `SkillToolMissing` | `ResolvedRefs` | A skill requires a tool the Agent does not declare. |
| `UnsupportedCapability` | `ResolvedRefs` | A skill has scripts, the runner cannot run code, and `ignoreScripts` is not set. |
| `UnsupportedRunner` | `ResolvedRefs` | A runner other than `nano`. |
| `InvalidSchema`, `InvalidLimits` | `ResolvedRefs` | An interface or a limit is invalid. |
| `IncompatibleInterfaceChange` | `ResolvedRefs` | A change would break callers of a deployed version; add a new version instead. |
| `OwnershipConflict` | `Ready` | An object the operator would create already exists and belongs to someone else. |

ModelProvider: `SecretNotFound`, `SecretKeyMissing`, `SecretNotUsable`, `GatewayUnavailable`. Skill: `InvalidSkill`.
