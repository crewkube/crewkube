# Insurance claim intake

<!-- --8<-- [start:usecase] -->
**Use case.** Take first notices of loss from a claims portal or an email inbox, pull out the facts, check whether the policy covers the loss, and route each claim to fast-track, a claims handler, or a decline review, so handlers start with a prepared case.

**Shows.**

- Two agents: `claim-intake` asks `coverage` through a peer agent tool. `coverage` accepts calls only from `claim-intake` (`allowedCallers: agent`)
- A decision interface on the peer: the coverage answer is `covered`, `not-covered`, or `needs-review`, never a free-text promise
- A shared budget: the peer call gets 60 percent of what is left; the whole claim stays within 60 s and 6 model calls; `maxDelegationDepth: 1` stops the peer from calling further
- An input guardrail that redacts IBANs and card numbers in the description
- The call chain and the run IDs of both agents in their audit lines, to trace a claim end to end

The agents prepare and route; a person decides on payment and on every decline.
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
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/claim-intake/namespace.yaml) | Namespace `claims` |
| [`coverage.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/claim-intake/coverage.yaml) | Agent `coverage` |
| [`intake.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/claim-intake/intake.yaml) | ServiceAccount `claims-portal`, Agent `claim-intake` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/claim-intake
kubectl apply -n claims -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n claims wait agent/claim-intake agent/coverage --for=condition=Ready --timeout=2m

echo '{"policyNumber":"HP-2026-0042","description":"On December 20 a pipe burst in our kitchen. The floor and two cabinets are ruined; the carpenter estimates 3,200 EUR."}' \
  | kubectl crewkube call claim-intake intake/v1 --caller claims-portal -n claims -f -
```

```json
{"lossType":"water","lossDate":"2026-12-20","estimatedAmount":3200,"coverage":"covered","team":"fast-track","summary":"Burst pipe in the kitchen; floor and two cabinets, estimate 3,200 EUR."}
```

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=claim-intake
```

## Adapt it

- Give `coverage` a tool that reads the actual policy from your policy system, as in [customer-support](https://crewkube.com/blueprints/customer-support/); then it judges the policy, not general rules.
- Add more specialists, such as a fraud check, as further peer tools; see [supervisor](https://crewkube.com/blueprints/supervisor/).
- Post claims asynchronously with the claim ID as the idempotency key, as in [document-extraction](https://crewkube.com/blueprints/document-extraction/).
- Clean up: `kubectl delete -k blueprints/claim-intake`.
<!-- --8<-- [end:run] -->
