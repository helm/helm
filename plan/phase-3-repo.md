# Phase 3: `pkg/repo/v1`, repositories.yaml, index download, URL resolution and index generation

Status: **Done** (2026-12-11). Results and deviations are under "Results" at the end of this file.

Goal: the `repo` package treats an `oci://` repository URL as a first-class repository. It downloads the index artifact, resolves relative chart URLs against the index's parent namespace, and generates OCI chart URLs.

## Files

- `pkg/repo/v1/chartrepo.go`: `Entry`, `DownloadIndexFile`, `FindChartInRepoURL`, `ResolveReferenceURL`, the new `WithPlainHTTP`.
- `pkg/repo/v1/index.go`: `MustAdd`, `IndexDirectory`.
- `pkg/repo/v1/doc.go`: the sentence "A chart repository is an HTTP server" now mentions OCI.
- Tests: `chartrepo_test.go`, `index_test.go`, `repo_test.go`. New fixtures go in `testdata/` (see below).

The new import is `pkg/repo/v1` → `pkg/registry`, for `IsOCI` and `NormalizeRepositoryIndexReference`. It creates no cycle: `pkg/registry` imports only `internal/tlsutil`, `internal/version`, `pkg/chart/v2`, `pkg/chart/v2/loader` and `pkg/helmpath`.

## Step 3.1: `Entry.PlainHTTP`

### Red

- `TestRepoFile_PlainHTTPRoundTrip` (in `repo_test.go`): load a YAML entry with `plain_http: true` and expect `Entry.PlainHTTP == true`. Then `WriteFile` an entry with `PlainHTTP=false` and check that the output has **no** `plain_http` key (`omitempty`).
- An existing fixture, `testdata/repositories.yaml`, written back unchanged with no new keys. This test is green before and after; it guards against regressions.

### Green

```go
PlainHTTP bool `json:"plain_http,omitempty"`
```

Add it as the last field of `Entry`. The `c != *existing` comparison in `repo add` keeps working because the struct stays comparable.

## Step 3.2: `DownloadIndexFile` for `oci://`

### Red

`TestDownloadIndexFile_OCI` (table, using `repotest.NewOCIServer`; the fixture index is pushed with `srv.Client.PushRepositoryIndex`):

| URL in Entry | want |
|---|---|
| `oci://<host>/u/ocitestuser/index` | cache `<name>-index.yaml` equals the fixture bytes (decompressed); `<name>-charts.txt` lists the chart names |
| `…/index:latest` | same |
| `…/index@<manifest digest>` | same |
| `…/oci-dependent-chart:0.1.0` (a chart) | error contains `is a Helm chart` |

Every case sets `PlainHTTP: true` and `Username/Password` from the server. The getters come from `getter.Getters()`.

Two more tests:

- `TestDownloadIndexFile_OCI_MaxIndexGetSize`: set `MaxIndexGetSize = 64` (and restore it with `t.Cleanup`). Expect an error containing `exceeds maximum`.
- `TestDownloadIndexFile_OCI_MaxIndexEntries`: set `MaxIndexEntries = 1` with a 2-entry index. Expect an error containing `exceeding the maximum`. This one works through the existing `loadIndex`.

These are red today. The code calls `ResolveReferenceURL(url, "index.yaml")`, which yields `oci://…/index/index.yaml`, and the getter then pulls that as a chart.

### Green

```go
indexURL := r.Config.URL
opts := []getter.Option{ /* existing list unchanged */ }
if registry.IsOCI(r.Config.URL) {
    opts = append(opts, getter.WithArtifactType("repository-index"), getter.WithPlainHTTP(r.Config.PlainHTTP))
} else {
    indexURL, err = ResolveReferenceURL(r.Config.URL, "index.yaml")
    ...
}
resp, err := r.Client.Get(indexURL, opts...)
```

The rest of the function (`loadIndex`, writing the cache) is unchanged.

## Step 3.3: `ResolveReferenceURL` with an `oci://` base (D7)

### Red

Add rows to `TestResolveReferenceURL`. The current results, shown in parentheses, come from a stdlib reproduction of the function run during planning.

