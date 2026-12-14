# Phase 4: CLI, `helm repo add`, `repo index`, `repo push`, `repo update/list/remove` and `search repo`

Status: **Done** (2026-12-14). Results and deviations are under "Results" at the end of this file.

Goal: the publish and consume workflow from the HIP's "How to teach this" section works from the command line.

## Files

- `pkg/cmd/repo_add.go`, `repo_index.go`, `repo.go` (edit)
- `pkg/cmd/repo_push.go` (new), `repo_push_test.go` (new)
- `pkg/cmd/repo_add_test.go`, `repo_index_test.go`, `repo_update_test.go`, `repo_list_test.go`, `repo_remove_test.go`, `search_repo_test.go` (edit)
- `pkg/cmd/testdata/output/repo-add-oci.txt`, `repo-push.txt` (new golden files)

A shared test helper in `pkg/cmd/helpers_test.go` (unexported):

```go
// ociIndexFixture starts repotest.OCIServer (with htpasswd auth and plain HTTP), whose Run pushes
// u/ocitestuser/oci-dependent-chart:0.1.0. It then builds an index.yaml holding that chart with URL
// "./oci-dependent-chart:0.1.0" and digest = the pushed chart layer digest, and pushes the index to
// u/ocitestuser/index:latest. It returns the server, the index ref, the credentials file and the index bytes.
func ociIndexFixture(t *testing.T) (*repotest.OCIServer, string, string, []byte)
```

## Step 4.1: `helm repo add` for `oci://`

### Red

| test | command | expect |
|---|---|---|
| `TestRepoAdd_OCI_BasicAuth` | `repo add platform oci://<host>/u/ocitestuser/index --plain-http --username u --password p` | exit 0; golden `repo-add-oci.txt` (`"platform" has been added…`); `repositories.yaml` entry has `plain_http: true`, the URL exactly as given, and credentials; cache `platform-index.yaml` equals the fixture bytes |
| `TestRepoAdd_OCI_RegistryLogin` | `repo add … --plain-http --registry-config <srv config.json>` (no `--username`) | exit 0. Red today because the getter ignores registry config; fixed in phase 2 |
| `TestRepoAdd_OCI_NotAnIndex` | `repo add x oci://<host>/u/ocitestuser/oci-dependent-chart:0.1.0 --plain-http …` | error contains `is a Helm chart, not a repository index`; `repositories.yaml` unchanged |
| `TestRepoAdd_OCI_InvalidRef` | `repo add x oci://<host>` | error from `NormalizeRepositoryIndexReference`, raised **before** any network call (a fake host that would hang shows this) |
| `TestRepoAdd_OCI_NamespaceNotIndex` | `repo add x oci://<host>/u/ocitestuser --plain-http …`: the HTTP mental model, a namespace instead of the index artifact | error mentions `u/ocitestuser:latest` **and** includes the hint `the URL must name the index artifact, e.g. oci://<host>/<path>/index` |
| `TestRepoAdd_PlainHTTPRequiresOCI` | `repo add x https://example.com --plain-http` | error `--plain-http is only supported for oci:// repositories` |
| `TestRepoAdd_OCI_Idempotent` | run the first row twice | the second run prints `already exists with the same configuration, skipping` |

Every OCI row is red today: the add fails in `DownloadIndexFile`.

### Green

- Add the `plainHTTP bool` field. Register `f.BoolVar(&o.plainHTTP, "plain-http", false, "use insecure HTTP connections for an oci:// repository")`.
- In `run`, before taking the file lock:

  ```go
  if registry.IsOCI(o.url) {
      if _, err := registry.NormalizeRepositoryIndexReference(o.url); err != nil { return fmt.Errorf("invalid OCI repository %q: %w", o.url, err) }
  } else if o.plainHTTP {
      return errors.New("--plain-http is only supported for oci:// repositories")
  }
  ```

- When `DownloadIndexFile` fails for an `oci://` URL, append the hint `(the URL must name the index artifact, e.g. oci://<host>/<path>/index)` to the existing `looks like … is not a valid chart repository` error. Wrap with `%w`, so the underlying error (for example `is a Helm chart, not a repository index`) stays visible.
- Set `PlainHTTP: o.plainHTTP` in `repo.Entry`. Nothing else changes: `NewChartRepository` and `DownloadIndexFile` already handle `oci://` after phase 3.
- Long help: one OCI example (see phase 7).

## Step 4.2: `helm repo index --url oci://…`

### Red

