# Phase 5: chart resolution, `<repo>/<chart>` and `--repo oci://…`

Goal: `helm install|upgrade|template|pull|show` work with charts listed in an OCI-hosted index, both through a configured repository (`platform/mychart`) and through `--repo oci://…`. Credentials, plain HTTP and TLS follow the HIP's security section, and every download is checked against the index `digest` (D14).

## Files

- `pkg/downloader/chart_downloader.go`: `ResolveChartVersion`
- `pkg/action/install.go`: `LocateChart`
- `pkg/action/pull.go`: `Run`
- Tests: `pkg/downloader/chart_downloader_test.go`, `pkg/cmd/{install,template,pull,show,upgrade}_test.go`, and a new `pkg/cmd/repo_oci_credential_scope_test.go`

## How the flows look today (from reading the code)

- **`platform/mychart`**: `ResolveChartVersion` loads the cached index, then calls `repo.ResolveReferenceURL(rc.URL, cv.URLs[0])` (line 485). With phase 3 this gives the right OCI URL. `DownloadTo`/`DownloadToCache` then select `OCIGetter` with `c.Options`. `WithURL(rc.URL)` and the entry's credentials are already appended (lines 449-465), so phase 2 scopes them. Still missing: the entry's `plain_http` and `insecure_skip_tls_verify`, and a guard against chart URLs that have neither tag nor digest. Without that guard, `DownloadTo` computes `name[:idx]` with `idx == -1` (line 159). Digest: `DownloadToCache` already compares the bytes with `cv.Digest` (GHSA-7jrj-346p-74mh, `:272-282`), but `DownloadTo`, used by `helm pull`, never does; it uses the digest only as a cache key.
- **`--repo oci://…`**: `FindChartInRepoURL` returns an OCI chart URL. Then `DownloadToCache(name, version)` or `DownloadTo(...)` goes into the `IsOCI` branch, and `ValidateReference(ref, version, u)` runs. When `--version` is a range (for example `^0.1`), it fails with `chart reference and version mismatch: ^0.1 is not 0.1.0` (`client.go` `ValidateReference`). The same already happens today for HTTP indexes whose URLs are `oci://`. The registry client the command built (credentials scoped to the `--repo` host, plus CLI plain HTTP and TLS) is **not** injected. `IsOCI` is checked against the original chart name (`install.go:938`, `pull.go:94`), so `OCIGetter` builds its own client with no credentials. `FindChartInRepoURL` drops the entry's digest, so nothing is verified.

## Step 5.1: `<repo>/<chart>` resolving to `oci://`

### Red

Unit tests in `chart_downloader_test.go`. They use a `RepositoryConfig`/`RepositoryCache` fixture: `testdata/repositories-oci.yaml` with `platform: oci://h.io/team/index` (`plain_http: true`) and `other: https://…`, plus `testdata/repository/platform-index.yaml`.

| test | expect |
|---|---|
| `TestResolveChartVersion_OCIIndexRelative` | `ResolveChartVersion("platform/mychart", "1.2.3")` returns `oci://h.io/team/mychart:1.2.3` and the entry's digest. Red today: `oci://h.io/team/index/mychart:1.2.3` |
| `TestResolveChartVersion_OCIIndexAbsolute` | an index entry with `oci://other.io/x/mychart:1.2.3` is returned unchanged |
| `TestResolveChartVersion_OCIIndexNoTag` | an index entry with `./mychart` returns error `has no tag or digest`. Red today: no error at this layer; it fails or panics later |

Cmd-level tests use `ociIndexFixture` from phase 4 and `repo add platform … --plain-http`, then:

| test | command | expect |
|---|---|---|
| `TestTemplate_OCIIndexRepoChart` | `template demo platform/oci-dependent-chart` | renders (golden) |
| `TestInstall_OCIIndexRepoChart` | `install demo platform/oci-dependent-chart` (fake kube client, as the existing install tests do) | succeeds |
| `TestUpgradeInstall_OCIIndexRepoChart` | `upgrade --install demo platform/oci-dependent-chart` | succeeds |
| `TestPull_OCIIndexRepoChart` | `pull platform/oci-dependent-chart -d out` | `out/oci-dependent-chart-0.1.0.tgz` exists |
| `TestShowChart_OCIIndexRepoChart` | `show chart platform/oci-dependent-chart` | prints `name: oci-dependent-chart` |
| `TestInstall_OCIIndexPlainHTTPFromEntry` | the install row **without** CLI `--plain-http` | succeeds, because the entry's `plain_http` reaches the chart pull. Red without step 5.1's green |
| `TestInstall_OCIIndexDigestMismatch` | the fixture index with a wrong `digest:` | error contains `downloaded content digest mismatched`. This uses the existing `DownloadToCache` check and pins it for OCI-resolved charts |
| `TestPull_OCIIndexDigestMismatch` | `pull platform/oci-dependent-chart -d out` with a wrong `digest:` | error contains `downloaded content digest mismatched`; `out/` stays empty. Red today: `DownloadTo` doesn't check |
| `TestPull_HTTPIndexDigestMismatchUnchanged` | the same against an **HTTP** repository (`repotest.NewTempServer`) with a wrong digest | still succeeds. Pins HTTP behaviour (D14); green before and after |

Plain HTTP must be scoped to the repository's host. In `TestInstall_OCIIndexPlainHTTPCrossHost`, index A (plain HTTP, entry `plain_http: true`) points at an absolute chart on plain-HTTP registry B. The install must **fail** with `server gave HTTP response to HTTPS client`. The entry's opt-in doesn't extend to B; the user can pass CLI `--plain-http` for B.

### Green

In `ResolveChartVersion`, after computing `loc`:

```go
if loc.Scheme == registry.OCIScheme {
    if last := path.Base(loc.Path); !strings.ContainsAny(last, ":@") {
        return cv.Digest, u, fmt.Errorf("chart URL %q in the %s index has no tag or digest", resolvedURL, r.Config.Name)
    }
    if registry.IsOCI(rc.URL) && sameHost(rc.URL, loc) {        // D9
        if rc.PlainHTTP { c.Options = append(c.Options, getter.WithPlainHTTP(true)) }
        if rc.InsecureSkipTLSVerify { c.Options = append(c.Options, getter.WithInsecureSkipVerifyTLS(true)) }
    }
}
```

Then mark the downloader for D14: `c.verifyIndexDigest = registry.IsOCI(rc.URL) && cv.Digest != ""`. This is an **unexported** field on `ChartDownloader`, so it is no API change. Reset it at the top of `ResolveChartVersion`. In `DownloadTo`, right after `g.Get` and before anything is written:

```go
if c.verifyIndexDigest {
    if actual := sha256.Sum256(data.Bytes()); !bytes.Equal(actual[:], digest32[:]) {
        return "", nil, fmt.Errorf("chart %q downloaded content digest mismatched: expected sha256:%x, got sha256:%x", ref, digest32[:], actual[:])
    }
}
```

This reuses `DownloadToCache`'s message. `DownloadToCache` needs no change.

`sameHost` compares `url.Parse(rc.URL).Host` with `loc.Host`, ports included. The options only turn the setting on, so the CLI `--plain-http` and `--insecure-skip-tls-verify` flags keep their existing global meaning. HTTP repositories are not touched.

## Step 5.2: `--repo oci://…` (and the same bug for HTTP indexes)

### Red

| test | command | expect |
|---|---|---|
| `TestTemplate_RepoOCI` | `template demo oci-dependent-chart --repo oci://<host>/u/ocitestuser/index --plain-http --username u --password p` | renders. Red today: the index download fails |
| `TestTemplate_RepoOCI_VersionRange` | the same with `--version '^0.1'` | renders. Red even with phases 1-3: `chart reference and version mismatch` |
| `TestPull_RepoOCI_VersionRange` | `pull oci-dependent-chart --repo oci://… --version '^0.1' --plain-http …` | the file is pulled |
| `TestShow_RepoOCI` | `show chart oci-dependent-chart --repo oci://… --plain-http …` | ok |
| `TestPull_RepoHTTPIndexWithOCIURLs_VersionRange` | `repotest` HTTP server whose `index.yaml` lists `oci://<ocihost>/…:0.1.0`; `pull … --repo http://… --version '^0.1' --plain-http --registry-config …` | ok. Red today. A regression guard for existing users, fixed by the same change |
| `TestTemplate_RepoOCI_RegistryLogin` | `--repo oci://…` with `--registry-config <srv config.json>` and no `--username` | ok (phase 2.3) |
| `TestTemplate_RepoOCI_DigestMismatch` | `--repo oci://…` against an index with a wrong `digest:` | error contains `downloaded content digest mismatched` |
| `TestPull_RepoOCI_DigestMismatch` | the same for `pull … -d out` | error; `out/` holds no `.tgz` |
| `TestPull_RepoHTTP_DigestMismatchUnchanged` | `--repo http://…` with a wrong digest | still succeeds (HTTP unchanged) |