| base | ref | want (today) |
|---|---|---|
| `oci://h/team/index:latest` | `./mychart:1.2.3` | `oci://h/team/mychart:1.2.3` (`…/index:latest/mychart:1.2.3`) |
| `oci://h/team/index` | `./mychart:1.2.3` | `oci://h/team/mychart:1.2.3` (`…/index/mychart:1.2.3`) |
| `oci://h/team/index/` | `./mychart:1.2.3` | `oci://h/team/mychart:1.2.3` (the trailing slash is trimmed first) |
| `oci://h/team/index@sha256:abcd` | `./mychart:1.2.3` | `oci://h/team/mychart:1.2.3` |
| `oci://h/team/index:v1@sha256:abcd` | `./mychart:1.2.3` | `oci://h/team/mychart:1.2.3` |
| `oci://localhost:5000/index` | `./mychart:1.2.3` | `oci://localhost:5000/mychart:1.2.3` |
| `oci://h/team/index` | `sub/mychart:1.2.3` | `oci://h/team/sub/mychart:1.2.3` |
| `oci://h/team/index` | `../x/mychart:1.2.3` | `oci://h/x/mychart:1.2.3` |
| `oci://h/team/index` | `./mychart@sha256:ff` | `oci://h/team/mychart@sha256:ff` |
| `oci://h/team/index` | `oci://other/c:1.0.0` | unchanged (absolute) |
| `oci://h/team/index` | `https://cdn/c-1.0.0.tgz` | unchanged (absolute) |
| `oci://h/team/index` | `mychart:1.2.3` | **error** containing `must start with "./"`. Today Go parses it as scheme `mychart`, so it is returned as is and fails later with `scheme "mychart" not supported`. |
| `oci://h/team/index` | `mychart@sha256:ff` | **error** containing `must start with "./"`. Today: `url.Parse` error `first path segment in URL cannot contain colon`. |

Every existing HTTP row must still pass unchanged.

### Green

```go
if registry.IsOCI(baseURL) {
    ref, err := url.Parse(refURL)
    if err != nil { return "", fmt.Errorf("invalid chart URL %q (relative OCI chart references must start with \"./\"): %w", refURL, err) }
    if ref.IsAbs() {
        if ref.Host == "" { return "", fmt.Errorf("invalid chart URL %q: relative OCI chart references must start with \"./\"", refURL) }
        return refURL, nil
    }
    base, err := url.Parse(baseURL)
    base.Path = strings.TrimSuffix(base.Path, "/"); base.RawPath = strings.TrimSuffix(base.RawPath, "/")
    return base.ResolveReference(ref).String(), nil
}
// existing HTTP code follows, unchanged
```

This is a behaviour change only for `oci://` bases. No supported flow produced such a base before, because `helm repo add oci://…` could not succeed. The change is still mentioned in the commit body.

## Step 3.4: `FindChartInRepoURL`, plain HTTP and the entry digest

`--repo` flows need two things the current function can't give: plain HTTP for the index pull, and the entry's `digest`, for D14. `FindChartInRepoURL` returns only a URL and its signature can't change, so a sibling function is added.

### Red

- `TestFindChartInRepoURL_OCI`: push an index with `./oci-dependent-chart:0.1.0` to `repotest.OCIServer`. Then `FindChartInRepoURL("oci://<host>/u/ocitestuser/index", "oci-dependent-chart", getter.Getters(), repo.WithPlainHTTP(true), repo.WithUsernamePassword(u, p))` returns `oci://<host>/u/ocitestuser/oci-dependent-chart:0.1.0`.
- `TestFindChartVersionInRepoURL_OCI`: the same call through `FindChartVersionInRepoURL` returns that URL together with a `*ChartVersion` whose `Digest` equals the fixture's and whose `Version` is `0.1.0`. With `WithChartVersion("^0.1")` it gives the same result.
- The existing `TestFindChartInRepoURL` and `TestErrorFindChartInRepoURL` stay green. They guard the wrapper's behaviour, error messages included.

These are red today: `WithPlainHTTP` and `FindChartVersionInRepoURL` are undefined, and even without them the index download fails.

