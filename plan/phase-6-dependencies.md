# Phase 6: `Chart.yaml` dependencies resolved through an OCI index

Status: **Done** (2026-12-14). Results and deviations are under "Results" at the end of this file.

Goal: implement the HIP §3 dependency table, with index-digest verification for index-backed dependencies (D14).

| `dependencies[].repository` | Behaviour after this phase |
|---|---|
| `oci://…` that matches no entry in `repositories.yaml` | HIP-0006 prefix `<repository>/<name>:<version>`, unchanged |
| `@name` or `alias:name` pointing at an `oci://` entry | resolved through that entry's cached index |
| `oci://…` equal to an `oci://` entry's URL after D3 normalisation (so `…/index` and `…/index:latest` match) | resolved through the cached index |

## Files

- `pkg/downloader/manager.go`: `resolveRepoNames`, `findChartURL`, `downloadAll`
- `internal/resolver/resolver.go`: `Resolve`
- Tests: `pkg/downloader/manager_test.go`, `internal/resolver/resolver_test.go`, `pkg/cmd/dependency_update_test.go`, `pkg/cmd/dependency_build_test.go`
- Fixtures: `pkg/downloader/testdata/oci-index/{repositories.yaml,repository/platform-index.yaml}` and `internal/resolver/testdata/repository/platform-index.yaml`

## Why it doesn't work today (from reading the code)

1. `resolveRepoNames` handles `IsOCI(dd.Repository)` **before** the alias and URL matching loop (`manager.go:594`), so an `oci://` dependency can never match an entry. For `@name` the loop rewrites `dd.Repository = repo.URL` (`:605`), which is now an `oci://` URL.
2. `resolver.Resolve` then tests `!registry.IsOCI(d.Repository)` (`resolver.go:124`). The rewritten alias therefore goes down the tag-listing branch: `Tags("<index-ref>/<name>")`, the wrong repository. Line 178 also skips the "has URLs" check for every OCI dependency.
3. `findChartURL` returns early with `<repoURL>/<name>:<version>` for any `oci://` `repoURL` (`:726`), before it looks at the cached indexes.
4. `downloadAll` injects `m.RegistryClient` for every OCI chart URL (`:352-359`). That client is built from CLI flags with `registryHost == nil`, so it carries no entry credentials (`dependency_update.go:67`). The entry's credentials and `plain_http` are lost.
5. `parseOCIRef`'s regex (`:380`) splits `oci://h/x/chart@sha256:abc` into `oci://h/x/chart@sha256` and the "tag" `abc`.
6. `downloadAll` calls `DownloadTo`, which never checks the index `digest`; for an `oci://` `churl` the index entry isn't even known there.

## Step 6.1: `resolveRepoNames` (D10)

### Red

Add rows to `TestGetRepoNames` (manager_test.go), using the new `testdata/oci-index/repositories.yaml`, which has the entry `platform: oci://h.io/team/index` and `plain_http: true`:

| dependency `repository` | want `reposMap[name]` | want `dd.Repository` afterwards |
|---|---|---|
| `@platform` | `platform` | `oci://h.io/team/index` (existing rewrite) |
| `alias:platform` | `platform` | `oci://h.io/team/index` |
| `oci://h.io/team/index` | `platform` | unchanged |
| `oci://h.io/team/index:latest` | `platform` | unchanged |
| `oci://h.io/team` (prefix) | `oci://h.io/team` | unchanged (HIP-0006; green today, kept as a regression guard) |
| `oci://other.io/x` | `oci://other.io/x` | unchanged |

Today `@platform` already gives `platform` and passes by accident. The three `oci://h.io/team/index*` rows are red.

### Green

Move the `IsOCI` short-circuit below the loop. Inside the loop, extend the URL match:

```go
} else if urlutil.Equal(repo.URL, dd.Repository) || ociIndexRefEqual(repo.URL, dd.Repository) {
```

and after the loop:

```go
if !found && registry.IsOCI(dd.Repository) { reposMap[dd.Name] = dd.Repository; continue }
```

```go
// ociIndexRefEqual reports whether a and b are both oci:// and name the same index artifact after normalisation.
func ociIndexRefEqual(a, b string) bool {
    if !registry.IsOCI(a) || !registry.IsOCI(b) { return false }
    na, errA := registry.NormalizeRepositoryIndexReference(a)
    nb, errB := registry.NormalizeRepositoryIndexReference(b)
    return errA == nil && errB == nil && na == nb
}
```

## Step 6.2: `resolver.Resolve`

### Red

Add rows to `TestResolve`. `repoNames` gains `"ocichart": "platform"`, and the fixture `platform-index.yaml` lists `ocichart` 0.1.0, 0.2.0 and 1.0.0 with `./ocichart:<v>` URLs, plus a 0.3.0 entry with **no** URLs.

