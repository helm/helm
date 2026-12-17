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

**Found after the baseline**, in full runs made during the phases. Each one passed every time it was run alone, in its package and with the gate's flags, 3 runs or more. `TestInvalidYaml` also passed 40 runs with and 40 runs without artificial CPU load. The runs in which they failed are under "Observed during phase 1" below.

- **`TestUpgradeRelease_Success`** (`pkg/action`). Symptom: at `upgrade_test.go:80`, the release status is `failed` instead of `deployed`.
- **`TestDependencyBuildCmdWithHelmV2Hash`** (`pkg/cmd`), found in phase 4. It failed in 1 of 1 full run of phase 4 and in 1 of 4 of phase 5. Symptom: `race detected during execution of test`, with two `WARNING: DATA RACE` reports at `pkg/downloader/manager.go:706` and `:710`. This is the race of `TestUpgradeDependencyUpdateOCINoPanic`, reached by `helm dependency build`.
- **`TestInvalidYaml`** (`internal/chart/v3/lint`). Symptom: `RunAll` on `rules/testdata/albatross` returns no message, where one is expected (`lint_test.go:97`).
- **`TestStatusWaitMixedResources`** (`pkg/kube`), in its subtest `waitForDelete_fails_when_cluster-scoped_resource_included`. Symptom: the error is `reporter failed to start: event funnel closed: context canceled` instead of the one about cluster-wide list permissions (`statuswait_test.go:959`).
- **`TestRegistryScopeTestSuite`** (`pkg/registry`). Symptom: every test of the suite fails with `timeout waiting for auth request`; the request for the authentication token never reaches the test's auth server.
- **`TestTLSRegistryClientTestSuite`** (`pkg/registry`). Symptom: `Test_1_Login` accepts bad credentials, and the other tests fail with `tls: failed to verify certificate`. Something other than the test registry seems to answer on its port, which would be a weakness of the test setup.

What causes these five was not determined. All of them failed on a day when the machine was short of memory, as described below.

### Broken on `main`

None. No test failed in every run.

### Use in later phases

A failure of a test on the flaky list counts as the pre-existing failure only when the symptom is the same. The same test failing for another reason does not.

Any other failure is not a regression yet. Run the test alone, in its package and with the flags of the `make test` gate, 3 times:

- it passes every time: the failure is environmental. Add the test and its symptom to this list, and the gate counts as green;
- it fails every time: the phase is not green until the cause is found and fixed.

This rule is temporary. `PLAN.md`, phase 0, step 3, says the same.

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
- `TestLocalInstallerNotAFolder` needs `~/Library/helm`, granted when the session starts: with `--allow ~/Library/helm` until phase 0, and with the `pi-helm` profile since. The profile also grants `~/go/bin/goimports`, which `make format` runs, and the Go module cache `~/go/pkg`. The test creates `~/Library/helm/plugins` if it is missing, because it is the only test of its group that does not call `ensure.HelmHome`.
- The script is for the unit suite. It must not be used for a manual `helm registry login`, or for `make test-e2e` with `HELM_E2E_KUBERNETES` set, which expects the real kubecontext.

### Observed during phase 1 (2026-12-11)

The full suite failed in 3 of 5 `make test` runs with the phase 1 changes, in 1 of 3 runs with the phase 2 changes, in 2 of 2 runs with the phase 3 changes, in 1 of 1 runs with the phase 4 changes, in 2 of 4 runs with the phase 5 changes, in 0 of 2 runs with the phase 6 changes, in 0 of 1 run with the phase 7 changes, in 0 of 1 run with the phase 8 changes, and in 2 of 2 runs on the unchanged base commit. In phases 3, 4 and 5, each failing test was judged green under the rule. Phase 5 also had one run that no test failed and that does not count, because a package reached the time limit of `go test`. Each failure was on tests that were on neither list above when it happened:

| Run | Code | Failed tests |
|---|---|---|
| 1 | phase 1 | `TestInvalidYaml`, `TestUpgradeRelease_Success` |
| 2 | phase 1 | none |
| 3 | phase 1 | `TestRegistryScopeTestSuite`: all 4 of its tests |
| base 1 | unchanged `c944852d8` | `TestUpgradeRelease_Success` |
| base 2 | unchanged `c944852d8` | `TestStatusWaitMixedResources`, `TestTLSRegistryClientTestSuite` |
| 4 | phase 1, final code | none |
| 5 | phase 1, after a change to comments only | `TestUpgradeRelease_Success`, with the symptom recorded above |
| 6 | phase 2, before a fix to the new test | `TestOCIGetter_AdHocCredentials`: a data race in the fake registry of the new test, fixed in the phase |
| 7 | phase 2, final code | none |
| 8 | phase 2, after a change to a comment only | none |
| 9 | phase 3 | `TestUpgradeDependencyUpdateOCINoPanic`, with the symptom recorded above |
| 10 | phase 3, final code | `TestUpgradeRelease_Success`, with the symptom recorded above |
| 11 | phase 4, final code | `TestDependencyBuildCmdWithHelmV2Hash`: data race in `pkg/downloader/manager.go`, the one recorded for `TestUpgradeDependencyUpdateOCINoPanic` |
| 12 | phase 5 | `TestDependencyBuildCmdWithHelmV2Hash`, with the symptom recorded above |
| 13 | phase 5 | no test. `pkg/cmd` stopped at the limit of `go test` of 10 minutes, after 603 s |
| 14 | phase 5, with the password hash of the test registries at the lowest cost | none |
| 15 | phase 5, final code, after a change to a comment only | none |
| 16 | phase 6 | none |
| 17 | phase 6, final code, after a change to comments only | none |
| 18 | phase 7 (comments and help text only) | none |
| 19 | phase 8 (an e2e build-tag test and a promoted dependency) | none |