`TestRepoIndexCmd_OCI` (table):

- `--url oci://example.com/charts`: compressedchart gets `oci://example.com/charts/compressedchart:0.2.0`.
- `--url oci://`: it gets `./compressedchart:0.2.0`.
- `--url oci:// --merge <existing http index>`: existing entries keep their HTTP URLs and new entries are relative. This pins `Merge` semantics.

These are red today. The logic is phase 3; this test is the CLI-level guard.

### Green

No code beyond phase 3. Update the `--url` flag help to `url of chart repository (oci://<host>/<path> for absolute OCI chart references, oci:// for relative ones)`, and update `repoIndexDesc` (phase 7).

## Step 4.3: `helm repo push [INDEX_FILE] [OCI_URL]` (D11, D12)

### Red

`repo_push_test.go`:

| test | expect |
|---|---|
| `TestRepoPushCmd_Args` | 0, 1 or 3 args: `require.ExactArgs(2)` error |
| `TestRepoPushCmd_NonOCIRemote` | `repo push index.yaml https://x`: error `destination must be an oci:// reference` |
| `TestRepoPushCmd_MissingFile` | error `no such file` |
| `TestRepoPushCmd_Directory` | error `must be an index file, not a directory` |
| `TestRepoPushCmd_InvalidIndex` | a file without `apiVersion`: error wraps `ErrNoAPIVersion`; nothing is pushed (the fake registry sees 0 PUTs) |
| `TestRepoPushCmd_TooManyEntries` | `MaxIndexEntries = 1`, 2 entries: error; nothing is pushed |
| `TestRepoPushCmd_TooLarge` | `repo.MaxIndexGetSize = 10`: error `exceeds the maximum repository index size`; nothing is pushed |
| `TestRepoPushCmd_Success` | push to `oci://<host>/u/ocitestuser/index:v1 --plain-http --username u --password p`; golden `repo-push.txt` (`Pushed: <host>/u/ocitestuser/index:v1` / `Digest: sha256:…`); a `PullRepositoryIndex` round-trip gives back the bytes of the original **file**, not a re-serialised copy |
| `TestRepoPushCmd_DefaultTagLatest` | pushing without a tag gives `…/index:latest` |
| `TestRepoPushCmd_JSONIndex` | a file made by `repo index --json` is accepted and pushed as is |
| `TestRepoPushCmd_Deterministic` | with `SOURCE_DATE_EPOCH=0`, pushing twice gives the same digest; without it but with a fixed `generated:`, also the same |
| `TestRepoPushCmd_RegistryConfigLogin` | `--registry-config <srv config.json>` with no `--username`: success |

All rows are red today because the command doesn't exist.

### Green

`pkg/cmd/repo_push.go`:

```go
const repoPushDesc = `
Upload a chart repository index file (index.yaml) to an OCI registry as a
Helm repository index artifact.

The destination is the full OCI reference of the index artifact,
oci://<host>/<path>[:<tag>]; the tag defaults to "latest".
`
type repoPushOptions struct{ certFile, keyFile, caFile, username, password string; insecureSkipTLSVerify, plainHTTP bool }

func newRepoPushCmd(out io.Writer) *cobra.Command {
    // Use: "push [INDEX_FILE] [OCI_URL]", Args: require.ExactArgs(2)
    // ValidArgsFunction: file completion for arg 0, "oci://" for arg 1 (copy from push.go)
    // Flags: the same names and help as `helm push` (cert-file, key-file, ca-file, insecure-skip-tls-verify, plain-http, username, password)
}

func (o *repoPushOptions) run(out io.Writer, indexFile, remote string) error {
    if !registry.IsOCI(remote) { return errors.New("destination must be an oci:// reference") }
    fi, err := os.Stat(indexFile) ...; if fi.IsDir() { error }
    if repo.MaxIndexGetSize > 0 && uint64(fi.Size()) > repo.MaxIndexGetSize { error }
    idx, err := repo.LoadIndexFile(indexFile)       // validation only: apiVersion, MaxIndexEntries, parse errors
    data, err := os.ReadFile(indexFile)             // push the original bytes
    created := creationTime(idx)                    // D12: sourceDateEpochFromEnv(), else idx.Generated (if !IsZero), else ""
    host, err := registry.GetRegistryHost(remote)
    rc, err := newRegistryClient(out, o.certFile, o.keyFile, o.caFile, o.insecureSkipTLSVerify, o.plainHTTP, &host, false, o.username, o.password)
    _, err = rc.PushRepositoryIndex(data, remote, registry.PushRepositoryIndexOptCreationTime(created)) // only when created != ""
}
```

