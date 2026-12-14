# Backlog: not part of this plan

> **Do not implement anything here while carrying out `PLAN.md`.** These are follow-ups noticed during planning. The HIP doesn't need them, and they are kept only so the findings aren't lost.

| Item | Why | Size |
|---|---|---|
| **Suspected bug: `helm install oci://h/c:1.0.0@sha256:<manifest>`** | `ValidateReference` returns the manifest digest as `hash`. `DownloadToCache` then compares it with `sha256(chart layer)`, so the install probably fails with `downloaded content digest mismatched`. Only `helm pull` (`DownloadTo`) has a regression test (`TestPullOCIWithTagAndDigest`). Not verified. | S |
| **Index-digest checks for HTTP-hosted indexes** | `helm pull <repo>/<chart>`, `helm dependency update/build` and `--repo` don't check the index `digest` for HTTP repositories. The plan adds the check only for OCI-hosted indexes (D14), to keep HTTP behaviour unchanged. | S–M |
| **Size-limit OCI chart pulls** | `OCIGetter` chart pulls (`PullGeneric` into `memory.New()`) ignore `WithMaxResponseBodySize` and `DefaultMaxHTTPResponseSize`, so a malicious manifest can declare a huge layer. An index makes this easier to reach, since it can point at any registry. | S |
| **Per-call options in `OCIGetter.Get`** | `Get` mutates `g.opts`, unlike `HTTPGetter`, so options pile up between calls and concurrent `Get`s race. | S |
| **`OCIGetter` `WithTransport` branch** | It ignores `plainHTTP`, credentials and the credentials file. | S |
| **`--plain-http` is dropped with TLS flags** | Found in phase 4. `newRegistryClient` in `pkg/cmd/root.go` applies `plainHTTP` in `newDefaultRegistryClient` only. With `--cert-file` and `--key-file`, `--ca-file` or `--insecure-skip-tls-verify`, it builds the client through `newRegistryClientWithTLS`, which never receives `plainHTTP`. `helm push`, `helm pull` and `helm repo push` then reach a plain-HTTP registry over TLS. | S |
| **`insecure_skip_tls_verify` for HTTP repositories** | `ResolveChartVersion` never passes `rc.InsecureSkipTLSVerify` for `<repo>/<chart>` downloads from HTTP repositories. | S |
| **`newReference` drops `@digest` when a tag is present** | `String()` returns `host/repo:tag`, and `reference_test.go` codifies it. Chart flows work around it in `ValidateReference`. | M |
| **OCI-aware filenames in `DownloadTo`** | Digest URLs produce `chart@sha256-<hex>.tgz`. | S |
| **A command to fetch an index** (`helm repo pull`, or `helm repo index --merge oci://…`) | Merging into an existing OCI index currently needs `helm repo add` and a copy from the cache, or `oras`. It would need a HIP amendment. | M |
| **Conditional `repo update`** | Check the tag with HEAD and skip the download when the manifest digest equals the cached one. | M |
| **`helm repo push --legacy-manifest`** | Write the pre-1.1 shape for registries that reject `artifactType`. Only worth it if the phase 8 matrix finds such a registry. | S |
| **Validate chart names in `helm repo index --url oci://…`** | Fail early on names that aren't valid OCI repository components. | S |
| **Chart manifests' top-level `mediaType`** | `tagManifest` leaves it out (`client.go:976`), although image-spec says it SHOULD be present. Adding it changes chart manifest digests. | S |
| **Fix the `MaxIndexEntries` comment** | `pkg/repo/v1/index.go` mentions a `MaxIndexSize` that doesn't exist; it should be `MaxIndexGetSize`. | XS |
| **HIP text nits** | The "How to teach this" section still links Registries with `[…][https://…]` reference syntax; there's a typo "compatiblity" in Backwards compatibility. | XS |
| **Data race in `parallelRepoUpdate`** | Found in the phase 0 baseline (`plan/baseline.md`). `pkg/downloader/manager.go` starts one goroutine per repository, and each prints to the same `m.Out` writer with nothing synchronising them (`manager.go:706`). Under `-race`, `TestUpgradeDependencyUpdateOCINoPanic` failed in 1 of 10 runs, and `TestDependencyBuildCmdWithHelmV2Hash` in 1 of 1 full run of phase 4. `helm repo update` takes the same path. | S |
| **`TestConcurrencyDownloadIndex` depends on the listen backlog** | Found in the phase 0 baseline. `pkg/repo/v1/chartrepo_test.go` calls `DownloadIndexFile()` from 150 goroutines against one `httptest` server, and a few dials fail with `connection reset by peer`. It failed in 2 of 10 runs without `-race` and in 0 of 10 with it. | S |
| **`TestLocalInstallerNotAFolder` uses the real `HELM_DATA_HOME`** | Found in the phase 0 baseline. It is the only test of its group in `internal/plugin/installer/local_installer_test.go` that doesn't call `ensure.HelmHome`, so it runs `os.MkdirAll` in the user's real data directory and creates `plugins/` there when it is missing. | XS |
| **TLS server name of getter-built registry clients** | Found in phase 2. `OCIGetter.newRegistryClient` sets `tls.Config.ServerName` to one host for the life of the transport. A blob download that the registry redirects to another host is then checked against the wrong name. Leaving `ServerName` empty lets Go use the host of each connection. | S |