### Green

Add `PlainHTTP bool` to `findChartInRepoURLOptions` (unexported), plus two new exported identifiers:

```go
// WithPlainHTTP uses plain HTTP to reach an oci:// repository.
func WithPlainHTTP(plainHTTP bool) FindChartInRepoURLOption

// FindChartVersionInRepoURL is like FindChartInRepoURL but also returns the matched index entry.
func FindChartVersionInRepoURL(repoURL, chartName string, getters getter.Providers, options ...FindChartInRepoURLOption) (*ChartVersion, string, error)
```

Move the current body of `FindChartInRepoURL` into `FindChartVersionInRepoURL`, unchanged except for the extra return and `Entry{PlainHTTP: opts.PlainHTTP}`. `FindChartInRepoURL` becomes `_, u, err := FindChartVersionInRepoURL(...); return u, err`. Resolution goes through step 3.3.

## Step 3.5: OCI chart URLs in `MustAdd` and `IndexDirectory` (D8)

### Red

- `TestIndexDirectory_OCI` (table, run on the existing `testdata/repository`, which holds `frobnitz-1.2.3.tgz`, `sprocket-*.tgz` and `universe/zarthal-1.0.0.tgz`):
  - with `--url oci://example.com/charts`: frobnitz gets `oci://example.com/charts/frobnitz:1.2.3` and zarthal gets `oci://example.com/charts/universe/zarthal:1.0.0`. Today: `oci://example.com/charts/frobnitz-1.2.3.tgz`.
  - with `--url oci://`: frobnitz gets `./frobnitz:1.2.3` and zarthal gets `./universe/zarthal:1.0.0`. Today the result is `oci://frobnitz-1.2.3.tgz`, and `oci://universe/zarthal-1.0.0.tgz`, where the sub-directory becomes the host. Both come from `URLJoin("oci://", "")` returning `"oci:"`.
  - digests are unchanged and non-empty.
- `TestIndexAdd_OCI`: `MustAdd(md{Name: "alpine", Version: "1.0.0+build.1"}, "/x/alpine-1.0.0+build.1.tgz", "oci://example.com/charts", d)` gives `oci://example.com/charts/alpine:1.0.0_build.1`. With base `oci://` it gives `./alpine:1.0.0_build.1`.
- Round-trip property, `TestIndexDirectory_OCIRelativeResolves`: for every URL produced with `oci://`, `ResolveReferenceURL("oci://h/team/index", u)` gives `oci://h/team/[universe/]<name>:<tag>`. This ties steps 3.3 and 3.5 together.
- The existing `TestIndexDirectory` and `TestIndexAdd` HTTP rows stay green.

### Green

- A private helper, `ociChartURL(base, subdir, name, version string) string`. The tag is `strings.ReplaceAll(version, "+", "_")`. If `base` is exactly `oci://` the result is `"./" + path.Join(subdir, name) + ":" + tag`; otherwise it is `strings.TrimSuffix(base, "/") + "/" + path.Join(subdir, name) + ":" + tag`.
- `MustAdd`: `if registry.IsOCI(baseURL) { u = ociChartURL(baseURL, "", md.Name, md.Version) } else { existing }`.
- `IndexDirectory`: when `registry.IsOCI(baseURL)`, skip the `URLJoin(baseURL, parentDir)` pre-join and add through a private `add(md, url, digest)` with `ociChartURL(baseURL, filepath.ToSlash(parentDir), …)`. The private helper holds the body of `MustAdd` after the URL is computed, and `MustAdd` calls it too. That is the only refactor in this phase.
- `md.Validate()` still runs first, so empty names and versions are still rejected. No OCI-specific name validation is added: `helm push` already rejects names that aren't valid OCI repositories, so such charts can't exist in the registry anyway.

## Done when

- [x] All new tests are green. `pkg/repo/v1/...` and `pkg/repo/v1/repotest` stay green.
- [x] `pkg/repo/v1/doc.go` says repositories can also be OCI index artifacts.
- [x] `make test` is green.
- [x] One commit, `feat(repo): support oci:// chart repositories (HIP-9999)`, signed off. The body calls out that `ResolveReferenceURL`, `MustAdd` and `IndexDirectory` behave differently for `oci://` bases only.
# Phase 3: `pkg/repo/v1`, repositories.yaml, index download, URL resolution and index generation

