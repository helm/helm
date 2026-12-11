# Phase 0 baseline — HIP-9999, branch `hip-9999-oci-index`

Status: **final** (2026-12-11). Steps 1 to 4 are complete. The flaky list for judging later phases is in step 3.

## Environment

| Item | Value |
|---|---|
| Date | 2026-12-11 |
| Base commit | `726597fae` (`main`, "chore(deps): bump github.com/distribution/distribution/v3 from 3.1.2 to 3.1.3 (#33027)") |
| OS / arch | macOS, arm64 |
| Go | go1.27.5 (go.mod: `go 1.27.0`) |
| golangci-lint | v2.15.0 (CI pins v2.14.0) |
| Sandbox | nono, with the test environment described at the end of this file |

## Step 1 — branch

`git switch -c hip-9999-oci-index` from `main` at `726597fae`. The working tree held only the untracked `PLAN.md`, `RESEARCH.md` and `plan/`. No stash, no pre-existing branch of that name.

## Step 2 — `make test-style`

Exit code 0 (52 s). Full log: `/tmp/helm-baseline-test-style.log`.

- golangci-lint: `0 issues.`
- `scripts/validate-license.sh`: passed (no output).
- Warnings: only the version notice `Warning: golangci-lint version is v2.15.0 (expected v2.14.0 from CI)`, which is expected (`PLAN.md`, "Style"). No lint finding depends on it at this commit.
- Repeated after `plan/testenv.sh` was added. Without the Apache licence header the script failed `scripts/validate-license.sh`, which checks every `.sh` file, untracked ones included; with the header the gate passes with `0 issues.` again.

## Step 3 — flaky-test detection

Command, run one run at a time with nothing else running. The flags are those of the `make test` gate, not only the `-count=1` of `PLAN.md`:

```sh
for i in $(seq 1 10); do plan/testenv.sh make test-unit TESTFLAGS='-shuffle=on -count=1 -race' > /tmp/helm-baseline-$i.log 2>&1; echo "run $i: $?"; done
```

| Run | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 |
|---|---|---|---|---|---|---|---|---|---|---|
| Exit code | 0 | 0 | 0 | 0 | 0 | 0 | 0 | 2 | 0 | 0 |
| Seconds | 289 | 200 | 206 | 203 | 202 | 201 | 203 | 176 | 205 | 204 |
| Failing test | | | | | | | | `TestUpgradeDependencyUpdateOCINoPanic` | | |

Every run covers the same 72 packages: 60 with tests and 12 without test files, plus the two runs with `ldflags` from the `test-unit` target. There is no panic and no build or setup failure in any run. Logs: `/tmp/helm-baseline-{1..10}.log`.

### Flaky tests

**`TestUpgradeDependencyUpdateOCINoPanic`** (`pkg/cmd`), failing in 1 of 10 runs (run 8).

- Symptom: `race detected during execution of test`, with two `WARNING: DATA RACE` reports. Both racing accesses are at `pkg/downloader/manager.go:706`.
- Cause: `(*Manager).parallelRepoUpdate` starts one goroutine per repository, and each prints its result to the same `m.Out` writer with nothing synchronising them.
- Reached by `helm upgrade --install --dependency-update`, as in this test, and by `helm repo update`. Phase 4 adds tests for the latter.
- Not seen in the 12 runs made without `-race`.

**`TestConcurrencyDownloadIndex`** (`pkg/repo/v1`), failing in 0 of 10 runs here and in 2 of the 10 earlier runs made without `-race` and shuffle (runs 8 and 9 of those).

- Symptom: `Failed to download index file to` with `Get "http://127.0.0.1:<port>/index.yaml": dial tcp 127.0.0.1:<port>: connect: connection reset by peer`.
- Cause: `pkg/repo/v1/chartrepo_test.go` calls `DownloadIndexFile()` from 150 goroutines against one `httptest` server. The reset happens while dialling, which points at the loopback listen backlog giving way under that many connection attempts. Whether the sandbox's network mediation contributes was not determined.

### Broken on `main`

None. No test failed in every run.

### Use in later phases

A failure of one of these two tests counts as the pre-existing failure only when the symptom is the same: `race detected during execution of test` at `manager.go:706` for the first, `connection reset by peer` for the second. Any other failure, including either test failing for another reason, is a regression.

## Step 4 — Go module cache

