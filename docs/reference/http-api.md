# HTTP API

Every agent's Service listens on port 80. Every route except `/health/*` needs `Authorization: Bearer <ServiceAccount token>` with the audience `crewkube.com/<namespace of the agent>`.

| Route | Meaning |
|---|---|
| `POST /v1/interfaces/{name}/{version}` | Call an interface. The body is the input, the response body is the output; both are JSON and checked against the schemas. At most 1 MiB. |
| `GET /v1/interfaces` | The interfaces the caller may call. |
| `GET /v1/interfaces/{name}/{version}` | One interface with its input and output schema. |
| `GET /v1/openapi.json` | An OpenAPI 3.1 document of every interface version the caller may call. |
| `GET /health/live`, `GET /health/ready` | Probes. |

The response header `Crewkube-Run-Id` carries the run ID, which the audit line and traces record.

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details (`application/problem+json`) with a `code`:

| Status | `code` | Meaning |
|---|---|---|
| 400 | `InvalidInput` | The input does not match the interface's schema. |
| 401 | `Unauthenticated` | No token, or a token that is invalid, expired, or for another audience. |
| 403 | `Forbidden` | The caller is not allowed on this interface. |
| 404 | `NotFound` | Unknown interface or version. |
| 413 | `PayloadTooLarge` | The body is larger than 1 MiB. |
| 422 | `BudgetExceeded` | The call reached `maxModelCalls` or `maxTokens`. |
| 502 | `InvalidOutput` | The model's output does not match the schema, also after one repair. |
| 503 | `Overloaded` | The replica is at its concurrency limit; retry after `Retry-After`. |
| 503 | `ModelUnavailable` | The model provider did not answer or refused. |
| 504 | `DeadlineExceeded` | The call reached `maxDuration`. |
| 500 | `Internal` | An unexpected error in the agent. |