Status: **Done** (2026-12-11). Results and deviations are under "Results" at the end of this file.

Goal: the `repo` package treats an `oci://` repository URL as a first-class repository. It downloads the index artifact, resolves relative chart URLs against the index's parent namespace, and generates OCI chart URLs.

## Files

- `pkg/repo/v1/chartrepo.go`: `Entry`, `DownloadIndexFile`, `FindChartInRepoURL`, `ResolveReferenceURL`, the new `WithPlainHTTP`.
- `pkg/repo/v1/index.go`: `MustAdd`, `IndexDirectory`.
- `pkg/repo/v1/doc.go`: the sentence "A chart repository is an HTTP server" now mentions OCI.
- Tests: `chartrepo_test.go`, `index_test.go`, `repo_test.go`. New fixtures go in `testdata/` (see below).

The new import is `pkg/repo/v1` → `pkg/registry`, for `IsOCI` and `NormalizeRepositoryIndexReference`. It creates no cycle: `pkg/registry` imports only `internal/tlsutil`, `internal/version`, `pkg/chart/v2`, `pkg/chart/v2/loader` and `pkg/helmpath`.

## Step 3.1: `Entry.PlainHTTP`

### Red

- `TestRepoFile_PlainHTTPRoundTrip` (in `repo_test.go`): load a YAML entry with `plain_http: true` and expect `Entry.PlainHTTP == true`. Then `WriteFile` an entry with `PlainHTTP=false` and check that the output has **no** `plain_http` key (`omitempty`).
- An existing fixture, `testdata/repositories.yaml`, written back unchanged with no new keys. This test is green before and after; it guards against regressions.

### Green

```go
PlainHTTP bool `json:"plain_http,omitempty"`
```

Add it as the last field of `Entry`. The `c != *existing` comparison in `repo add` keeps working because the struct stays comparable.

## Step 3.2: `DownloadIndexFile` for `oci://`

### Red

`TestDownloadIndexFile_OCI` (table, using `repotest.NewOCIServer`; the fixture index is pushed with `srv.Client.PushRepositoryIndex`):

| URL in Entry | want |
|---|---|
| `oci://<host>/u/ocitestuser/index` | cache `<name>-index.yaml` equals the fixture bytes (decompressed); `<name>-charts.txt` lists the chart names |
| `…/index:latest` | same |
| `…/index@<manifest digest>` | same |
| `…/oci-dependent-chart:0.1.0` (a chart) | error contains `is a Helm chart` |

Every case sets `PlainHTTP: true` and `Username/Password` from the server. The getters come from `getter.Getters()`.

Two more tests:

- `TestDownloadIndexFile_OCI_MaxIndexGetSize`: set `MaxIndexGetSize = 64` (and restore it with `t.Cleanup`). Expect an error containing `exceeds maximum`.
- `TestDownloadIndexFile_OCI_MaxIndexEntries`: set `MaxIndexEntries = 1` with a 2-entry index. Expect an error containing `exceeding the maximum`. This one works through the existing `loadIndex`.

These are red today. The code calls `ResolveReferenceURL(url, "index.yaml")`, which yields `oci://…/index/index.yaml`, and the getter then pulls that as a chart.

### Green

```go
indexURL := r.Config.URL
opts := []getter.Option{ /* existing list unchanged */ }
if registry.IsOCI(r.Config.URL) {
    opts = append(opts, getter.WithArtifactType("repository-index"), getter.WithPlainHTTP(r.Config.PlainHTTP))
} else {
    indexURL, err = ResolveReferenceURL(r.Config.URL, "index.yaml")
    ...
}
resp, err := r.Client.Get(indexURL, opts...)
```

The rest of the function (`loadIndex`, writing the cache) is unchanged.

## Step 3.3: `ResolveReferenceURL` with an `oci://` base (D7)

### Red

