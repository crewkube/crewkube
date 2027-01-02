# 5. Typed interface

## Input and output schemas

Interfaces are the operations callers can invoke. Each has a name, a version, a JSON Schema (2020-12) for its input and output, and its own allowed callers. The gate checks the input before the runner sees it and the output before the caller sees it.

The agent now summarizes support tickets. Its `callers` move onto the interface:

```yaml title="hello.yaml"
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: hello
spec:
  instructions: You summarize support tickets.   # changed: the agent's task
  model:
    provider: local
    name: qwen3:0.6b
  # changed: callers moved onto the interface; with interfaces, spec.callers is not allowed
  interfaces:                                     # new
    - name: summarize                             # new: POST /v1/interfaces/summarize/v1
      version: v1
      description: Summarize a ticket in one sentence and rate its urgency.
      inputSchema:                                # new: what callers must send
        type: object
        required: [subject, body]
        properties:
          subject:
            type: string
          body:
            type: string
      outputSchema:                               # new: what callers always get
        type: object
        required: [summary, urgent]
        properties:
          summary:
            type: string
          urgent:
            type: boolean
      allowedCallers:                             # new: who may call this interface
        - serviceAccount: demo-caller
```

```sh
kubectl apply -f hello.yaml
kubectl wait agent/hello --for=condition=WorkloadReady --timeout=2m
echo '{"subject":"Login fails","body":"Since this morning no one in our team can log in."}' | \
  kubectl crewkube call hello summarize/v1 --caller demo-caller -f -
```

```json
{"summary":"No one in the team can log in since this morning.","urgent":true}
```

An input that does not match the schema gets `400 InvalidInput`, before any model call:

```sh
echo '{"subject":"Login fails"}' | kubectl crewkube call hello summarize/v1 --caller demo-caller -f -
# error: the agent answered 400 Bad Request: {"title":"InvalidInput",...,"detail":"at '': missing property 'body'",...}
```

If the model's output does not match, the runner asks the model once to repair it; if it still fails, the caller gets `502 InvalidOutput`.

Versions are contracts. Once a version is deployed, the operator refuses a change that would break its callers, such as a new required input field, with the reason `IncompatibleInterfaceChange`, and the agent keeps serving the old configuration. Add a new version, such as `v2`, next to the old one instead.

## A decision

A **decision interface** answers with exactly one option from a fixed list. You name the options and describe them; CrewKube generates the output schema and the prompt.

The agent gets a second interface, `route`, next to `summarize`:

```yaml title="hello.yaml"
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: hello
spec:
  instructions: You summarize support tickets.
  model:
    provider: local
    name: qwen3:0.6b
  interfaces:
    - name: summarize
      version: v1
      description: Summarize a ticket in one sentence and rate its urgency.
      inputSchema:
        type: object
        required: [subject, body]
        properties:
          subject:
            type: string
          body:
            type: string
      outputSchema:
        type: object
        required: [summary, urgent]
        properties:
          summary:
            type: string
          urgent:
            type: boolean
      allowedCallers:
        - serviceAccount: demo-caller
    - name: route                                 # new: POST /v1/interfaces/route/v1
      version: v1
      description: Choose the team for a ticket.
      inputSchema:
        type: object
        required: [subject, body]
        properties:
          subject:
            type: string
          body:
            type: string
      decision:                                   # new: instead of an outputSchema
        options:                                  # new: the only answers allowed
          billing: Invoices, payments, refunds, prices
          technical: Errors, outages, bugs, how the product works
          account: Login, users, permissions
        reason: true                              # new: add a short reason to the answer
      allowedCallers:
        - serviceAccount: demo-caller
```

```sh
kubectl apply -f hello.yaml
kubectl wait agent/hello --for=condition=WorkloadReady --timeout=2m
echo '{"subject":"Login fails","body":"Since this morning no one in our team can log in."}' | \
  kubectl crewkube call hello route/v1 --caller demo-caller -f -
```

```json
{"decision":"account","reason":"The team cannot log in.","unsure":false}
```

The answer is always one of the options; anything else fails the generated schema. Adding or renaming an option changes the contract, so it needs a new version. `unsure` stays `false` unless you set `minConfidence`, which needs a provider with token probabilities ([reference](../reference/agent.md#interface)).

The agent serves its whole contract, the decision's generated schema included, as OpenAPI 3.1. Client code can be generated from it:

```sh
kubectl exec client -- sh -c 'curl -sS http://hello/v1/openapi.json \
  -H "Authorization: Bearer $(cat /var/run/crewkube/token)"'
```

`GET /v1/interfaces` lists the interfaces the caller may call.

[Next: add a tool](tools.md){ .md-button .md-button--primary }
