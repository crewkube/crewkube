# Translation with a glossary

<!-- --8<-- [start:usecase] -->
**Use case.** Translate product texts, help articles, or marketing copy into several languages, and keep product names and fixed terms the same everywhere.

**Shows.**

- A Skill as the glossary: names never translated, terms with a fixed translation per locale, the tone per language
- The input schema as the contract: only the listed locales are accepted, and the gate refuses others before a model is called
- Typed output: the translation and the glossary terms used, so the CMS can check them
- A small local model is enough for short texts; `concurrency: 8` serves several texts at once
- The same interface as an MCP tool, `translate_v1`, for an editor or assistant that speaks MCP: same caller check, schemas, and budget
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
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/translation/namespace.yaml) | Namespace `localization` |
| [`skill.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/translation/skill.yaml) | Skill `glossary` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/translation/agent.yaml) | ServiceAccount `cms`, Agent `translator` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/translation
kubectl apply -n localization -f blueprints/models/ollama-provider.yaml   # or openai-provider.yaml, see ../models
kubectl -n localization wait agent/translator --for=condition=Ready --timeout=2m

echo '{"text":"Sign in to your workspace to see billing for the Pro plan.","targetLocale":"de-DE"}' \
  | kubectl crewkube call translator translate/v1 --caller cms -n localization -f -
```

```json
{"translation":"Melden Sie sich in Ihrem Arbeitsbereich an, um die Abrechnung für den Pro plan zu sehen.","glossaryTerms":["sign in","workspace","billing"]}
```

## Use it from an MCP client

Every agent is also an MCP server at `/mcp`: each interface the caller may call is a tool named `<name>_<version>`. From your machine, with the `cms` ServiceAccount's token:

```sh
kubectl -n localization port-forward svc/translator 8080:80 &
TOKEN=$(kubectl -n localization create token cms --audience crewkube.com/localization)
```

Point an MCP client (Streamable HTTP) at `http://localhost:8080/mcp` with the header `Authorization: Bearer $TOKEN`. It lists `translate_v1` with the input schema above, and a call answers with the translation as structured content. A caller the interface does not allow sees no tool. Agents speak [A2A](https://crewkube.com/reference/http-api/#a2a) at `/a2a` the same way.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=translation
```

## Adapt it

- Replace the files of the Skill with your glossary; one Skill per product line keeps them small.
- Add a locale to the `targetLocale` enum and a column to `terms.md`.
- Translate a whole site asynchronously with an idempotency key per text and locale, as in [document-extraction](https://crewkube.com/blueprints/document-extraction/).
- Clean up: `kubectl delete -k blueprints/translation`.
<!-- --8<-- [end:run] -->