Add rows to `TestResolveReferenceURL`. The current results, shown in parentheses, come from a stdlib reproduction of the function run during planning.

| base | ref | want (today) |
|---|---|---|
| `oci://h/team/index:latest` | `./mychart:1.2.3` | `oci://h/team/mychart:1.2.3` (`…/index:latest/mychart:1.2.3`) |
| `oci://h/team/index` | `./mychart:1.2.3` | `oci://h/team/mychart:1.2.3` (`…/index/mychart:1.2.3`) |
| `oci://h/team/index/` | `./mychart:1.2.3` | `oci://h/team/mychart:1.2.3` (the trailing slash is trimmed first) |
| `oci://h/team/index@sha256:abcd` | `./mychart:1.2.3` | `oci://h/team/mychart:1.2.3` |
| `oci://h/team/index:v1@sha256:abcd` | `./mychart:1.2.3` | `oci://h/team/mychart:1.2.3` |
| `oci://localhost:5000/index` | `./mychart:1.2.3` | `oci://localhost:5000/mychart:1.2.3` |
| `oci://h/team/index` | `sub/mychart:1.2.3` | `oci://h/team/sub/mychart:1.2.3` |
| `oci://h/team/index` | `../x/mychart:1.2.3` | `oci://h/x/mychart:1.2.3` |
| `oci://h/team/index` | `./mychart@sha256:ff` | `oci://h/team/mychart@sha256:ff` |
| `oci://h/team/index` | `oci://other/c:1.0.0` | unchanged (absolute) |
| `oci://h/team/index` | `https://cdn/c-1.0.0.tgz` | unchanged (absolute) |
| `oci://h/team/index` | `mychart:1.2.3` | **error** containing `must start with "./"`. Today Go parses it as scheme `mychart`, so it is returned as is and fails later with `scheme "mychart" not supported`. |
| `oci://h/team/index` | `mychart@sha256:ff` | **error** containing `must start with "./"`. Today: `url.Parse` error `first path segment in URL cannot contain colon`. |

Every existing HTTP row must still pass unchanged.

### Green

```go
if registry.IsOCI(baseURL) {
    ref, err := url.Parse(refURL)
    if err != nil { return "", fmt.Errorf("invalid chart URL %q (relative OCI chart references must start with \"./\"): %w", refURL, err) }
    if ref.IsAbs() {
        if ref.Host == "" { return "", fmt.Errorf("invalid chart URL %q: relative OCI chart references must start with \"./\"", refURL) }
        return refURL, nil
    }
    base, err := url.Parse(baseURL)
    base.Path = strings.TrimSuffix(base.Path, "/"); base.RawPath = strings.TrimSuffix(base.RawPath, "/")
    return base.ResolveReference(ref).String(), nil
}
// existing HTTP code follows, unchanged
```

This is a behaviour change only for `oci://` bases. No supported flow produced such a base before, because `helm repo add oci://…` could not succeed. The change is still mentioned in the commit body.

## Step 3.4: `FindChartInRepoURL`, plain HTTP and the entry digest

`--repo` flows need two things the current function can't give: plain HTTP for the index pull, and the entry's `digest`, for D14. `FindChartInRepoURL` returns only a URL and its signature can't change, so a sibling function is added.

### Red

- `TestFindChartInRepoURL_OCI`: push an index with `./oci-dependent-chart:0.1.0` to `repotest.OCIServer`. Then `FindChartInRepoURL("oci://<host>/u/ocitestuser/index", "oci-dependent-chart", getter.Getters(), repo.WithPlainHTTP(true), repo.WithUsernamePassword(u, p))` returns `oci://<host>/u/ocitestuser/oci-dependent-chart:0.1.0`.
- `TestFindChartVersionInRepoURL_OCI`: the same call through `FindChartVersionInRepoURL` returns that URL together with a `*ChartVersion` whose `Digest` equals the fixture's and whose `Version` is `0.1.0`. With `WithChartVersion("^0.1")` it gives the same result.
- The existing `TestFindChartInRepoURL` and `TestErrorFindChartInRepoURL` stay green. They guard the wrapper's behaviour, error messages included.

