# Insurance claim intake

**Use case.** Take first notices of loss from a claims portal or an email inbox, pull out the facts, check whether the policy covers the loss, and route each claim to fast-track, a claims handler, or a decline review, so handlers start with a prepared case.

**Shows.**

- Two agents: `claim-intake` asks `coverage` through a peer agent tool. `coverage` accepts calls only from `claim-intake` (`allowedCallers: agent`)
- A decision interface on the peer: the coverage answer is `covered`, `not-covered`, or `needs-review`, never a free-text promise
- A shared budget: the peer call gets 60 percent of what is left; the whole claim stays within 60 s and 6 model calls; `maxDelegationDepth: 1` stops the peer from calling further
- An input guardrail that redacts IBANs and card numbers in the description
- The call chain and the run IDs of both agents in their audit lines, to trace a claim end to end

The agents prepare and route; a person decides on payment and on every decline.

**Needs.** CrewKube v0.2 and the `kubectl crewkube` plugin.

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

## Adapt it

- Give `coverage` a tool that reads the actual policy from your policy system, as in [customer-support](../customer-support/); then it judges the policy, not general rules.
- Add more specialists, such as a fraud check, as further peer tools; see [supervisor](../supervisor/).
- Post claims asynchronously with the claim ID as the idempotency key, as in [document-extraction](../document-extraction/).
- Clean up: `kubectl delete -k blueprints/claim-intake`.