- The "base" runs are the full unit suite on the unchanged base commit, in a temporary worktree.
- Each failing test passed when it ran alone, so all of them were judged environmental and added to the flaky list.
- Run 5 counts as green under the rule in `PLAN.md`, because the test was on the flaky list with the same symptom.
- Run 6 does not count under the rule. The test was new and its fake registry had a data race, which is a defect and not the environment. No test was added to the flaky list in phase 2.
- Runs 9 and 10 count as green under the rule. Both tests were on the flaky list with the same symptom. Phase 3 changes `pkg/repo/v1`, which `pkg/downloader` uses, so run 9 was checked: its race is the recorded one, in `pkg/downloader/manager.go`. No test was added to the flaky list in phase 3.
- Run 11 was not on the flaky list, so the rule was applied in full. `TestDependencyBuildCmdWithHelmV2Hash` ran alone, in its package and with the flags of the gate, 3 times: 3 passes and no race report. It was added to the flaky list with its symptom. The race is the one of `parallelRepoUpdate`. It is in code that phase 4 does not change.
- Run 12 counts as green under the rule. The test was on the flaky list, with the same symptom: 2 race reports, at `pkg/downloader/manager.go:706` and `:710`.
- Run 13 does not count. No test failed: `go test` stopped the package with `panic: test timed out after 10m0s`. The duration of the package was the cause. The tests of phases 4 and 5 start about 35 registries. Each hashes a password with bcrypt at the default cost on every start, and the registry checks the hash on every request that presents the password. With the lowest cost (`bdadbb21b`), the 49 tests of `pkg/cmd` that use a registry went from 66.8 s to 2.9 s, and the package from 601 s to 99 s in the full run. Stopping a registry also took about 6 s after a chart pull, so the tests now stop registries with a deadline.
- Runs 14 and 15 are green, with no failure and no race report. The whole suite took 265 s and 260 s. Run 12 took 633 s.
- Runs 16 and 17 are green, with no failure and no race report. The whole suite took 268 s and 266 s. No test was added to the flaky list in phase 6.
- Run 18 is green, with no failure and no race report, in 257 s. Phase 7 changes comments and help text only.
- Run 19 is green, with no failure and no race report. Phase 8 adds an `e2e` build-tag test, which `make test` does not compile, and promotes `golang.org/x/mod` to the direct dependencies.
- `TestUpgradeRelease_Success` is the only one that failed on both the phase 1 code and the base commit.
- The state of the machine is the likely cause, and was not proven. At the time, no test was running and the load average was still about 6 on 8 CPUs. The machine had about 0.1 GiB of free memory, 4 GiB of compressed memory and 3.9 GiB of swap in use, out of 16 GiB. Tests of the registry suites that took about 2 s at noon took between 10 s and 40 s then. Which processes used the memory could not be seen from inside the sandbox.
- The logs, which do not survive a reboot: `/tmp/helm-phase1-test.log`, `/tmp/helm-phase1-test-{2..5}.log`, `/tmp/helm-phase2-test-{1..3}.log`, `/tmp/helm-phase3-test-{1,2}.log`, `/tmp/helm-phase4-test-1.log`, `/tmp/helm-phase5-test-{1..4}.log`, `/tmp/helm-phase6-test-{1,2}.log`, `/tmp/helm-phase7-test-1.log`, `/tmp/helm-phase8-test-{1,2}.log` and `/tmp/helm-base-test-{1,2}.log`.

### Follow-ups outside this plan

Not implemented here. The three found in the baseline are in `plan/extras.md`.

- `(*Manager).parallelRepoUpdate` prints to a shared writer from several goroutines (the first flaky test).
- `TestConcurrencyDownloadIndex` depends on the loopback listen backlog.
- `TestLocalInstallerNotAFolder` does not call `ensure.HelmHome` and works in the user's real `HELM_DATA_HOME`.
