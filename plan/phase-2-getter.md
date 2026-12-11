# Phase 2: `pkg/getter`, OCIGetter index support, credentials, registry config and SNI

Status: **Done** (2026-12-11). Results and deviations are under "Results" at the end of this file.

Goal: `getter.Getter.Get(url, WithArtifactType("repository-index"), …)` returns decompressed `index.yaml` bytes. When the repository is `oci://`, its credentials are used and scoped as the HIP's security section requires.

## Files

- `pkg/getter/ocigetter.go` (edit)
- `pkg/getter/getter.go` (edit: an unexported option, `All()` wiring, the `WithArtifactType` doc comment)
- `pkg/getter/ocigetter_test.go` (edit)

No new exported identifiers. The artifact type is the string literal `"repository-index"`, following the existing `"plugin"` precedent (`ocigetter.go:67`, `internal/plugin/installer/oci_installer.go:69`).

## Current behaviour this phase changes (verified by reading the code)

1. `OCIGetter.get` only knows the `"plugin"` and chart artifact types.
2. `newRegistryClient` (`ocigetter.go:103`) ignores `opts.username`, `opts.password` and `opts.passCredentialsAll`.
3. `newRegistryClient` never sets `registry.ClientOptCredentialsFile`, so `registry.NewClient` falls back to `helmpath.ConfigPath("registry/config.json")`. That means `--registry-config` and `HELM_REGISTRY_CONFIG` are ignored for every OCI fetch the getter makes itself: `helm repo add/update`, `--repo`, and `<repo>/<chart>`.
4. The TLS `ServerName` comes from `opts.url`, the *repository* URL (`ocigetter.go:150-154`). When an index points at a chart on another host and the entry has TLS options, the handshake checks the wrong name.

## Step 2.1: the index artifact type

### Red

`TestOCIGetter_RepositoryIndex` (an external test package `getter_test`, so it can import `repotest` without an import cycle):

- Start `repotest.NewOCIServer`, `Run`, and push a fixture index with `srv.Client.PushRepositoryIndex`.
- `g, _ := getter.NewOCIGetter(WithRegistryClient(srv.Client))`, then `g.Get("oci://"+host+"/u/ocitestuser/index", WithArtifactType("repository-index"))` returns the bytes equal to the fixture.
- With `WithMaxResponseBodySize(16)`: error containing `exceeds maximum`.
- With `WithMaxResponseBodySize(0)`: ok (unlimited, as for HTTP).

This is red today because the reference is pulled as a chart and fails with `could not load config with mediatype application/vnd.cncf.helm.config.v1+json`.

### Green

```go
if g.opts.artifactType == "repository-index" {
    res, err := client.PullRepositoryIndex(href, registry.PullRepositoryIndexOptMaxSize(g.opts.maxResponseSize))
    if err != nil { return nil, err }
    return bytes.NewBuffer(res.Data), nil
}
```

Put this before the `ref := strings.TrimPrefix…` and version handling: index references never use `WithTagName`. Update the `WithArtifactType` doc comment to `("chart", "plugin" or "repository-index")`.

## Step 2.2: scoped ad-hoc credentials (D6)

### Red

These tests use an `httptest` fake registry: a `/v2/` Basic challenge, and recording of the `Authorization` header per request. Two servers on different ports count as two hosts, since scoping is port-sensitive (`TestNewClient_ScopedCredential_PortSensitive`).