`go test ./pkg/repo/v1/ -run TestResolveReferenceURL` → `ok helm.sh/helm/v4/pkg/repo/v1 0.628s`, exit code 0. The suites in step 3 also built and ran without downloading any module, so `go.mod` and `go.sum` are satisfied from the cache.

## Test environment: `plan/testenv.sh`

Every test command runs through `plan/testenv.sh`, as the ground rules in `PLAN.md` say. It changes two environment variables and nothing else.

### Why it is needed

Run without it inside this sandbox, the suite fails 24 tests in every run, all on paths the sandbox denies:

| Group | Tests | What the suite wants | `nono why --self` |
|---|---|---|---|
| Keychain | 9 in `pkg/registry`, 10 OCI tests in `pkg/cmd` | the macOS login keychain, through `docker-credential-osxkeychain` | `~/Library/Keychains`: `DENIED`, `filesystem_deny` |
| kubeconfig | 4 `TestReleaseTestingGetPodLogs_*` in `pkg/action` | to read `~/.kube/config` | `~/.kube`: `DENIED`, `filesystem_deny` |
| Helm data home | `TestLocalInstallerNotAFolder` in `internal/plugin/installer` | `~/Library/helm`, the default `HELM_DATA_HOME` on macOS | not granted |

The ten runs made in that state are kept as `/tmp/helm-baseline-bare-{1..10}.log`. They are also the runs in which `TestConcurrencyDownloadIndex` failed twice.

### What the script does

1. **`PATH`.** oras-go uses the platform's native credential helper only when it is on `PATH` when `NewClient` runs: `docker-credential-osxkeychain` on macOS, `docker-credential-pass` or `docker-credential-secretservice` on Linux, `docker-credential-wincred` on Windows. Otherwise it writes credentials to the `config.json` the tests name, which Helm allows in plaintext. Upstream CI (`ubuntu-latest`) has no helper, so this is also how the suite behaves there.
2. **`KUBECONFIG`.** It points at a minimal kubeconfig under `$HELM_TESTENV_DIR` (`/tmp/helm-testenv` by default) whose server is `http://127.0.0.1:1`, where nothing listens. Tests that load a kubeconfig read that file. It must exist: Helm hands `KUBECONFIG` to client-go as an explicit path, and a missing file fails the tests with `stat …: no such file or directory`. With no kubeconfig at all they pass as well, because cli-runtime falls back to a default address, so the outcome equals the CI one.

### How the script treats `PATH`

It keeps every entry in order and changes only what hides the helpers:

- A directory it can list that contains a `docker-credential-*` helper is replaced by a mirror of its entries without the helpers, under `$HELM_TESTENV_DIR/mirror`. The mirror is rebuilt when the directory gains or changes entries.
- A directory it cannot list is kept, unless a helper is reachable in it by its exact name; such a directory is dropped, because it cannot be mirrored.
- Before running the command, the script checks that no helper resolves in the resulting `PATH` and stops if one does.

On this machine the result is that `/opt/homebrew/bin` is replaced by its mirror and `~/.rd/bin` is dropped. Everything else is kept, including nono's command-mediation directory and `~/go/bin`. A fixed list of directories was tried first and is **not** suitable: it would silently drop both of those.

### Rules

- Do not grant keychain access.
- Do not set `HELM_DATA_HOME` for the suite. It would fix `TestLocalInstallerNotAFolder`, but `TestDataPath` and `TestHelmHome` in `pkg/helmpath` assert the default `~/Library/helm` and the `XDG_DATA_HOME` override, and need the variable unset.
- `TestLocalInstallerNotAFolder` needs `~/Library/helm`, granted with `--allow ~/Library/helm` when the session starts. The test creates `~/Library/helm/plugins` if it is missing, because it is the only test of its group that does not call `ensure.HelmHome`.
- The script is for the unit suite. It must not be used for a manual `helm registry login`, or for `make test-e2e` with `HELM_E2E_KUBERNETES` set, which expects the real kubecontext.

### Follow-ups outside this plan

Not implemented here. They are candidates for `plan/extras.md` and were not added to it.

- `(*Manager).parallelRepoUpdate` prints to a shared writer from several goroutines (the first flaky test).
- `TestConcurrencyDownloadIndex` depends on the loopback listen backlog.
- `TestLocalInstallerNotAFolder` does not call `ensure.HelmHome` and works in the user's real `HELM_DATA_HOME`.