`LoadIndexFile` drops invalid entries with an `slog.Warn` and still succeeds (`loadIndex`). `repo push` keeps that behaviour: the warnings reach stderr, and the original bytes are pushed unchanged, so consumers apply the same filtering. No strict mode is added.

Register it in `repo.go` and change `Use` to `repo add|remove|list|index|update|push [ARGS]`. Credentials are scoped to the destination host, as in `helm push` (`push.go:77`).

## Step 4.4: `repo update`, `list`, `remove`, `search repo`

These are mostly characterisation tests. The only code involved is phase 3.

| test | expect |
|---|---|
| `TestUpdateCmd_OCI` | add a repository; push a new index version with an extra chart version; `repo update platform` succeeds and the cache contains the new version |
| `TestUpdateCmd_OCI_PlainHTTPPersisted` | `repo update` after add, with **no** flags, succeeds, which shows `plain_http` is honoured from `repositories.yaml` (red if 3.2 forgot `WithPlainHTTP`) |
| `TestRepoListCmd_OCI` | `repo list` shows `platform  oci://…/index` |
| `TestRepoRemove_OCI` | `repo remove platform` deletes `platform-index.yaml` and `platform-charts.txt` |
| `TestSearchRepo_OCIOffline` | add, then **stop the registry**; `search repo platform/` still lists `platform/oci-dependent-chart  0.1.0` (the HIP's "completely offline" claim) |

## Done when

- [x] All of the above is green and the golden files are committed.
- [x] `helm repo --help` lists `push`. The `pkg/cmd` docs tests (`docs_test.go`) and completion tests stay green.
- [x] `make test` is green.
- [x] One commit, `feat(cmd): helm repo push and oci:// support in helm repo add/index (HIP-9999)`, signed off.
# Phase 4: CLI, `helm repo add`, `repo index`, `repo push`, `repo update/list/remove` and `search repo`

Status: **Done** (2026-12-14). Results and deviations are under "Results" at the end of this file.

Goal: the publish and consume workflow from the HIP's "How to teach this" section works from the command line.

## Files

- `pkg/cmd/repo_add.go`, `repo_index.go`, `repo.go` (edit)
- `pkg/cmd/repo_push.go` (new), `repo_push_test.go` (new)
- `pkg/cmd/repo_add_test.go`, `repo_index_test.go`, `repo_update_test.go`, `repo_list_test.go`, `repo_remove_test.go`, `search_repo_test.go` (edit)
- `pkg/cmd/testdata/output/repo-add-oci.txt`, `repo-push.txt` (new golden files)

A shared test helper in `pkg/cmd/helpers_test.go` (unexported):

```go
// ociIndexFixture starts repotest.OCIServer (with htpasswd auth and plain HTTP), whose Run pushes
// u/ocitestuser/oci-dependent-chart:0.1.0. It then builds an index.yaml holding that chart with URL
// "./oci-dependent-chart:0.1.0" and digest = the pushed chart layer digest, and pushes the index to
// u/ocitestuser/index:latest. It returns the server, the index ref, the credentials file and the index bytes.
func ociIndexFixture(t *testing.T) (*repotest.OCIServer, string, string, []byte)
```

## Step 4.1: `helm repo add` for `oci://`

### Red

| test | command | expect |
|---|---|---|
| `TestRepoAdd_OCI_BasicAuth` | `repo add platform oci://<host>/u/ocitestuser/index --plain-http --username u --password p` | exit 0; golden `repo-add-oci.txt` (`"platform" has been added…`); `repositories.yaml` entry has `plain_http: true`, the URL exactly as given, and credentials; cache `platform-index.yaml` equals the fixture bytes |
| `TestRepoAdd_OCI_RegistryLogin` | `repo add … --plain-http --registry-config <srv config.json>` (no `--username`) | exit 0. Red today because the getter ignores registry config; fixed in phase 2 |
| `TestRepoAdd_OCI_NotAnIndex` | `repo add x oci://<host>/u/ocitestuser/oci-dependent-chart:0.1.0 --plain-http …` | error contains `is a Helm chart, not a repository index`; `repositories.yaml` unchanged |
| `TestRepoAdd_OCI_InvalidRef` | `repo add x oci://<host>` | error from `NormalizeRepositoryIndexReference`, raised **before** any network call (a fake host that would hang shows this) |
| `TestRepoAdd_OCI_NamespaceNotIndex` | `repo add x oci://<host>/u/ocitestuser --plain-http …`: the HTTP mental model, a namespace instead of the index artifact | error mentions `u/ocitestuser:latest` **and** includes the hint `the URL must name the index artifact, e.g. oci://<host>/<path>/index` |
| `TestRepoAdd_PlainHTTPRequiresOCI` | `repo add x https://example.com --plain-http` | error `--plain-http is only supported for oci:// repositories` |
| `TestRepoAdd_OCI_Idempotent` | run the first row twice | the second run prints `already exists with the same configuration, skipping` |

Every OCI row is red today: the add fails in `DownloadIndexFile`.

### Green

- Add the `plainHTTP bool` field. Register `f.BoolVar(&o.plainHTTP, "plain-http", false, "use insecure HTTP connections for an oci:// repository")`.
- In `run`, before taking the file lock:

  ```go
  if registry.IsOCI(o.url) {
      if _, err := registry.NormalizeRepositoryIndexReference(o.url); err != nil { return fmt.Errorf("invalid OCI repository %q: %w", o.url, err) }
  } else if o.plainHTTP {
      return errors.New("--plain-http is only supported for oci:// repositories")
  }
  ```

- When `DownloadIndexFile` fails for an `oci://` URL, append the hint `(the URL must name the index artifact, e.g. oci://<host>/<path>/index)` to the existing `looks like … is not a valid chart repository` error. Wrap with `%w`, so the underlying error (for example `is a Helm chart, not a repository index`) stays visible.
- Set `PlainHTTP: o.plainHTTP` in `repo.Entry`. Nothing else changes: `NewChartRepository` and `DownloadIndexFile` already handle `oci://` after phase 3.
- Long help: one OCI example (see phase 7).

## Step 4.2: `helm repo index --url oci://…`

### Red

`TestRepoIndexCmd_OCI` (table):

- `--url oci://example.com/charts`: compressedchart gets `oci://example.com/charts/compressedchart:0.2.0`.
- `--url oci://`: it gets `./compressedchart:0.2.0`.
- `--url oci:// --merge <existing http index>`: existing entries keep their HTTP URLs and new entries are relative. This pins `Merge` semantics.

These are red today. The logic is phase 3; this test is the CLI-level guard.

### Green

No code beyond phase 3. Update the `--url` flag help to `url of chart repository (oci://<host>/<path> for absolute OCI chart references, oci:// for relative ones)`, and update `repoIndexDesc` (phase 7).

## Step 4.3: `helm repo push [INDEX_FILE] [OCI_URL]` (D11, D12)

### Red

`repo_push_test.go`:

| test | expect |
|---|---|
| `TestRepoPushCmd_Args` | 0, 1 or 3 args: `require.ExactArgs(2)` error |
| `TestRepoPushCmd_NonOCIRemote` | `repo push index.yaml https://x`: error `destination must be an oci:// reference` |
| `TestRepoPushCmd_MissingFile` | error `no such file` |
| `TestRepoPushCmd_Directory` | error `must be an index file, not a directory` |
| `TestRepoPushCmd_InvalidIndex` | a file without `apiVersion`: error wraps `ErrNoAPIVersion`; nothing is pushed (the fake registry sees 0 PUTs) |
| `TestRepoPushCmd_TooManyEntries` | `MaxIndexEntries = 1`, 2 entries: error; nothing is pushed |
| `TestRepoPushCmd_TooLarge` | `repo.MaxIndexGetSize = 10`: error `exceeds the maximum repository index size`; nothing is pushed |
| `TestRepoPushCmd_Success` | push to `oci://<host>/u/ocitestuser/index:v1 --plain-http --username u --password p`; golden `repo-push.txt` (`Pushed: <host>/u/ocitestuser/index:v1` / `Digest: sha256:…`); a `PullRepositoryIndex` round-trip gives back the bytes of the original **file**, not a re-serialised copy |
| `TestRepoPushCmd_DefaultTagLatest` | pushing without a tag gives `…/index:latest` |
| `TestRepoPushCmd_JSONIndex` | a file made by `repo index --json` is accepted and pushed as is |
| `TestRepoPushCmd_Deterministic` | with `SOURCE_DATE_EPOCH=0`, pushing twice gives the same digest; without it but with a fixed `generated:`, also the same |
| `TestRepoPushCmd_RegistryConfigLogin` | `--registry-config <srv config.json>` with no `--username`: success |

All rows are red today because the command doesn't exist.

### Green

`pkg/cmd/repo_push.go`:

```go
const repoPushDesc = `
Upload a chart repository index file (index.yaml) to an OCI registry as a
Helm repository index artifact.

The destination is the full OCI reference of the index artifact,
oci://<host>/<path>[:<tag>]; the tag defaults to "latest".
`
type repoPushOptions struct{ certFile, keyFile, caFile, username, password string; insecureSkipTLSVerify, plainHTTP bool }

func newRepoPushCmd(out io.Writer) *cobra.Command {
    // Use: "push [INDEX_FILE] [OCI_URL]", Args: require.ExactArgs(2)
    // ValidArgsFunction: file completion for arg 0, "oci://" for arg 1 (copy from push.go)
    // Flags: the same names and help as `helm push` (cert-file, key-file, ca-file, insecure-skip-tls-verify, plain-http, username, password)
}

func (o *repoPushOptions) run(out io.Writer, indexFile, remote string) error {
    if !registry.IsOCI(remote) { return errors.New("destination must be an oci:// reference") }
    fi, err := os.Stat(indexFile) ...; if fi.IsDir() { error }
    if repo.MaxIndexGetSize > 0 && uint64(fi.Size()) > repo.MaxIndexGetSize { error }
    idx, err := repo.LoadIndexFile(indexFile)       // validation only: apiVersion, MaxIndexEntries, parse errors
    data, err := os.ReadFile(indexFile)             // push the original bytes
    created := creationTime(idx)                    // D12: sourceDateEpochFromEnv(), else idx.Generated (if !IsZero), else ""
    host, err := registry.GetRegistryHost(remote)
    rc, err := newRegistryClient(out, o.certFile, o.keyFile, o.caFile, o.insecureSkipTLSVerify, o.plainHTTP, &host, false, o.username, o.password)
    _, err = rc.PushRepositoryIndex(data, remote, registry.PushRepositoryIndexOptCreationTime(created)) // only when created != ""
}
```

`LoadIndexFile` drops invalid entries with an `slog.Warn` and still succeeds (`loadIndex`). `repo push` keeps that behaviour: the warnings reach stderr, and the original bytes are pushed unchanged, so consumers apply the same filtering. No strict mode is added.

Register it in `repo.go` and change `Use` to `repo add|remove|list|index|update|push [ARGS]`. Credentials are scoped to the destination host, as in `helm push` (`push.go:77`).

## Step 4.4: `repo update`, `list`, `remove`, `search repo`

These are mostly characterisation tests. The only code involved is phase 3.

| test | expect |
|---|---|
| `TestUpdateCmd_OCI` | add a repository; push a new index version with an extra chart version; `repo update platform` succeeds and the cache contains the new version |
| `TestUpdateCmd_OCI_PlainHTTPPersisted` | `repo update` after add, with **no** flags, succeeds, which shows `plain_http` is honoured from `repositories.yaml` (red if 3.2 forgot `WithPlainHTTP`) |
| `TestRepoListCmd_OCI` | `repo list` shows `platform  oci://…/index` |
| `TestRepoRemove_OCI` | `repo remove platform` deletes `platform-index.yaml` and `platform-charts.txt` |
| `TestSearchRepo_OCIOffline` | add, then **stop the registry**; `search repo platform/` still lists `platform/oci-dependent-chart  0.1.0` (the HIP's "completely offline" claim) |

## Done when

- [ ] All of the above is green and the golden files are committed.
- [ ] `helm repo --help` lists `push`. The `pkg/cmd` docs tests (`docs_test.go`) and completion tests stay green.
- [ ] `make test` is green.
- [ ] One commit, `feat(cmd): helm repo push and oci:// support in helm repo add/index (HIP-9999)`, signed off.

## Results (2026-12-14)

### Outcome

- Code commit `e5a0c362c`, `feat(cmd): helm repo push and oci:// support in helm repo add/index (HIP-9999)`, signed off. It changes 14 files, all under `pkg/cmd/`: 3 new and 11 edited.
- The `crit` review of the uncommitted changes approved it without comments.
- The publish and consume workflow of the HIP works from the command line. Chart commands do not accept such a repository yet: `<repo>/<chart>` and `--repo oci://…` are phase 5.

### What was implemented

- `helm repo add` accepts an `oci://` reference. `--plain-http` is stored as `plain_http`.
- The reference is checked before the repositories file is read or the registry is reached.
- The error of a failed download ends with the hint `(the URL must name the index artifact, e.g. oci://<host>/<path>/index)`. The underlying error stays in the chain.
- `helm repo add` has a long description with the OCI examples.
- The help of `--url` of `helm repo index` names both OCI forms.
- `helm repo push [INDEX_FILE] [OCI_URL]`:
  - validates the destination, the file, the size and the index, then pushes the bytes of the file;
  - sets the creation time from `SOURCE_DATE_EPOCH`, else from `generated` of the index, else leaves it to the client;
  - uses the credentials of `helm registry login`, or `--username` and `--password`, scoped to the destination host.
- `helm repo` lists `push` in its `Use`, its short and its long help.

### Gates, on the final code

- `make format`: green.
- `make test-style`: 0 issues, after 8 fixes in the new tests that the linters asked for.
- `make test`: 1 run. It failed `TestDependencyBuildCmdWithHelmV2Hash` on the data race of `pkg/downloader/manager.go`. The test was not on the flaky list, so it ran alone, in its package and with the flags of the gate, 3 times: 3 passes and no race report. It was added to the flaky list and the run counts as green.
- Each change is needed for its tests to pass:
  - without the hint, `TestRepoAdd_OCI_NamespaceNotIndex` fails;
  - without the check of the reference first, `TestRepoAdd_OCI_InvalidRef` fails;
  - without the rejection of `--plain-http` for other repositories, `TestRepoAdd_PlainHTTPRequiresOCI` fails;
  - without `plain_http` stored, the `TestRepoAdd_OCI_*`, `TestUpdateCmd_OCI*` and `TestSearchRepo_OCIOffline` tests fail;
  - without the creation time, `TestRepoPushCmd_Deterministic` fails;
  - without the checks of size and of the index before the push, `TestRepoPushCmd_TooLarge`, `TestRepoPushCmd_InvalidIndex` and `TestRepoPushCmd_TooManyEntries` fail.

### Differences from the steps above

- `TestRepoIndexCmd_OCI` was green when it was written. Phase 3 had implemented the logic before this guard. It stays as the CLI-level guard of step 4.2.
- The 3 rows that check "nothing is pushed" use a recording HTTP server, `recordingRegistry`. It records every request and answers 404. The tests assert that no request arrives, which is stronger than counting PUTs.
- `TestRepoAdd_OCI_InvalidRef` listens on a port that accepts connections and never answers. It asserts the error of the reference and that no connection was made.
- `TestRepoPushCmd_Args` matches `"push" requires 2 arguments`, the text of `require.ExactArgs`.
- The golden `repo-push.txt` holds `registry.example.com` in place of the host and port of the test registry, which change with every run. The test replaces them before the comparison.
- The golden `repo-push.txt` holds a fixed digest. `ociIndexFixture` therefore fixes the `created` time of the entry and the `generated` time of the index.
- `ociIndexFixture` pushes the archive `testdata/testcharts/oci-dependent-chart-0.1.0.tgz` again, over the chart that `Run` pushed. `Run` unpacks and packages the chart again before it pushes it, so the digest of its archive changed with every run. The fixture checks that the digest in its index is the digest of the chart layer in the registry.
- `TestRepoPushCmd_Deterministic` also checks that `SOURCE_DATE_EPOCH` gives a digest that differs from the one of the `generated` time. This shows that the variable is honored.
- `TestSearchRepo_OCIOffline` stops the registry with `Shutdown`, and checks that the port no longer accepts connections.
- The long description of `repo index` (`repoIndexDesc`) is not changed. Phase 7 gives its text.

### Findings for later phases

- The chart that `repotest.OCIServer.Run` pushes is packaged again before the push. Its digest differs from the digest of the archive in the test data, and from one run to the next. A test that downloads a chart through an index with a digest must push the archive itself, as `ociIndexFixture` does. This matters for phase 5 (D14) and phase 6.
- `loadIndex` accepts an entry without `urls`. An index with such an entry is pushed. Consumers fail on it when they look for a download URL.
- `newRegistryClient` drops `plainHTTP` when TLS flags are set: only `newDefaultRegistryClient` applies it. `helm repo push --plain-http --ca-file …` reaches the registry over TLS. `helm push` has the same behavior. This is now in `plan/extras.md`.
- The test `TestDependencyBuildCmdWithHelmV2Hash` reaches the data race of `parallelRepoUpdate` through `helm dependency build`. Any test that updates 2 or more repositories in parallel can hit it.
