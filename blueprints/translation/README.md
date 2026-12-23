# Translation with a glossary

**Use case.** Translate product texts, help articles, or marketing copy into several languages, and keep product names and fixed terms the same everywhere.

**Shows.**

- A Skill as the glossary: names never translated, terms with a fixed translation per locale, the tone per language
- The input schema as the contract: only the listed locales are accepted, and the gate refuses others before a model is called
- Typed output: the translation and the glossary terms used, so the CMS can check them
- A small local model is enough for short texts; `concurrency: 8` serves several texts at once

**Needs.** CrewKube v0.1 or later and the `kubectl crewkube` plugin.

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

## Adapt it

- Replace the files of the Skill with your glossary; one Skill per product line keeps them small.
- Add a locale to the `targetLocale` enum and a column to `terms.md`.
- Translate a whole site asynchronously with an idempotency key per text and locale, as in [document-extraction](../document-extraction/).
- Clean up: `kubectl delete -k blueprints/translation`.
