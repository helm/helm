# Phase 8: end-to-end tests against real registries, and the interop matrix

Goal: show that the HIP's "How to teach this" workflow runs exactly as documented against **real** registries. It builds on the existing `test/e2e` suite (`e2e` build tag, `make test-e2e`). Upstream, `.github/workflows/e2e.yml` already runs that suite on every PR against an authenticated local `registry:3`, and `e2e-registries.yml` runs it nightly against Docker Hub, GitLab, Quay and GHCR. New tests in `test/e2e` therefore get the same coverage with no CI changes.

Commit: `test(e2e): cover oci:// chart repository indexes (HIP-9999)`, signed off. It is made once `make test` **and** `make test-e2e` (against the local registry below) are green.

## 8.1 Running locally

`make test-e2e` needs a registry. The CI recipe is `registry:3` with htpasswd, from `e2e.yml`. Planning-time checks:

- the Docker daemon is **not** reachable from the sandbox (`Cannot connect to the Docker daemon`);
- `go run github.com/distribution/distribution/v3/cmd/registry` fails, because its storage drivers need modules that aren't in `go.sum`, and `go.mod` must not change.

Before this phase, ask the user for one of these:

- a reachable Docker or Podman, to run the `e2e.yml` commands;
- a local registry binary (`zot` or `registry`) on `PATH`;
- an already-running registry, given as `HELM_E2E_REGISTRY`, `HELM_E2E_USERNAME`, `HELM_E2E_PASSWORD` and, if needed, `HELM_E2E_PLAIN_HTTP`.

Don't work around a missing one.

## 8.2 New file: `test/e2e/oci_repository_test.go` (`//go:build e2e`)

### Harness changes (`helper_test.go`, minimal)

- `plainHTTPCommands` is keyed on `args[0]`. Extend `helm()` so `--plain-http` is also appended for `repo add`, `repo push` and `template`. A small `needsPlainHTTP(args)` that also looks at `args[1]` when `args[0] == "repo"` is enough. `repo update` reads the persisted `plain_http`, so it gets no flag. That is deliberate: it tests persistence.
- Add `h.helmRepoEnv(t)`, which returns `--repository-config <tmp>/repositories.yaml --repository-cache <tmp>/cache` for the test. The new tests must not touch the developer's real repository config; the existing harness isolates only the registry config.
- **Stable content per tag.** The README says a fixed tag must always carry byte-identical content. `helm repo index` stamps `generated` and `created` with the current time, so the test rewrites them to a fixed time (load, set, `WriteFile`) before `repo push`. Every run then pushes the same index, and the manifest digest is stable (D12). There's no need for per-run tags that would pile up in shared registries.
- **Index location.**
  - In the default layout it is `<repo>/index:e2e`.
  - In single-repository mode (Docker Hub, Quay) it is a **tag in the same repository**: `<registry>/<singleRepo>:index-e2e`. Relative URLs still work there. `./<singleRepo>:0.1.0-test` resolves against the parent namespace `<registry>/` to `<registry>/<singleRepo>:0.1.0-test`. This is also a useful real-world check of HIP §2 on registries with flat paths.

### Tests

They are red before phases 1–6 and green after them. If one is red at this point, it shows a gap in an earlier phase. Fix it there, with a unit test, using `git commit --fixup <phase commit>` and `git rebase -i --autosquash`. Then re-run `make test` for every later commit, so the one-commit-per-phase history stays green at each step.

| test | steps | asserts |
|---|---|---|
| `TestOCIRepositoryIndexWorkflow/relative` | login; `push` two fixtures; `repo index <dir> --url oci://`; normalise timestamps; `repo push <dir>/index.yaml oci://<index ref>`; `repo add e2e oci://<index ref>` (credentials from login, i.e. `HELM_REGISTRY_CONFIG`); `search repo e2e/`; `pull e2e/<chart> -d <tmp>`; `template demo e2e/<chart>` | search lists both charts; the pulled archive matches the fixture (`assertChartMatches`); template renders |
| `TestOCIRepositoryIndexWorkflow/absolute` | the same with `--url oci://<repo>` | the index holds absolute URLs; pull matches |
| `TestOCIRepositoryIndexWorkflow/repoFlag` | `pull <chart> --repo oci://<index ref> --version '^0.1' -d <tmp>` | pull matches |
| `TestOCIRepositoryIndexWorkflow/dependency` | a temporary chart with `dependencies: [{name: <chart>, version: ^0.1, repository: "@e2e"}]`; `dependency update` | `charts/<chart>-<ver>.tgz` exists and matches the fixture |
| `TestOCIRepositoryIndexWorkflow/update` | `repo update e2e` with no flags | succeeds (the persisted `plain_http` is used on plain-HTTP registries) |
| `TestOCIRepositoryIndexWorkflow/digestPinned` | `repo add pinned oci://<index repo>@<manifest digest printed by repo push>` | succeeds; `search repo pinned/` lists the charts |

In single-repository mode the `relative` row is the important one. The `absolute` row is skipped there if `<repo>` is the registry namespace itself, because the URL shape is identical.

## 8.3 Manual interop matrix

These are registries and tools the nightly suite doesn't cover. The user runs them with a release-candidate binary, through the same `make test-e2e` and its environment variables. Record pass or fail and any registry-side error in `plan/interop.md` (not committed).

| Registry | Notes to check |
|---|---|
| zot | baseline second implementation |
| Harbor 2.x | how an unknown `artifactType` shows in the UI; replication of the index artifact; tag immutability rules |
| Amazon ECR | repositories must exist before push (create `index` ahead of time); `artifactType` support |
| Azure ACR, Google Artifact Registry | GAR needs three-segment paths |
| JFrog Artifactory | OCI vs Helm OCI repository types |

Mirroring tools, using the `relative` flow from source to target: `oras cp -r`, `skopeo copy --all`, Harbor replication and `hauler`. Record whether each copies artifacts with an empty config and a custom `artifactType`.

Legacy-shape check: on any registry that rejects the 1.1 manifest, verify that `oras push --image-spec v1.0 --artifact-type application/vnd.cncf.helm.repository.index.v1+yaml <ref> index.yaml:application/vnd.cncf.helm.repository.index.v1+yaml` is accepted and that `helm repo add` reads it (HIP §1 fallback). Feed the result into the phase 7 caveat.

## Done when

- [ ] `make test-e2e` is green against the local registry, in both the default and single-repository modes (`HELM_E2E_SINGLE_REPO=<repo>`).
- [ ] `make test` is green, and the commit is made.
- [ ] The matrix in 8.3 is handed to the user. Filling it in is the user's step and doesn't block the commit.