| req | want |
|---|---|
| `{ocichart, oci://h.io/team/index, ^0.1}` | lock `{ocichart, oci://h.io/team/index, 0.2.0}` |
| `{ocichart, oci://h.io/team/index, ~0.3}` | error `can't get a valid version` (the URL-less entry is skipped) |
| `{missing, oci://h.io/team/index, 1.0.0}` with `repoNames["missing"]="platform"` | error `chart not found in repo` |

Today all three are red: the resolver calls `registryClient.Tags("h.io/team/index/ocichart")`.

### Green

```go
repoName := repoNames[d.Name]
directOCI := registry.IsOCI(d.Repository) && repoName == d.Repository // set by resolveRepoNames for unmanaged OCI
...
if !directOCI {            // was: !registry.IsOCI(d.Repository)
    // existing index branch, unchanged
}
...
if err != nil || (!directOCI && len(ver.URLs) == 0) {   // was: !registry.IsOCI(d.Repository)
```

The early `repoName == "" && d.Repository != ""` bypass is above this point and is unchanged.

## Step 6.3: `findChartURL`

### Red

Add rows to `TestFindChartURL`:

- `findChartURL("ocichart", "0.2.0", "oci://h.io/team/index", repos)`, where `repos` has `platform` with the fixture index, returns `URL: oci://h.io/team/ocichart:0.2.0`, the entry's credentials, `PlainHTTP: true`, `OCIIndex: true` and `Digest:` equal to the fixture's. Red today: it returns the prefix form `oci://h.io/team/index/ocichart:0.2.0`.
- An unmanaged `oci://other.io/x` still returns `oci://other.io/x/ocichart:0.2.0` with `OCIIndex: false` and an empty `Digest`.

### Green

- The function already returns 9 values and needs 3 more (`plainHTTP`, `ociIndex`, `digest`). Change the unexported signature to return a small unexported struct instead:

  ```go
  type chartURLResult struct {
      URL, Username, Password, CAFile, CertFile, KeyFile, Digest string
      InsecureSkipTLSVerify, PassCredentialsAll, PlainHTTP, OCIIndex bool
  }
  func (m *Manager) findChartURL(name, version, repoURL string, repos map[string]*repo.ChartRepository) (chartURLResult, error)
  ```

  Update `downloadAll` and `TestFindChartURL`, the only callers. Field values for existing paths are unchanged, and `Digest` is set only on the configured-repository path.
- Delete the early OCI return and replace it with a fallback **after** the loop over `repos` and before `FindChartInRepoURL`: `if registry.IsOCI(repoURL) { return prefix form, OCIIndex: false }`.
- Loop match: `urlutil.Equal(repoURL, cr.Config.URL) || ociIndexRefEqual(repoURL, cr.Config.URL)`. Resolve the chart URL against `cr.Config.URL`, not `repoURL`, so that the entry's canonical URL is the base. Set `PlainHTTP = cr.Config.PlainHTTP`, `OCIIndex = registry.IsOCI(cr.Config.URL)` and `Digest = ve.Digest`.

## Step 6.4: `downloadAll`, entry settings and digests

### Red

Cmd-level tests, using `ociIndexFixture` (phase 4) and `repo add platform oci://… --plain-http --username u --password p`. Every run uses a **fresh** `--registry-config`, so the store holds no credentials.

| test | Chart.yaml dependency | command | expect |
|---|---|---|---|
| `TestDependencyUpdate_OCIIndexAlias` | `{name: oci-dependent-chart, version: ^0.1, repository: "@platform"}` | `dependency update` | `charts/oci-dependent-chart-0.1.0.tgz`; `Chart.lock` has `repository: oci://<host>/u/ocitestuser/index` and `version: 0.1.0`. Red today: tag listing on the wrong repository, then missing credentials |
| `TestDependencyUpdate_OCIIndexURLMatch` | `repository: oci://<host>/u/ocitestuser/index:latest` | `dependency update` | the same result |
| `TestDependencyBuild_OCIIndexAlias` | after the update above | `dependency build` | ok |
| `TestDependencyBuild_OCIIndexAliasRepoRemoved` | the same, after `repo remove platform` | `dependency build` | error contains `no repository definition for @platform` (already the behaviour; pinned) |
| `TestDependencyUpdate_OCIIndexCrossHostUsesSharedClient` | index entry with an absolute URL on registry B (credentials in the registry config) | `dependency update --registry-config cfg` | ok; B never sees the entry's credentials (capturing proxy) |
| `TestDependencyUpdate_OCIIndexDigestMismatch` | `@platform`; the index entry has a wrong `digest:` | `dependency update` | error contains `downloaded content digest mismatched`; `charts/` unchanged |
| `TestDependencyUpdate_HTTPDigestMismatchUnchanged` | an HTTP repository dependency whose index has a wrong digest | `dependency update` | still succeeds (HTTP unchanged, D14) |
| `TestDependencyUpdate_OCIIndexDigestURL` | index entry `./oci-dependent-chart@<manifest digest>` | `dependency update` | ok; a `.tgz` lands in `charts/`. Red today because of `parseOCIRef` |
| existing unmanaged-OCI dependency tests in `dependency_update_test.go` | `oci://…` prefix | | stay green |

