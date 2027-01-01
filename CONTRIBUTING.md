# Contributing to CrewKube

Thank you for helping. This page explains how to build, test, and propose changes.

## Before you start

- **Bugs and small fixes:** open an issue or a pull request directly.
- **New features and API changes:** open an issue first. Larger changes, and every change to the public API in `api/`, start as a design proposal that maintainers agree on before code is written.
- **Security problems:** do not open an issue; follow [SECURITY.md](https://github.com/crewkube/crewkube/blob/main/SECURITY.md).

## Development setup

You need Go (the version in `go.mod`), Docker, [kind](https://kind.sigs.k8s.io/), `kubectl`, and Helm. The Makefile downloads every other tool into `bin/`.

| Command | What it does |
|---|---|
| `make check` | Format, vet, lint, chart lint, unit and envtest tests. Needs no cluster. Run it before every commit. |
| `make test-stores` | The gate's tests with throwaway PostgreSQL and Redis containers (Docker), and its coverage counting the store code; `make test-postgres` and `make test-redis` run one store's tests. Run it when you change a store. |
| `make e2e` | Builds the images, creates its own kind cluster, runs the end-to-end tests, and deletes the cluster. Run it before pushing a change to cluster behavior: CI runs the end-to-end tests only when started by hand (Actions > CI > Run workflow). |
| `make e2e-parallel` | The same end-to-end tests split over two kind clusters at once, each with its own kubeconfig: faster, and needs more memory. |
| `make e2e E2E_FOCUS=<name>` | Only the end-to-end specs whose name matches `<name>` (a regular expression), for example one blueprint: `make e2e E2E_FOCUS=hello-agent`. |
| `go test ./internal/gate -run '^$' -fuzz FuzzPublic -fuzztime 5m` | Fuzzes the gate's public routes (also `FuzzBudget`, `FuzzCallChain`, `FuzzArtifactReference`); `make check` runs their seeds and every failing input kept in `internal/gate/testdata/fuzz/`. Run it when you change how the gate reads requests. |
| `make image-scan` | Scans the images built by `make docker-build` with Trivy and fails on a known high or critical vulnerability that has a fix; the release runs it before it pushes anything. |
| `make bench` | Benchmarks in their own kind cluster (about 1.5 hours): 10 and 100 real agents with the fake model, then 1,000 Agents on simulated KWOK nodes; `BENCH_REAL` and `BENCH_SIMULATED` choose the sizes (`0` skips), the report goes to `/tmp/crewkube-bench.md`. Run it before a release that touches the operator or the gate; not during an e2e. |
| `make release-eval` | The release evaluation set (`test/releaseeval/set.yaml`: 20 cases each for structured output, tool use, decisions, and skills) in its own kind cluster. `RELEASE_EVAL_MODEL=local` runs it on Ollama (`RELEASE_EVAL_LOCAL_MODEL`, default `qwen3:1.7b`; slow on CPU), `hosted` on OpenAI with `RELEASE_EVAL_MODEL_NAME` and the key in `RELEASE_EVAL_API_KEY`. It fails below a pass rate of 0.9 (hosted) or 0.7 (local), or more than 5 points (hosted) or 10 points (local, whose runs vary by about 7) below `test/releaseeval/baseline.json`; `RELEASE_EVAL_RECORD=true` writes the new rate there. The release runs the hosted half before it pushes anything. |
| `make smoke` | One end-to-end call against a real small model (Ollama in the cluster). Run it when you change how agents call models. |
| `make demo` | A kind cluster with the chart, a model, and a sample Agent, for trying things by hand. |
| `make build-plugin` | Builds the `kubectl crewkube` plugin into `bin/`. |

## Rules for changes

- **Tests come with the change.** New behavior gets a test that stays and is repeatable. A bug fix starts with a test that fails without the fix. Tests never call a real model; they use the scripted fake model in `test/fakemodel`.
- **Generated files stay in sync.** After changing `api/` or RBAC markers, run `make generate manifests` and commit the result; CI fails on a difference.
- **Small, focused commits** with a message that says what changed and why.
- **Public API changes** (`api/`, HTTP routes, headers, the runtime contract) are documented in `docs/` in the same pull request.
- **User-facing changes** add a line to `CHANGELOG.md` under `Unreleased`; the release takes its notes from there.
- **Known limits** in code are marked `shortcut: <the limit>, <when to upgrade>`.
- **No secrets, internal URLs, or personal data** in code, tests, commits, or docs.

## Layout

| Path | Contents |
|---|---|
| `api/v1beta1/` | CRD types, the public API |
| `cmd/` | Operator, gate, kubectl plugin |
| `runners/` | The built-in runner nano and the example runners |
| `internal/` | Implementation, not importable |
| `charts/crewkube/` | Helm chart |
| `test/fakemodel/` | Scripted model server used by all tests |
| `test/contract/` | Runtime contract tests for runners |
| `test/e2e/` | End-to-end tests on kind, one per acceptance scenario |
| `docs/` | The crewkube.com site |

## Sign your commits (DCO)

Every commit carries a `Signed-off-by` line, which certifies the [Developer Certificate of Origin](https://developercertificate.org/): you wrote the change, or have the right to submit it under the project's license. Git adds the line for you:

```sh
git commit -s -m "Gate: refuse trailing JSON"
```

A check on every pull request lists the commits without their author's sign-off; `git rebase --signoff main` adds it to all of them. No separate contributor license agreement is needed.

A pull request merges once the checks pass and a maintainer has approved it; it is squashed into one commit. A first-time contributor's checks start after a maintainer has looked at the change.

## License

By contributing, you agree that your contributions are licensed under the [Apache License 2.0](https://github.com/crewkube/crewkube/blob/main/LICENSE). The [NOTICE](https://github.com/crewkube/crewkube/blob/main/NOTICE) file names the copyright holder; keep it with every copy you distribute. CrewKube and the CrewKube logo are trademarks of Expava GmbH: you may name the project to describe your use of it, but not use the name or logo for your own product.
