# Customer support

> Placeholder: the code follows once v0.2 is implemented.

**Use case.** A support agent answers questions about orders, using the shop's existing services.

**Shows.**

- Existing microservices as tools: an `orders` service called through the gate with its own token
- A peer agent (`ticket-triage`) as a tool
- User context: the front end passes the customer, and tools only see that customer's orders
- From v0.4: a `refundOrder` tool that needs approval by a support console

**Planned files.** `orders-service/` (a tiny sample service), `agent.yaml`, `console-approval.md` (approval steps), `README.md`.

**Needs.** v0.2; approval v0.4.