| test | options | fetch | expect |
|---|---|---|---|
| `TestOCIGetter_CredentialsScopedToOCIRepoHost` | `WithURL("oci://A/team/index")`, `WithBasicAuth("u","p")` | `oci://A/team/index` (index) | A sees `Basic dTpw` |
| same test | same | `oci://B/team/chart:1.0.0` (chart) | B sees **no** `u:p` |
| `TestOCIGetter_PassCredentialsAll` | the above plus `WithPassCredentialsAll(true)` | chart on B | B sees `u:p` |
| `TestOCIGetter_NoAdHocCredsForHTTPRepo` | `WithURL("https://A")`, `WithBasicAuth` | chart on A | A sees **no** `u:p` (today's behaviour kept, D6: on a host serving both, such as Harbor, scoped ad-hoc credentials would shadow a working `helm registry login` credential, because `ClientOptBasicAuthForHost` consults the store only for other hosts) |
| `TestOCIGetter_NoURLNoAdHocCreds` | `WithBasicAuth` only | chart on A | no `u:p` (today's behaviour kept) |

Rows 1 and 3 are red today: credentials are never sent. Rows 2, 4 and 5 are already green and pin the existing behaviour.

### Green

In `newRegistryClient`, on the non-`transport` branch:

```go
if (g.opts.username != "" || g.opts.password != "") && registry.IsOCI(g.opts.url) {
    if g.opts.passCredentialsAll {
        opts = append(opts, registry.ClientOptBasicAuthAllHosts(g.opts.username, g.opts.password))
    } else if host, err := registry.GetRegistryHost(g.opts.url); err == nil {
        opts = append(opts, registry.ClientOptBasicAuthForHost(host, g.opts.username, g.opts.password))
    } else {
        return nil, fmt.Errorf("invalid repository URL %q: %w", g.opts.url, err)
    }
}
```

`GetRegistryHost` runs through `newReference`. That is fine here because only the host is used; `newReference` dropping the digest doesn't matter.

## Step 2.3: honour `--registry-config`

### Red

`TestOCIGetter_UsesRegistryConfig`: write a docker-style `config.json` with an `auths` entry for fake host A. Then `getter.All(&cli.EnvSettings{RegistryConfig: path}).ByScheme("oci")`, and `Get` an index from A. A must see the stored credential.

This is red today, because the getter reads the default path instead.

### Green

- `getter.go`: add the field `registryConfig string` to `getterOptions`, and an unexported `func withRegistryConfig(p string) Option`.
- In `All(settings, opts…)`: `if settings != nil && settings.RegistryConfig != "" { opts = append([]Option{withRegistryConfig(settings.RegistryConfig)}, opts...) }`. Prepending lets callers still override it.
- In `newRegistryClient`, on the non-`transport` branch (the `WithTransport` branch is only used by SDK callers that bring their own transport, and is left alone): `if g.opts.registryConfig != "" { opts = append(opts, registry.ClientOptCredentialsFile(g.opts.registryConfig)) }`.

`Getters()` (no settings) is unchanged, so SDK callers who construct getters themselves keep today's default-path behaviour.

## Step 2.4: SNI from the target host

### Red

`TestOCIGetter_TLSServerNameFromHref`: start an `httptest.NewTLSServer` registry whose cert is valid for `127.0.0.1`. Use `WithURL("oci://other.invalid/x")` and `WithTLSClientConfig("", "", <ca>)`, then fetch from `oci://127.0.0.1:<port>/…`. Today this fails with an x509 name mismatch. After the change it is ok.

### Green

Replace `urlutil.ExtractHostname(g.opts.url)` with the hostname of `href` (`url.Parse(href).Hostname()`, after making sure `href` has an `oci://` prefix). `newRegistryClient` needs `href` as a parameter; it's unexported, so that is a free change. `TestOCIHTTPTransportReuse` calls `newRegistryClient()`; update the call site.

## Done when

- [x] Every new test is green and the existing `ocigetter_test.go` and `plugingetter_test.go` stay green.
- [x] `internal/plugin/installer` tests stay green. Plugin installs pass no `WithURL`, so D6 leaves them unaffected.
- [x] `make test` is green.
- [x] One commit, `feat(getter): fetch repository index artifacts with scoped credentials (HIP-9999)`, signed off. The body also lists the fixes: `--registry-config` is now honoured by getter-built clients, and the TLS server name comes from the target host.

## Deliberately not done here

- `OCIGetter.Get` mutating `g.opts` (options "stick" between calls). No HIP flow reuses a getter across artifact types.
- Credentials, the credentials file and `plainHTTP` on the `WithTransport` branch.
- `DefaultMaxHTTPResponseSize` for OCI **chart** pulls. The HIP's bounds cover the index only.

## Results (2026-12-11)

### Outcome

- Code commit `954d6cbac`, `feat(getter): fetch repository index artifacts with scoped credentials (HIP-9999)`, signed off. It changes 4 files, all under `pkg/getter/`.
- The `crit` review of the uncommitted changes approved it without comments.
- No command fetches a repository index yet. Two fixes apply to users now, for the registry clients the getter builds itself: `--registry-config` is honored, and the TLS server name is the host of the artifact.

### What was implemented

- `getter.go`: the option `withRegistryConfig`, not exported, and its wiring in `All`. The doc comments of `WithArtifactType` and `WithMaxResponseBodySize` cover the index.
- `ocigetter.go`: the `"repository-index"` branch of `get`, which calls `PullRepositoryIndex` with `WithMaxResponseBodySize`; scoped ad-hoc credentials, the credentials file and the server name in `newRegistryClient`, which now takes the reference being pulled.
- `ocigetter_registry_test.go` (new, package `getter_test`): `TestOCIGetter_RepositoryIndex` against the test registry of `repotest`, and a small fake registry with Basic authentication for `TestOCIGetter_AdHocCredentials`, `TestOCIGetter_UsesRegistryConfig` and `TestOCIGetter_TLSServerNameFromHref`.
- `ocigetter_test.go`: the two calls of `newRegistryClient` pass a reference.

### Gates, on the final code

- `make format`: green, no change.
- `make test-style`: 0 issues, after `maps.Copy` and `strconv.Itoa` replaced two constructs the linters flagged in the test.
- `make test`: green twice. The first run failed on a data race in the new fake registry, which recorded request headers from its handler goroutines without a lock. A mutex fixed it. The test then passed 5 times in a row and 3 shuffled runs with the race detector.
- Each of the 4 changes is needed for its own test: reverting the server name to the repository URL, dropping the credentials, offering them to all hosts, or dropping the credentials file turns exactly one test red.

### Differences from the steps above

- The tests are in a new file, `ocigetter_registry_test.go`, in package `getter_test`. The plan put them in `ocigetter_test.go`, which is in package `getter` and cannot import `repotest` without an import cycle.
- The table of credential tests is one test, `TestOCIGetter_AdHocCredentials`, with the 5 rows of the plan as subtests. The plan listed them as 4 tests.
- The fake registry of the credential tests answers a request without credentials with a 401, as a registry does, so a pull that must not receive credentials fails and the test checks the header the registry was offered.
- Before the change, pulling an index reference as a chart failed with `invalid reference`, not with `could not load config with mediatype` as step 2.1 says, because the chart path requires a tag or digest. The reference was red either way.

### Findings for later phases

- `registry.Client.Pull` requires a tag or digest in the reference. An index reference gets `latest` from `NormalizeRepositoryIndexReference`, and the index branch of the getter keeps the `oci://` prefix for it.
- The TLS server name stays fixed for the whole transport. A blob download that a registry redirects to another host is checked against the artifact's host, not the redirect target. This is not new in this phase and is not on the path of the index: `PullRepositoryIndex` reads the layer from the registry. Left as it is.