These are red today: `WithPlainHTTP` and `FindChartVersionInRepoURL` are undefined, and even without them the index download fails.

### Green

Add `PlainHTTP bool` to `findChartInRepoURLOptions` (unexported), plus two new exported identifiers:

```go
// WithPlainHTTP uses plain HTTP to reach an oci:// repository.
func WithPlainHTTP(plainHTTP bool) FindChartInRepoURLOption

// FindChartVersionInRepoURL is like FindChartInRepoURL but also returns the matched index entry.
func FindChartVersionInRepoURL(repoURL, chartName string, getters getter.Providers, options ...FindChartInRepoURLOption) (*ChartVersion, string, error)
```

Move the current body of `FindChartInRepoURL` into `FindChartVersionInRepoURL`, unchanged except for the extra return and `Entry{PlainHTTP: opts.PlainHTTP}`. `FindChartInRepoURL` becomes `_, u, err := FindChartVersionInRepoURL(...); return u, err`. Resolution goes through step 3.3.

## Step 3.5: OCI chart URLs in `MustAdd` and `IndexDirectory` (D8)

### Red

- `TestIndexDirectory_OCI` (table, run on the existing `testdata/repository`, which holds `frobnitz-1.2.3.tgz`, `sprocket-*.tgz` and `universe/zarthal-1.0.0.tgz`):
  - with `--url oci://example.com/charts`: frobnitz gets `oci://example.com/charts/frobnitz:1.2.3` and zarthal gets `oci://example.com/charts/universe/zarthal:1.0.0`. Today: `oci://example.com/charts/frobnitz-1.2.3.tgz`.
  - with `--url oci://`: frobnitz gets `./frobnitz:1.2.3` and zarthal gets `./universe/zarthal:1.0.0`. Today the result is `oci://frobnitz-1.2.3.tgz`, and `oci://universe/zarthal-1.0.0.tgz`, where the sub-directory becomes the host. Both come from `URLJoin("oci://", "")` returning `"oci:"`.
  - digests are unchanged and non-empty.
- `TestIndexAdd_OCI`: `MustAdd(md{Name: "alpine", Version: "1.0.0+build.1"}, "/x/alpine-1.0.0+build.1.tgz", "oci://example.com/charts", d)` gives `oci://example.com/charts/alpine:1.0.0_build.1`. With base `oci://` it gives `./alpine:1.0.0_build.1`.
- Round-trip property, `TestIndexDirectory_OCIRelativeResolves`: for every URL produced with `oci://`, `ResolveReferenceURL("oci://h/team/index", u)` gives `oci://h/team/[universe/]<name>:<tag>`. This ties steps 3.3 and 3.5 together.
- The existing `TestIndexDirectory` and `TestIndexAdd` HTTP rows stay green.

### Green

- A private helper, `ociChartURL(base, subdir, name, version string) string`. The tag is `strings.ReplaceAll(version, "+", "_")`. If `base` is exactly `oci://` the result is `"./" + path.Join(subdir, name) + ":" + tag`; otherwise it is `strings.TrimSuffix(base, "/") + "/" + path.Join(subdir, name) + ":" + tag`.
- `MustAdd`: `if registry.IsOCI(baseURL) { u = ociChartURL(baseURL, "", md.Name, md.Version) } else { existing }`.
- `IndexDirectory`: when `registry.IsOCI(baseURL)`, skip the `URLJoin(baseURL, parentDir)` pre-join and add through a private `add(md, url, digest)` with `ociChartURL(baseURL, filepath.ToSlash(parentDir), …)`. The private helper holds the body of `MustAdd` after the URL is computed, and `MustAdd` calls it too. That is the only refactor in this phase.
- `md.Validate()` still runs first, so empty names and versions are still rejected. No OCI-specific name validation is added: `helm push` already rejects names that aren't valid OCI repositories, so such charts can't exist in the registry anyway.

## Done when

