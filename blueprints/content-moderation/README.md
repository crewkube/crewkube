# Content moderation

**Use case.** Check new posts in a forum, a comment section, or a marketplace before or after they go live: keep the fine ones, remove clear spam and abuse, and send everything in between to a moderator.

**Shows.**

- A decision interface with options `allow`, `flag`, `remove`
- `minConfidence: 0.9` with `whenUnsure: flag`: a post is only removed when the model is sure; otherwise a moderator decides. Confidence is the model's token probability for the option, never a number the model writes
- An input guardrail that redacts email addresses, phone numbers, IBANs, and card numbers before the model sees the post
- The decision metric `crewkube_decisions_total{decision,unsure}`: how many posts each option gets and how many reach a moderator, on the Grafana dashboard of the chart

**Needs.** CrewKube v0.2, the `kubectl crewkube` plugin, and a model with token probabilities: OpenAI (`blueprints/models/openai-provider.yaml`) or an OpenAI-compatible server such as vLLM with `capabilities: [tokenProbabilities]` on its ModelProvider. Ollama does not return them; the Agent then reports `ConfidenceUnsupported`.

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

## Adapt it

- Put your community rules into `instructions`, or into a [Skill](../pr-review/) when they are long.
- Raise `minConfidence` to send more posts to moderators, lower it to send fewer; watch `crewkube_decisions_total{unsure="true"}`.
- Add options, such as `off-topic`; adding or renaming an option needs a new interface version (`moderate/v2`).
- Clean up: `kubectl delete -k blueprints/content-moderation`.
