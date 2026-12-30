# Troubleshooting

Start with the resource's status, then the answer's error code, then the logs. Every reason and code named here is listed in [Errors and conditions](../reference/errors.md).

!!! info "What you need"

    `kubectl` access to the agent's namespace; the examples use the `hello` agent in `demo` from [Getting started](../getting-started/index.md).

## First checks

```sh
kubectl get agents                        # READY and REASON of every agent
kubectl describe agent hello              # its conditions and events
kubectl logs deploy/hello -c crewkube-gate | grep '"msg":"audit"' | tail -5
```

| Condition | Means |
|---|---|
| `ResolvedRefs` | The spec is valid, and its ModelProvider, Skills, and tools exist, are ready, and admit this Agent. |
| `WorkloadReady` | The Deployment has rolled out and all replicas are available. |
| `Ready` | The agent accepts calls. |

An invalid spec is never applied. A new agent waits with the reason on `ResolvedRefs` and `Ready`. A running agent keeps serving its last valid configuration: `Ready` stays `True` with the reason `LastConfiguration`, and `ResolvedRefs` says what is wrong with the new spec.

The gate writes one audit line per call: agent, revision, interface, caller, run ID, status, error code, duration, model and tool calls, and the skills loaded, never the input or output.

## The agent does not become ready

| You see | Cause | Fix |
|---|---|---|
| `WorkloadReady` `False`, Pods in `ImagePullBackOff` | The node cannot pull the gate, runner, or a custom runner image. | `kubectl describe pod -l crewkube.com/agent=hello` names the image. Check the registry is reachable from the nodes. An Agent has no pull-secret field: put a custom runner image in a registry the nodes can pull from, or give the nodes the registry credential. |
| `ModelProviderNotFound` | `model.provider` names no ModelProvider in the agent's namespace. | Create it in the same namespace; providers are never shared across namespaces. |
| ModelProvider `SecretNotUsable` | The key's Secret does not allow this provider. | `kubectl annotate secret <name> crewkube.com/usable-by=modelprovider/<provider>` |
| ModelProvider `SecretNotFound`, `SecretKeyMissing` | `credentialRef` names a Secret or key that does not exist. | Check `credentialRef.name` and `.key` against `kubectl get secret <name> -o yaml`. |
| `NoAllowedCallers` | No interface allows any caller. | Add `callers` (without interfaces) or `allowedCallers` on an interface. |
| `InvalidSchema` | An input or output schema is not valid JSON Schema 2020-12. | The condition's message names the field. |
| `IncompatibleInterfaceChange` | The change would break the callers of a deployed interface version, for example a new required input field. | Add a new version such as `v2` next to the old one. |
| `UnsupportedCapability` | The agent uses something its runner does not offer, such as a skill with scripts on the built-in runner. | The message names the capability; see [Runner](../concepts/runner.md). |
| `Failed calling webhook` on `kubectl apply` right after the install | The admission webhook is not serving yet. | Wait a few seconds and apply again. |

## Calls fail

| Answer | Cause | Fix |
|---|---|---|
| `401 Unauthenticated` | No token, an expired one, or one for another audience. | The token's audience must be `crewkube.com/<namespace of the agent>`. Check the projected token's `audience`; a default ServiceAccount token (audience: the API server) is refused. |
| `403 Forbidden` | The caller's ServiceAccount is not in `callers` or the interface's `allowedCallers`. | Add it, with its namespace if it is in another one. |
| `400 InvalidInput` | The input does not match the interface's input schema. | The `detail` names the field, such as `missing property 'body'`. |
| `502 InvalidOutput` | The model's answer did not match the output schema, also after one repair. | Usually a model too small for the schema: simplify the schema, describe the fields in the instructions, or use a larger model. Decisions need less of the model than free-form schemas. |
| `503 ModelUnavailable` | The provider did not answer or refused, for example a model name the key cannot use. | The `detail` carries the provider's own message. After three failures in a row the gate waits (`Retry-After`). |
| `503 Overloaded` | The replica serves `limits.concurrency` calls already. | Retry after `Retry-After`, or raise `concurrency` or `workload.replicas`. |
| `504 DeadlineExceeded` | The call took longer than `limits.budget.maxDuration` (default 60 s). | Raise it, or run the call [asynchronously](../concepts/runs.md). |
| `422 BudgetExceeded` | The call used up its model calls, tool calls, or tokens. | Raise the budget, or give the model clearer instructions so it needs fewer steps. |
| Connection timeout, no answer at all | A NetworkPolicy blocks the path: the caller's Pod or namespace may not reach the agent, or the agent may not reach a tool. | Agents reach only their declared tools. Check `kubectl get networkpolicy` in both namespaces. |

## The agent answers, but not as expected

- **A tool or skill is never used.** Small models often skip them. The audit line's `toolCalls` and `skillsLoaded` show what happened; try a larger model, and name the tool or skill in the instructions.
- **A decision is always `unsure`.** `minConfidence` is above what the model reaches; lower it, or check the model with a few cases in an [AgentEvaluation](../reference/agentevaluation.md).