### Green

```go
res, err := m.findChartURL(...)   // fields replace the former 9 return values
churl := res.URL
...
version := ""
if registry.IsOCI(churl) {
    if !strings.Contains(path.Base(churl), "@") {          // a tag ref; digest refs keep their full URL and an empty version
        churl, version, err = parseOCIRef(churl)
        dl.Options = append(dl.Options, getter.WithTagName(version))
    }
    if res.OCIIndex && sameHost(dep.Repository, churl) {     // D9: the configured entry's settings apply
        dl.Options = append(dl.Options, getter.WithURL(dep.Repository))
        if res.PlainHTTP { dl.Options = append(dl.Options, getter.WithPlainHTTP(true)) }
    } else {                                                 // today's behaviour: the shared CLI client
        dl.Options = append(dl.Options, getter.WithRegistryClient(m.RegistryClient))
    }
}
```

The `OCIGetter` then builds its own client. That client has the entry's credentials scoped to the entry host (phase 2, D6), the entry's TLS files and its insecure flag (already in `dl.Options`), the entry's plain HTTP, and the user's `--registry-config` (phase 2.3). `dl.RegistryClient = m.RegistryClient` stays: `ResolveChartVersion` needs it for `ValidateReference`, which makes no network call for exact SemVer tags.

After `saved, _, err := dl.DownloadTo(...)`, apply D14: when `res.OCIIndex && res.Digest != ""`, compare `provenance.DigestFile(saved)` with `res.Digest` (prefix stripped). On a mismatch, remove `saved` and set `saveError` with the `downloaded content digest mismatched` message. `tmpPath` is only moved into `charts/` when nothing failed, so `charts/` is left untouched.

`sameHost` is the helper from phase 5. Put it in `pkg/downloader` (unexported) and use it from both files.

## Lock-file portability (documentation only; the HIP accepts it)

`Chart.lock` records only the URL. A literal `oci://…/index` dependency is therefore index-backed on a machine where that URL is configured, and a prefix everywhere else. The docs recommend `@alias` for index-backed dependencies, because it fails clearly when the repository isn't configured (see the `RepoRemoved` test).

## Done when

- [x] All of the above is green, and `pkg/downloader/...`, `internal/resolver/...`, `pkg/cmd/dependency*` and `pkg/cmd/package_test.go` stay green.
- [x] `make test` is green.
- [x] One commit, `feat(downloader): resolve dependencies through oci:// chart repositories (HIP-9999)`, signed off.

## Results (2026-12-14)

### Outcome

- A dependency on a chart repository whose index is an artifact in an OCI registry is resolved from the cached index of the repository and downloaded by the URL of its entry. This holds for `@name`, for `alias:name`, and for an `oci://` reference that names the same index artifact as a configured repository.
- The download is checked against the digest of the entry, for an index in an OCI registry.
- Code commit `6902192ec`, `feat(downloader): resolve dependencies through oci:// chart repositories (HIP-9999)`, signed off. It changes 8 files: 1 new test file, 3 new fixtures, and 4 edited.
- The `crit` review took 2 rounds. Round 1 had 3 comments, which asked for explanations and no change to the code. Round 2 was approved.

### What was implemented

- `resolveRepoNames` matches an `oci://` dependency against the configured repositories, with `ociIndexRefEqual`, before it maps a dependency that matches none to its own reference.
- `resolver.Resolve` reads the cached index unless `repoName == d.Repository`, which `resolveRepoNames` produces for a dependency on an OCI repository that is not configured. Such a dependency is resolved from the tags of the chart, as before.
- `findChartURL` returns `chartURLResult`, an unexported struct. It carries the digest of the entry, the plain HTTP setting of the repository, and whether the index of the repository is in an OCI registry.
- `downloadAll`:
  - keeps a reference by digest as it is, and passes a tag to the getter as the version;
  - gives the getter the reference of the repository when the chart is an entry of an index in an OCI registry and is on the registry of that index, so that the getter builds a client with the credentials and the plain HTTP setting of the repository. Any other chart goes through the registry client of the command line;
  - checks the downloaded archive against the digest of the entry, with `verifyIndexEntryDigest`;
  - gives the archive of a chart that was pulled by digest the name `<name>-<version>.tgz`, with `renameDependencyArchive`.
