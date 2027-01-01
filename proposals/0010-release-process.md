# 0010: Release process

| | |
|---|---|
| **Status** | Accepted for sections 1–4a, the process every release follows; section 5 lists proposed additions (R3 and R7 done) |
| **Applies to** | Every release tag `vX.Y.Z`; each implementation plan's last step ("Release vX.Y") follows it |

## 1. What a release is

- A release tag `vX.Y.Z` (SemVer, `v0.x` until the public `v1`), with an optional pre-release suffix such as `-rc.1`. Release numbers are independent of the API version: `crewkube.com/v1beta1` is served by v0.6, v0.7, and on ([docs: API versioning](../docs/reference/versioning.md)).
- One tag publishes, built from the same commit and tested together:
  - the images `ghcr.io/crewkube/{operator,gate,runner}:X.Y.Z` for amd64 and arm64, with an SBOM and provenance, signed with cosign (keyless);
  - the Helm chart `oci://ghcr.io/crewkube/charts/crewkube`, version and app version `X.Y.Z`, signed;
  - a draft GitHub release with the `kubectl crewkube` plugin for Linux and macOS (amd64, arm64) and Windows (amd64), `checksums.txt`, and the notes from `CHANGELOG.md`.
- Minor releases (`X.Y.0`) carry the scope of one implementation plan. Security fixes go into the latest minor release only (SECURITY.md).

## 2. Before the tag

On `main`, as the plan's release step:

