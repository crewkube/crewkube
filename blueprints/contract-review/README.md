# Contract review

**Use case.** Check incoming supplier or customer contracts against the legal team's playbook before a lawyer reads them: which clauses deviate from the company's positions, how risky each is, and what wording would fix it.

**Shows.**

- A Skill as the team's playbook, with its positions and risk rules as files; the model loads it when it needs it
- A strict output schema: every deviation has a clause, a risk level (`high`, `medium`, `low`), the issue, and a suggestion, so the contract system can sort and route them
- A budget for long documents (180 s, 4 model calls)

**Needs.** CrewKube v0.1 or later and the `kubectl crewkube` plugin; OCI skills need v0.2. A model that follows long instructions; small local models miss clauses.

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

## Adapt it

- Replace `positions.md` and `risk.md` with your own playbook.
- Publish the playbook as an OCI artifact, so the legal team releases it without touching the Agent: push the skill folder in the Agent Skills OCI format to a registry inside the cluster and point the Skill at its digest with `source.oci.reference: registry.skills.svc:5000/legal/contract-playbook@sha256:...` (see the [Skill reference](https://crewkube.com/reference/skill/)). Every revision of the Agent then records which playbook it used.
- Send contracts asynchronously (`Prefer: respond-async`) when they are long, as in [document-extraction](../document-extraction/).
- Clean up: `kubectl delete -k blueprints/contract-review`.
