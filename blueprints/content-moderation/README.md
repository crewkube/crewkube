# Content moderation

<!-- --8<-- [start:usecase] -->
**Use case.** Check new posts in a forum, a comment section, or a marketplace before or after they go live: keep the fine ones, remove clear spam and abuse, and send everything in between to a moderator.

**Shows.**

- A decision interface with options `allow`, `flag`, `remove`
- `minConfidence: 0.9` with `whenUnsure: flag`: a post is only removed when the model is sure; otherwise a moderator decides. Confidence is the model's token probability for the option, never a number the model writes
- An input guardrail that redacts email addresses, phone numbers, IBANs, and card numbers before the model sees the post
- The decision metric `crewkube_decisions_total{decision,unsure}`: how many posts each option gets and how many reach a moderator, on the Grafana dashboard of the chart
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
- A model with token probabilities: OpenAI ([`openai-provider.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/models/openai-provider.yaml)) or an OpenAI-compatible server such as vLLM with `capabilities: [tokenProbabilities]` on its ModelProvider. Ollama does not return them; the Agent then reports `ConfidenceUnsupported`.
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/content-moderation/namespace.yaml) | Namespace `community` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/content-moderation/agent.yaml) | ServiceAccount `forum`, Agent `moderator` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/content-moderation
kubectl apply -n community -f blueprints/models/openai-provider.yaml   # see ../models for the key
kubectl -n community wait agent/moderator --for=condition=Ready --timeout=2m

kubectl crewkube call moderator moderate/v1 --caller forum -n community \
  -f blueprints/content-moderation/samples/spam.json
```

```json
{"decision":"remove","reason":"Advertises watches unrelated to the thread.","unsure":false,"confidence":0.98}
```

The audit line records `guardrails: ["input/pii:redact"]`; the model saw `[REDACTED:email]` and `[REDACTED:phone]`.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=content-moderation
```

## Adapt it

- Put your community rules into `instructions`, or into a [Skill](https://crewkube.com/blueprints/pr-review/) when they are long.
- Raise `minConfidence` to send more posts to moderators, lower it to send fewer; watch `crewkube_decisions_total{unsure="true"}`.
- Add options, such as `off-topic`; adding or renaming an option needs a new interface version (`moderate/v2`).
- Clean up: `kubectl delete -k blueprints/content-moderation`.
<!-- --8<-- [end:run] -->