### Green

In `LocateChart` (after `name = chartURL`) and `Pull.Run` (after `downloadSourceRef = chartURL`):

```go
if registry.IsOCI(chartURL) {
    version = ""                                   // FindChartInRepoURL already picked the version; the URL is pinned
    if c.registryClient != nil {                   // p.cfg.RegistryClient in Pull
        dl.Options = append(dl.Options, getter.WithRegistryClient(c.registryClient))
    }
}
```

Switch both callers from `FindChartInRepoURL` to `repo.FindChartVersionInRepoURL` (phase 3.4) and add `repo.WithPlainHTTP(c.PlainHTTP)`. In `Pull.Run`, pass the local `version` to `DownloadTo` instead of `p.Version`.

D14 for `--repo`: after the download, when `registry.IsOCI(c.RepoURL) && cv.Digest != ""`, hash the returned file (`DownloadToCache`'s path, or `DownloadTo`'s `saved`) and compare it with `cv.Digest`, using the same message as above. `Pull.Run` deletes `saved` (and `saved+".prov"`) on a mismatch. The check is a few lines over the existing `provenance.DigestFile(path)` (hex sha256), compared with `cv.Digest` after stripping any `sha256:` prefix. A tiny unexported helper in `pkg/action` holds it for both callers. The content cache needs no cleanup: `DownloadToCache` keys entries by their *actual* digest, so a mismatching chart can't poison it.

Why inject the client: `pkg/cmd` already builds it with credentials scoped to the `--repo` host (`registryHostForRef(repoURL, …)` returns `u.Host` of `--repo`), together with the CLI's TLS and plain-HTTP settings. That is the HIP-0006 path for `oci://` refs, so `--repo oci://` charts behave exactly like `helm install oci://…` on the same registry. A chart on another host gets only credential-store credentials.

## Step 5.3: no credential leaks across hosts (HIP security section)

### Red

`pkg/cmd/repo_oci_credential_scope_test.go`. It reuses `newCredentialCapturingProxy` from `pull_credential_scope_test.go`. Registry A holds the index, with credentials `uA:pA`. Registry B holds the chart behind a capturing proxy, with credentials `uB:pB` stored in the registry config. Index A lists the chart by absolute URL through B's proxy.

| test | flow | expect at B |
|---|---|---|
| `TestOCIIndex_RepoChart_CredsScoped` | `repo add platform oci://A/… --username uA --password pA --plain-http`; `template x platform/chart --plain-http --registry-config cfg` | never `Basic base64(uA:pA)`; sees `uB:pB` |
| `TestOCIIndex_RepoChart_PassCredentialsAll` | the same with `repo add --pass-credentials-all` | sees `uA:pA` (and **not** `uB:pB`, because `ClientOptBasicAuthAllHosts` bypasses the credential store entirely, so other registries lose their `helm registry login` credentials; the docs say so) |
| `TestOCIIndex_RepoFlag_CredsScoped` | `template x chart --repo oci://A/… --username uA --password pA --plain-http --registry-config cfg` | never `uA:pA` |
| `TestOCIIndex_RepoFlag_PassCredentialsAll` | the same plus `--pass-credentials-all` | sees `uA:pA` |

The first and third rows can't run today because the flows fail earlier. They are written now as the security acceptance tests.

### Green

Nothing new: the behaviour comes from phase 2 (D6) and step 5.2. If row 2 or 4 fails, check that `PassCredentialsAll` reaches the `OCIGetter` (`ResolveChartVersion` appends it with the entry's credentials) or the CLI registry client (`basicAuthRegistryClientOpts`).

## Done when

- [ ] All of the above is green. The existing `chart_downloader_test.go`, `install_test.go`, `pull_test.go` (including `TestPullOCIWithTagAndDigest`, whose `hash` is a *manifest* digest and must not hit the new check) and `*_credential_scope_test.go` stay green.
- [ ] `make test` is green.
- [ ] One commit, `feat(action): install and pull charts from oci:// chart repositories (HIP-9999)`, signed off. The body lists the fix for `--repo` with a version range against indexes that list `oci://` URLs.
