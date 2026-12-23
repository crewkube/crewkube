# Customer support

**Use case.** A support agent answers questions about orders, using the shop's existing orders service.

**Shows.**

- An existing microservice as a tool: the gate calls the `orders` service's operation, the model never sees an address or credential
- User context: the front end signs the customer in and passes the username; only that caller (`assertsUser: true`) may, the interface requires it (`requireUserContext`), and the gate passes it unchanged to the tool, never into the prompt
- An output guardrail that blocks answers containing secrets

**Needs.** CrewKube v0.2 and `kubectl`; approvals for a refund tool follow in v0.4.

## Run it

```sh
kubectl apply -k blueprints/customer-support
kubectl apply -n shop -f blueprints/models/ollama-provider.yaml   # or OpenAI: see ../models
kubectl -n shop wait agent/support --for=condition=Ready --timeout=2m
```

Call it as the front end would, from a Pod, with the customer in `Crewkube-User`:

```sh
TOKEN=$(kubectl -n shop create token storefront --audience crewkube.com/shop)
kubectl -n shop run call --rm -i --restart=Never --image=curlimages/curl:8.11.1 -- \
  -sS http://support.shop/v1/interfaces/ask/v1 \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H "Crewkube-User: jane@example.com" \
  -d '{"prompt":"Where is my order?"}'
```

```json
{"text":"Your order A-1001 has shipped with Example Parcel and should arrive on 28 December."}
```

Without `Crewkube-User` the call fails with `UserContextRequired`; from any other ServiceAccount a `Crewkube-User` header is refused.

## Adapt it

- Point `lookupOrder` at your orders service: its Service name, port, and path; the request body is the tool's arguments as JSON, the answer must match `outputSchema`.
- Let the service decide by user: it receives `Crewkube-User` (and `Crewkube-User-Issuer`) on every tool call, so it returns only that customer's orders.
- Add the [ticket-triage](../ticket-triage/) agent as a second tool, to hand over what the agent cannot solve.
- Clean up: `kubectl delete -k blueprints/customer-support`.
