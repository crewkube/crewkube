# Ticket triage

<!-- --8<-- [start:usecase] -->
**Use case.** A helpdesk receives tickets for billing, technical problems, accounts, and sales. The agent does the first pass: it picks one team, or `triage` when a ticket is unclear or needs several teams.

**Shows.** A [decision interface](https://crewkube.com/concepts/interfaces/#decisions): you name the options and describe them, give a few examples, and CrewKube generates the output schema and the prompt. The answer is always one of the options.
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
- Nothing else: it works with a small model in the cluster.
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/ticket-triage/namespace.yaml) | Namespace `helpdesk` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/ticket-triage/agent.yaml) | ServiceAccount `helpdesk`, Agent `ticket-triage` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/ticket-triage
kubectl apply -n helpdesk -f blueprints/models/ollama-provider.yaml   # or OpenAI: see ../models
kubectl -n helpdesk wait agent/ticket-triage --for=condition=Ready --timeout=2m

sh blueprints/ticket-triage/triage.sh
```

```text
{"subject":"Refund for cancelled order","body":"I cancelled order 4711 last week ..."}
  -> {"decision":"billing","reason":"The customer asks for a refund.","unsure":false}
{"subject":"Locked out","body":"I entered my password wrong three times ..."}
  -> {"decision":"account","reason":"The customer cannot log in.","unsure":false}
...
```

One ticket by hand:

```sh
echo '{"subject":"Charged twice","body":"My card was charged twice."}' | \
  kubectl crewkube call ticket-triage route/v1 --caller helpdesk -n helpdesk -f -
```

## Connect your helpdesk

The helpdesk runs as the ServiceAccount `helpdesk` and calls `POST http://ticket-triage.helpdesk/v1/interfaces/route/v1` with its token (audience `crewkube.com/helpdesk`), then moves the ticket to the queue named by `decision`. `GET /v1/openapi.json` gives the contract, so a client can be generated. See [hello-agent](https://github.com/crewkube/crewkube/blob/main/blueprints/hello-agent/#call-it-from-your-application) for the token mount.

## Check it in CI

`evaluation.yaml` is an [AgentEvaluation](https://crewkube.com/reference/agentevaluation/) with five labelled tickets. Apply it once; it runs whenever the Agent gets a new revision, and passes when at least 80 % of the tickets reach the right team:

```sh
kubectl apply -n helpdesk -f blueprints/ticket-triage/evaluation.yaml
kubectl -n helpdesk get agentevaluation triage-quality
```

A pipeline that changes the Agent applies it and fails when the quality drops:

```sh
kubectl apply -k blueprints/ticket-triage
kubectl crewkube eval run triage-quality -n helpdesk --wait   # 0 passed, 1 failed, 2 could not run
```

The evaluation calls a copy of the Agent, never the one the helpdesk uses. Add tickets that were routed wrong as cases, so a fix stays fixed.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=ticket-triage
```

## Adapt it

- **Your teams:** change the `options` and their descriptions. Adding or renaming an option changes the contract, so publish it as `route/v2` next to `v1`.
- **Better routing:** add `examples` from real tickets; small models profit most.
- **Unsure tickets:** with a model that returns token probabilities, `minConfidence` and `whenUnsure: triage` send tickets the model is unsure about to the triage desk ([decisions](https://crewkube.com/concepts/interfaces/#decisions)).
- Clean up: `kubectl delete -k blueprints/ticket-triage`.

The full walkthrough is on [crewkube.com](https://crewkube.com/blueprints/ticket-triage/).
<!-- --8<-- [end:run] -->
