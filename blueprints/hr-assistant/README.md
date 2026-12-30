# HR policy assistant

<!-- --8<-- [start:usecase] -->
**Use case.** Answer employees' everyday HR questions on the intranet, such as "How many vacation days do I have left?", with the company's policies and the employee's own data from the HR system, and nobody else's.

**Shows.**

- A user context: the intranet signs the employee in and passes `Crewkube-User`; only a caller with `assertsUser: true` may, and `requireUserContext` refuses calls without it
- The identity reaches the HR system's leave service in the tool call, never the prompt, so no question can make the model look up a colleague
- An output guardrail that blocks answers with IBANs or card numbers
- `maxToolCalls: 2` per question
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/hr-assistant/namespace.yaml) | Namespace `hr` |
| [`leave-service.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/hr-assistant/leave-service.yaml) | ConfigMap `leave-service`, Deployment `leave`, Service `leave` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/hr-assistant/agent.yaml) | ServiceAccount `intranet`, Agent `hr-assistant` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/hr-assistant
kubectl apply -n hr -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n hr wait agent/hr-assistant --for=condition=Ready --timeout=2m
```

Call it as the intranet would, from a Pod, with the employee in `Crewkube-User`:

```sh
TOKEN=$(kubectl -n hr create token intranet --audience crewkube.com/hr)
kubectl -n hr run call --rm -i --restart=Never --image=curlimages/curl:8.11.1 -- \
  -sS http://hr-assistant.hr/v1/interfaces/ask/v1 \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H "Crewkube-User: jane@example.com" \
  -d '{"prompt":"How many vacation days do I have left, and can I carry them over?"}'
```

```json
{"text":"You have 8 days left this year. Up to 5 unused days carry over and must be taken by March 31."}
```

Without `Crewkube-User` the call fails with `UserContextRequired`. The gate's audit line records the user; the default telemetry never does.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=hr-assistant
```

## Adapt it

- Point the tool at your HR system's API: change `serviceRef`, `path`, and the schemas. The service must check `Crewkube-User` and the agent's token (audience `crewkube.com/hr/leave`).
- Move long policies from `instructions` into a [Skill](https://crewkube.com/blueprints/contract-review/) per topic.
- Add tools for other self-service data, such as payslip dates, each with its own service operation.
- Clean up: `kubectl delete -k blueprints/hr-assistant`.
<!-- --8<-- [end:run] -->
