# Pull request review in CI

<!-- --8<-- [start:usecase] -->
**Use case.** A CI step sends a pull request's diff and gets typed review findings back. It prints them, posts them as comments, or fails the build when the verdict is `request-changes`.

**Shows.**

- An agent as a plain HTTP service called from a pipeline, with the CI ServiceAccount as the only allowed caller
- A typed output: verdict, summary, and findings with file, line, severity, and message
- A Skill with the team's review rules, loaded by the model when it reviews
- Limits: input size, time, model calls, and two reviews at once per replica
- The same agent with another model, without changing the pipeline
<!-- --8<-- [end:usecase] -->

<!-- --8<-- [start:needs] -->
## What you need

- A clone of this repository: the commands run from its root.
- CrewKube with the `kubectl crewkube` plugin ([install](https://crewkube.com/getting-started/install/)).
- A ModelProvider named `model` in the blueprint's namespace: Ollama in the cluster or a hosted model ([models](https://github.com/crewkube/crewkube/tree/main/blueprints/models)).
- `git` and `jq`.
- A larger model gives better reviews: `qwen3:4b` works for small diffs; for real use, a hosted model.
<!-- --8<-- [end:needs] -->

<!-- --8<-- [start:files] -->
## The resources

| File | Creates |
|---|---|
| [`namespace.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/pr-review/namespace.yaml) | Namespace `pr-review` |
| [`skill.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/pr-review/skill.yaml) | Skill `review-guidelines` |
| [`agent.yaml`](https://github.com/crewkube/crewkube/blob/main/blueprints/pr-review/agent.yaml) | ServiceAccount `ci`, Agent `pr-review` |
<!-- --8<-- [end:files] -->

<!-- --8<-- [start:run] -->
## Run it

```sh
kubectl apply -k blueprints/pr-review
kubectl apply -n pr-review -f blueprints/models/ollama-provider.yaml   # or OpenAI: see ../models
kubectl -n pr-review wait agent/pr-review --for=condition=Ready --timeout=2m
```

Review your current branch, in your repository's directory:

```sh
sh /path/to/crewkube/blueprints/pr-review/review.sh origin/main
```

```text
Verdict: request-changes
The change adds a retry loop without a limit.
- [major] internal/client/retry.go:42: The loop retries forever when the server keeps failing; add a maximum.
- [nit] internal/client/retry.go:38: The constant name backoff2 does not say what it is.
```

The script exits with 1 on `request-changes`, so a CI step fails.

## Call it from your pipeline

In the cluster (Tekton, Argo Workflows, a self-hosted runner), the step runs as the ServiceAccount `ci` with a projected token of the audience `crewkube.com/pr-review`, and the script calls over HTTP:

```sh
CREWKUBE_TOKEN_FILE=/var/run/crewkube/token PR_TITLE="$TITLE" sh review.sh origin/main
```

Outside the cluster, the step needs a kubeconfig that may create tokens for `ci` and port-forward, and the plugin; then `sh review.sh` works as on your machine.

The contract is at `GET http://pr-review.pr-review/v1/openapi.json`, so a client can also be generated in your pipeline's language.

## Test it

The repository's end-to-end test applies this blueprint as written, with a fake model and stand-ins for the outside services:

```sh
make e2e E2E_FOCUS=pr-review
```

## Adapt it

- **Your rules:** edit `skill.yaml`. Changing the skill rolls out only this agent; no pipeline change.
- **Another model:** change `model` in `agent.yaml`; the pipeline stays the same.
- **Bigger changes:** the interface accepts 200 000 characters of diff, and `review.sh` cuts larger diffs. Raise `maxLength` and the time budget together.
- Clean up: `kubectl delete -k blueprints/pr-review`.
<!-- --8<-- [end:run] -->
