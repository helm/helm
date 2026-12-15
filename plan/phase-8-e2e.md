# Phase 8: end-to-end tests against real registries, and the interop matrix

Status: **Done** (2026-12-15). Results and deviations are under "Results" at the end of this file.

Goal: show that the HIP's "How to teach this" workflow runs exactly as documented against **real** registries. It builds on the existing `test/e2e` suite (`e2e` build tag, `make test-e2e`). Upstream, `.github/workflows/e2e.yml` already runs that suite on every PR against an authenticated local `registry:3`, and `e2e-registries.yml` runs it nightly against Docker Hub, GitLab, Quay and GHCR. New tests in `test/e2e` therefore get the same coverage with no CI changes.

Commit: `test(e2e): cover oci:// chart repository indexes (HIP-9999)`, signed off. It is made once `make test` **and** `make test-e2e` (against the local registry below) are green.

## 8.1 Running locally

`make test-e2e` needs a registry. The tests never call Docker themselves: they only need a running registry, given as `HELM_E2E_REGISTRY`, `HELM_E2E_USERNAME`, `HELM_E2E_PASSWORD` and, if needed, `HELM_E2E_PLAIN_HTTP`. Planning-time checks had found no reachable Docker daemon, and `go run github.com/distribution/distribution/v3/cmd/registry` fails, because its storage drivers need modules that aren't in `go.sum`, and `go.mod` must not change.

The assumption now is that a Docker daemon is available, possibly on another host that is reachable over the network. The `e2e.yml` recipe runs against such a daemon with three adjustments, all following from the client/server split of the Docker CLI:

- `docker run` publishes ports and resolves `-v` bind-mount paths **on the daemon host**, not on the machine running the CLI. Generate the htpasswd file on the daemon host (over the same channel used to reach the daemon), not locally, before starting the registry that mounts it.
- The registry is then reachable on the daemon host. Point `HELM_E2E_REGISTRY` at it directly, or keep a port-forward (`ssh -N -L <localport>:localhost:5000 <host>` and `HELM_E2E_REGISTRY=localhost:<localport>`) alive for the whole test run; a dropped forward fails the run and means rerunning it.
- The daemon host needs internet access to pull the images the recipe uses (`registry:3.1.2`, and an httpd image for htpasswd).

After the run, remove the registry container and the auth file. Alternatively, any already-running registry works: point the `HELM_E2E_*` variables at it.

This phase does not set `HELM_E2E_KUBERNETES`: the Kubernetes-dependent tests skip, which is what phase 8 needs. The user runs the docker commands and any port-forward; the sandbox only runs `make test-e2e`. If the sandbox denies the connection to the registry port, diagnose it as a sandbox boundary, not a registry problem.

Don't work around a missing registry.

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

- [ ] Both modes are green: default in 12.8 s, single-repository in 10.0 s, plus the full existing suite in both modes (3 tests pass, 1 skips without HELM_E2E_KUBERNETES) and an ISOLATE-mode run of the new test.
- [ ] Run 19 of `plan/baseline.md` is green. The commits are `c8f4dfbdf` and the review fixup `8f23f3d20`.
- [ ] Handed to the user in the phase record below; not yet filled in.

## Results (2026-12-15)

### Registry access

- The registry came from the `e2e.yml` recipe run against a Docker daemon that is reachable over the network, per section 8.1: htpasswd generated on the daemon host through an `httpd:2` container, `registry:3.1.2` with the exact `REGISTRY_AUTH` environment of the workflow, reachable from the sandbox through a port-forward on a local port that was free (`localhost:5000` is taken on this machine by macOS Control Center, which answers 403). All containers and files are removed after the run.
- The login smoke test failed at first with the macOS keychain error, but that was outside `plan/testenv.sh`: with the script's PATH (no `docker-credential-osxkeychain` on it) oras-go falls back to the plaintext file, `helm registry login` succeeds, and no harness change was needed. The preseeding of `credHelpers` considered for `registryConfig` was dropped.

### What was implemented

- `h.helmRepoFlags(t)`: repository config, cache and content flags under one per-test directory, shared by all commands of a test, so the subtests can build on one `repositories.yaml` and the developer's files are never touched.
- `needsPlainHTTP(args)`: `--plain-http` for `repo add`, `repo push` and `template` (template has the flag through the shared install chart-path flags). `repo update` gets none, on purpose.
- `TestOCIRepositoryIndexWorkflow` with the six subtests of the table. The subtests share one index: the charts are pushed once, `relative` publishes the index artifact, and the later subtests consume it, in listed order.
- The index timestamps (`generated`, every entry's `created`) are rewritten to a fixed time before `repo push`, so every run pushes the same index bytes and the same manifest digest.
- `test/e2e/README.md` gains the two new repositories in the layout list and the reason their content is stable.
- `golang.org/x/mod` is promoted from indirect to direct for `semver.Compare` in the single-repository mode of the `dependency` subtest. No new module.

### Differences from the phase file

- The single-repository index artifact is a tag in the repository the charts were pushed to (`<registry>/<namespace>/<singleRepo>:index-e2e`), not `<registry>/<singleRepo>:index-e2e` as the phase file sketches: `helm push` appends the chart name to the target, so with `HELM_E2E_REGISTRY=localhost:5000/<namespace>` the charts land one level deeper, and the relative URLs resolve against the parent namespace of the index artifact's reference, which is what makes them work. The phase file's `<registry>/<singleRepo>` sketch read the two names as full URL segments; the implemented form is the one that satisfies the same intent (flat-path registries, relative URLs still working).
- The version range is `>=0.0.0-0` in single-repository mode and `^0.1` otherwise: single mode repackages the fixtures into prerelease versions (`0.1.0-<original name>`), which a caret constraint excludes. The dependency subtest expects the highest fixture version there, which `semver.Compare` computes.
- `search repo` runs with `--devel` for the same prerelease reason; default search skips prereleases.
- The red run was done with a binary built from `main` (`726597fae`) via `HELM_E2E_BIN`, not a worktree rebase: all six subtests fail on it (`repo push` does not exist, no index artifact, `@e2e` unknown), and all pass here.

### Gates

- `make format` clean, `make test-style` 0 issues, `make test` green twice (runs 19 of `plan/baseline.md`, once after the `go.mod` promotion).
- `make test-e2e` green in default, single-repository and ISOLATE modes, for the new test and the full existing suite.

### Review

- One round of 5 comments (2 questions, 3 fixes: README layout list integration, single-repository-mode explanation, a comment tightening), then a fixup commit `8f23f3d20` and approval in round 2.

### For the user: the interop matrix of 8.3

Not filled in. The registries and tools of section 8.3 (zot, Harbor, ECR, ACR, GAR, Artifactory, `oras cp -r`, `skopeo copy --all`, Harbor replication, hauler, and the pre-OCI-1.1 `oras push --image-spec v1.0` shape) are run with a release-candidate binary through the same environment variables; record results in `plan/interop.md`.