1. **Scope done:** every step of the plan has its Results row; nothing open is silently carried over (it goes into the next plan).
2. **Release notes:** the `Unreleased` section of `CHANGELOG.md` becomes `## X.Y.Z` (from the first public release on; before it the workflow falls back to GitHub's generated notes); the workflow appends the results of the release evaluation set on the hosted and the local model, so every release publishes them.
3. **Version strings:** the release number in the install commands and texts: `docs/index.md` (`hero_badge`), `docs/getting-started/install.md`, `docs/guides/upgrade.md`, `docs/reference/versioning.md`, `docs/community/roadmap.md`, `README.md`, `assistants/crewkube/SKILL.md`; then `make generate` (it rewrites `assistants/crewkube/references/api.md`). The chart in the repository stays `0.0.0-dev`: the workflow sets the version.
4. **Upgrade notes:** what changes for an existing install, in the Upgrade guide.
5. **Docs and README match the release:** every feature, field, and behavior change of the release is in `docs/` (concepts, reference, guides, blueprints), and nothing describes what the release does not ship; then the README parts copied from the docs are copied again from their source pages (each is marked `<!-- from docs/... -->`).
6. **Tests on the release candidate:** `make check`; the full end-to-end tests (`make e2e-parallel`, which end with the Uninstall guide's commands and check every generated Pod against the `restricted` Pod Security level); `make e2e-cluster` (three nodes: replicas on different nodes, a drained node); `make e2e-calico` (a second NetworkPolicy engine); `make upgrade-test FROM=<the previous release>` (the published release, then the Upgrade guide's commands); `make smoke`; and the docs build (`zensical build --strict`, `hack/check-site.py`).
   - `make bench` on the release candidate, and its results on the Benchmarks page (`docs/reference/benchmarks.md`) with the machine they ran on.
   - Every claim about another product on the Why page rechecked against the source in the plan's comparison sources table, with the version and the date; a claim that no longer holds is changed or removed. The same before the launch.
7. **The user's OK** for the tag. A tag is outward-facing: it publishes images and a chart.

## 3. The tag and the workflow

```sh
git tag -a vX.Y.Z -m "vX.Y.Z" && git push origin vX.Y.Z
```

The tag starts `.github/workflows/release.yml` (on the self-hosted runner). Nothing is pushed until every check passed:

1. The tag must look like a version (`vX.Y.Z` or `vX.Y.Z-suffix`).
2. `make vulncheck` (govulncheck) finds no reachable vulnerability.
3. `make image-scan` (Trivy) finds no known high or critical vulnerability with a fix.
4. The release evaluation set passes on the hosted model (secret `RELEASE_EVAL_API_KEY`; a missing secret fails the release) and on the small local model, within the bounds of `test/releaseeval/baseline.json` (0001 §14.5 B5).
5. Images built, pushed, and signed; the chart packaged, pushed, and signed; the plugin archives built.
6. The draft release created, marked pre-release for a suffix.

`gh workflow run release.yml -f tag=vX.Y.Z` runs it again for a tag already pushed.

## 4. When it fails, and after it

- **A failed check before anything is pushed:** fix on `main`. Moving the tag to the fixed commit is a history change on a published ref and needs the user's OK (v0.6.0 was moved once this way); otherwise the next patch number is tagged.
- **After a push:** never overwrite a published version; tag the next patch release.
- **Publishing:** a maintainer publishes the draft release. Until the repository is public, the drafts stay unpublished ([implementation-v0.7.md](implementation-v0.7.md) O1).
- **Afterwards:** the tag's docs workflow run publishes `X.Y` (below); the next implementation plan starts ([index](index.md#implementation-plans)).

## 4a. Docs versions

The docs workflow (`.github/workflows/docs.yml`, `hack/publish_docs.py`) publishes one docs version per minor release:

- A release tag `vX.Y.Z` publishes its docs as `X.Y`, under `crewkube.com/X.Y/`. The newest release is also served at the root, built without a version, so every existing URL keeps working; older releases stay under their folder. A patch tag replaces its minor's docs.
- `main` is published as `MAIN_DOCS_VERSION`: `0.6` for now (the docs work after the v0.6.0 tag belongs to v0.6), `dev` (`crewkube.com/dev/`, never the root) from the first docs change that describes the next release on. Switching it to `dev` is part of that change.
- `versions.json` at the root lists the versions for the selector in the header: releases newest first, the newest aliased `latest`, `dev` last.
- Republishing an old release: `gh workflow run docs.yml -f ref=vX.Y.Z`. Taking an older release off the site: `gh workflow run docs.yml -f remove=X.Y` (the newest release cannot be removed). The public start is v0.7.0: the 0.6 docs and images were removed on 2027-01-01.

## 5. Proposed additions

| # | Proposal | Why |
|---|---|---|
| R1 | One command sets every version string of §2.3 (`make set-version VERSION=X.Y.Z`), and the release workflow fails when a docs install command names another version than the tag | Today the strings are changed by hand in seven files; a missed one ships a wrong install command |
| R2 | A release candidate tag (`vX.Y.0-rc.1`) for every minor release once the repository is public, published as a pre-release, then `vX.Y.0` from the same commit after a few days | Outside users can test before the release; today candidates were used only for v0.1 |
| R3 | The upgrade test of §2.6 as a make target: **done** (`make upgrade-test FROM=vX.Y.Z`, v0.7 step 4c) | The v0.6 upgrade found three problems only by hand |
| R4 | Patch releases from a branch `release-X.Y`, created from the minor's tag when the first fix is needed; fixes go to `main` first, then are cherry-picked | `main` may already hold the next minor's API additions |
| R5 | `cosign verify` commands for the images and the chart on the Install page | SECURITY.md asks users to verify; the docs do not show how |
| R6 | A fixed temperature (0) for the local evaluation model, then a new baseline | Three runs of the same code scored 0.812–0.887; the local bound had to be widened to 10 points |
| R7 | Versioned docs: **done** (§4a) | Users of an older release read its docs |
| R8 | Back to GitHub-hosted runners for the release once Actions billing allows | The release then runs on a disposable machine (the workflow has a `shortcut:` for it) |

## 6. Open questions

1. R2: how long a candidate stays out before the release, and who decides.
2. R4: how many minor releases get patches once there are users (today: the latest only).