- No exported identifier changed.

### Gates

- `make format`: green.
- `make test-style`: 0 issues, after 1 finding in a test.
- `make test`, 2 runs (`plan/baseline.md`, runs 16 and 17): green, with no failure and no race report. Run 17 was made after a change to comments only.

| | Run 16 | Run 17 |
|---|---|---|
| `pkg/cmd` | 106 s | 109 s |
| Whole suite | 268 s | 266 s |

### Red, then green

- Step 6.1: the 3 rows with a literal reference were red. The rows with an alias passed before the change.
- Step 6.2: the 3 rows were red. The resolver listed the tags of `h.io/team/index/ocichart`, which is a repository that does not exist.
- Step 6.3: the signature of `findChartURL` was changed first, with no change to what it returns. Then 4 of the 5 rows were red: the reference came back as a prefix, without the settings of the entry.
- Step 6.4: after mistakes in the setup of the tests were fixed, the tests were red where the plan says. The download went to the right repository, through the client of the command line, which has neither plain HTTP nor the credentials of the repository. The test with a reference by digest showed the defect of `parseOCIRef` in its error.
- Two tests pass before and after the change. They pin behavior:
  - `TestDependencyBuild_OCIIndexRepoRemoved`: `no repository definition for @platform`;
  - `TestDependencyUpdate_HTTPDigestMismatchUnchanged`: a configured repository on an HTTP server is not checked against the digest of its index.
- Each production change was removed in turn: 20 mutations, each one detected by at least one test. Two were not detected at first, and a test was added for each:
  - the check for a URL on an entry: no test resolved a version range for a dependency on an OCI repository that is not configured. `TestResolve_OCIUnmanaged` was added;
  - the comparison of the host of the chart with the host of the repository: both clients send a second registry its stored credentials, so the test of a chart on a second registry passed either way. A row with `--pass-credentials-all` was added, in which the two clients differ.

### Differences from the steps above

- The fixtures are in `pkg/downloader/testdata/oci-index/`, as the plan says: a repositories file with the one repository `platform`, and its cached index. `loadChartRepositories` needs an index for every configured repository, so a repositories file with a second repository needs a second index. The resolver has a copy of the index in `internal/resolver/testdata/repository/`.
- `TestDependencyUpdate_OCIIndexAlias` and `TestDependencyUpdate_OCIIndexURLMatch` are one table-driven test, `TestDependencyUpdate_OCIIndex`. Its 4 rows are: by alias, by the reference of the repository, by the reference with its default tag, and by alias with the login of the registry config and no credentials in the repository.
- `TestDependencyBuild_OCIIndexAlias` is `TestDependencyBuild_OCIIndex`.
- `TestDependencyUpdate_OCIIndexCrossHostUsesSharedClient` has 2 rows, with and without `--pass-credentials-all` on the repository.
- In step 6.2, the row with the version range `^0.1` expected `0.2.0`. Under the rules of semver, `^0.1` admits `0.1.x` only, so `0.1.0` is the answer. The row uses `^0`, which resolves to `0.2.0`, and shows that the entry without a URL, `0.3.0`, is skipped.
- `verifyIndexEntryDigest` takes the result of `findChartURL` and checks the digest when `OCIIndex` is set. The digest is filled in for a configured repository on an HTTP server too. The first version of the change checked every digest, which the plan does not want. The test with a repository on an HTTP server did not catch it, because its repository was not configured. The repository is configured in the test now.
- An archive that was pulled by digest is renamed. `DownloadTo` names it after the reference, which holds the digest: `oci-dependent-chart@sha256-<hex>.tgz`. `helm dependency list` looks for `<name>-<version>.tgz` and would report the dependency as missing. The name and the version are in the lock file, so `downloadAll` renames the archive, and a provenance file with it.
- On a digest mismatch, the archive is not removed. It is in the temporary directory, which `downloadAll` removes in every case.

### Findings for later phases

- `helm pull` of a chart by digest goes through the same `DownloadTo` and has no rename, so the name of its file should hold the digest. This was not run. It is in `plan/extras.md`.
- Phase 7 documents that the alias is the form to use for a dependency on an OCI chart repository. The reference as written in `Chart.yaml` depends on the repositories that are configured on the machine.
- Phase 7 needs a clone of `helm/helm-www` at `../helm-www`. The sandbox cannot list it: `nono why` answers `path_not_granted`. The session needs a grant for that path before phase 7 starts.
- Phase 8 can cover a dependency on an OCI chart repository against a real registry.