- [ ] All new tests are green. `pkg/repo/v1/...` and `pkg/repo/v1/repotest` stay green.
- [ ] `pkg/repo/v1/doc.go` says repositories can also be OCI index artifacts.
- [ ] `make test` is green.
- [ ] One commit, `feat(repo): support oci:// chart repositories (HIP-9999)`, signed off. The body calls out that `ResolveReferenceURL`, `MustAdd` and `IndexDirectory` behave differently for `oci://` bases only.

## Results (2026-12-11)

### Outcome

- Code commit `dde97c1b4`, `feat(repo): support oci:// chart repositories (HIP-9999)`, signed off. It changes 9 files: 8 under `pkg/repo/v1/` and the index fixture of `pkg/registry`.
- The `crit` review of the uncommitted changes approved it without comments.
- `helm repo add` still does not accept an `oci://` URL. That is phase 4.

### What was implemented

- `Entry.PlainHTTP`, read from `plain_http` in `repositories.yaml` and written only when set.
- `DownloadIndexFile` pulls the index artifact of an `oci://` repository. The repository URL is the reference. `MaxIndexGetSize` bounds the download and `MaxIndexEntries` bounds the parse, as for HTTP.
- `WithPlainHTTP` and `FindChartVersionInRepoURL`, which returns the index entry with the chart's URL. `FindChartInRepoURL` wraps it.
- `ResolveReferenceURL` resolves against an `oci://` base by RFC 3986 rules. A bare `name:tag` or `name@digest` is rejected with `must start with "./"`.
- `MustAdd` and `IndexDirectory` write OCI chart URLs through `ociChartURL`.
- `doc.go` says that a repository can also be an OCI index artifact.

### Gates, on the final code

- `make format`: green. `gofmt` wanted to turn the last line of the `IndexDirectory` comment into a heading once a paragraph followed it. The sentence was added to that paragraph instead.
- `make test-style`: 0 issues.
- `make test`: 2 runs, each green under the flake rule. Run 9 failed `TestUpgradeDependencyUpdateOCINoPanic` with the recorded data race in `pkg/downloader/manager.go`. Run 10 failed `TestUpgradeRelease_Success` with the recorded symptom, `failed` instead of `deployed` at `upgrade_test.go:80`. The first run was before a rename of a parameter; the second on the final code.
- Each change is needed for its tests to pass: the internal tests were red on 9 resolutions, 1 missing error, 4 URLs from `IndexDirectory`, 4 round trips and 2 from `MustAdd`. Reverting the plain HTTP wiring, the option passed to the getter, or the artifact path for the index turns the registry tests red.

### Differences from the steps above

- The tests that need `repotest.NewOCIServer` are in a new file, `chartrepo_oci_test.go`, in package `repo_test`. `repotest` imports `pkg/repo/v1`, so the internal test package cannot import it without an import cycle.
- The OCI rows of step 3.3 are in `TestResolveReferenceURL_OCI`, next to `TestResolveReferenceURL`, not in its table. They need an error column.
- The private helper of step 3.5 is `add(md, filename, chartURL, digest)`. It holds the validation of the metadata and the append to the index. `MustAdd` and the OCI path of `IndexDirectory` call it, so `md.Validate()` runs for both. The plan put the validation before the URL in `MustAdd` only.
- The fixture is `pkg/repo/v1/testdata/oci-index.yaml`: one chart, `oci-dependent-chart` 0.1.0, with the relative URL `./oci-dependent-chart:0.1.0` and the digest of the chart archive in `pkg/cmd/testdata/testcharts`. The index of 2 entries for the `MaxIndexEntries` test is written in the test.
- The tests set `HELM_REPOSITORY_CACHE` to a temporary directory, because `FindChartInRepoURL` writes the index to the default cache, which the sandbox does not grant.

### Findings for later phases

- The index fixture of phase 1, `pkg/registry/testdata/repository-index.yaml`, listed its chart under `url`. The index format has `urls` only, so Helm loaded the entry without a URL. It now uses `urls`. It was used as bytes only before this phase.
- Index digests are bare hex, as in `digest: 587bd...` of `local-index.yaml`, not `sha256:`-prefixed. The digest of phase 5 (D14) must compare against that form.
- `loadIndex` accepts an entry without `urls`. It fails later, at "has no downloadable URLs" or its equivalent.
