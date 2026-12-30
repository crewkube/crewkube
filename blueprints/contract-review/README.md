# Contract review

<!-- --8<-- [start:usecase] -->
**Use case.** Check incoming supplier or customer contracts against the legal team's playbook before a lawyer reads them: which clauses deviate from the company's positions, how risky each is, and what wording would fix it.

**Shows.**

- A Skill as the team's playbook, with its positions and risk rules as files; the model loads it when it needs it
- A strict output schema: every deviation has a clause, a risk level (`high`, `medium`, `low`), the issue, and a suggestion, so the contract system can sort and route them
- A budget for long documents (180 s, 4 model calls)
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
- A model that follows long instructions; small local models miss clauses.
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/contract-review/namespace.yaml) | Namespace `legal` |
| [`skill.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/contract-review/skill.yaml) | Skill `contract-playbook` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/contract-review/agent.yaml) | ServiceAccount `contracts`, Agent `contract-review` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/contract-review
kubectl apply -n legal -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n legal wait agent/contract-review --for=condition=Ready --timeout=2m

jq -Rs '{contract: ., counterparty: "Example Components Ltd."}' blueprints/contract-review/samples/supply-agreement.txt \
  | kubectl crewkube call contract-review review/v1 --caller contracts -n legal -f -
```

```json
{"summary":"Four clauses deviate; two need a lawyer.","clauses":[{"clause":"3. Liability ... unlimited","risk":"high","issue":"Unlimited liability for us.","suggestion":"Cap liability at the fees of the last 12 months."}]}
```

The gate's audit line records `skillsLoaded: ["contract-playbook"]`.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=contract-review
```

## Adapt it

- Replace `positions.md` and `risk.md` with your own playbook.
- Publish the playbook as an OCI artifact, so the legal team releases it without touching the Agent: push the skill folder in the Agent Skills OCI format to a registry inside the cluster and point the Skill at its digest with `source.oci.reference: registry.skills.svc:5000/legal/contract-playbook@sha256:...` (see the [Skill reference](https://crewkube.com/reference/skill/)). Every revision of the Agent then records which playbook it used.
- Send contracts asynchronously (`Prefer: respond-async`) when they are long, as in [document-extraction](https://crewkube.com/blueprints/document-extraction/).
- Clean up: `kubectl delete -k blueprints/contract-review`.
<!-- --8<-- [end:run] -->
