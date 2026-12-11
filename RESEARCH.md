# Research Notes: OCI Chart Repository Index HIP

> Working research document (not for publication). Compiled against `helm/helm` `main` at `726597fae` (2026-12-08; version string `v4.3`; the v4.3.x patch tags live on release branches, not on `main`) and `helm/community` `main`.

---

## 1. Problem Statement & Real-World Evidence

### 1.1 The Gap in Helm Today
Helm supports two distinct distribution mechanisms that do not compose cleanly when an organization standardizes on OCI registries:

1. **Classic HTTP(S) Chart Repositories (`helm repo`)**: Defined by an `index.yaml` catalog served over HTTP(S). Supports `helm repo add`, `helm repo update`, offline `helm search repo`, `<repo>/<chart>` install/upgrade/pull/show, and catalog browsing by UIs/controllers.
2. **OCI Registries (`oci://`, HIP-0006)**: Every OCI repository path maps to **one chart** (`oci://<registry>/<namespace>/<chart>:<version>`). There is no multi-chart repository or catalog concept.

In air-gapped or registry-only environments (e.g., Harbor, Zot, Artifactory, Quay), operators already run an OCI registry for container images and OCI Helm charts. However, to provide a browsable/searchable **Helm repository**, their only supported option in Helm is to run and maintain a **separate HTTP web server** whose sole job is serving `index.yaml` with `oci://...` chart URLs. Harbor alone is not enough.

### 1.2 Concrete Evidence from SUSE / Rancher (`rancher/rancher` & Application Collection)
Inspecting `rancher/rancher` (`pkg/catalogv2/oci/oci.go` and `pkg/catalogv2/oci/client.go`, which imports `helm.sh/helm/v4`) shows the exact cost of this missing primitive:
- When a Rancher `ClusterRepo` points to an `oci://` namespace without an `index.yaml`, `GenerateIndex()` attempts to synthesize an `index.yaml` on the fly by:
  1. Calling `GET /v2/_catalog` (`orasRegistry.Repositories`) — which **returns every repository in the entire registry** (including all container images across unrelated projects), requires broad registry listing permissions, and **is disabled or unsupported on major registries** (GHCR, Docker Hub, AWS ECR, Google Artifact Registry, SUSE Application Collection `dp.apps.rancher.io`).
  2. Calling `GET /v2/<repo>/tags/list` for every repository matching the prefix.
  3. Pulling chart manifests/tarballs (`O(repos * tags)` HTTP requests when `DownloadAllTags` is enabled, requiring custom rate-limit/backoff workarounds via `capturewindowclient`; when disabled, historical versions lack metadata/digests/icons).
- Meanwhile, standalone `helm` CLI users cannot `helm repo add` an OCI catalog at all (`helm/helm#10565`, `helm/helm#11000`).
- Other CNCF projects hit similar walls:
  - **Cozystack** (`helm/community#424`) bundles ~158 charts into a bespoke Flux `OCIRepository` tarball because Helm has no OCI repository index.
  - **Flux CD** `HelmRepository` (`spec.type: oci`) does not carry an index either; it acts only as a URL prefix for individual `HelmChart` objects and cannot list or search charts.

---

## 2. Historical Context & Maintainer Positions

### 2.1 Why HIP-0006 Did Not Include `index.yaml` in OCI
1. **Matt Farina (chat with Silvio)**:
   - *"OCI was looking into adding a layer that would provide the same features. They never came to be, sadly."* (OCI search/catalog working groups and Reference Types ended up producing per-manifest `subject`/Referrers in OCI 1.1, not cross-repository package catalogs.)
   - *"OCI artifacts were just beginning and we were being conservative with them. Things have changed and I’m ok with a proposal for this."* (OCI Image & Distribution Specs v1.1 standardized `artifactType` and `application/vnd.oci.empty.v1+json` in Feb 2024.)
2. **2021-06-24 Helm Developer Call & 2026-01-08 Call** (documented in open PR `helm/community#472` by Joe Julian):
   - **Matt Butcher (2021-06-24)**: *"Each push would have to update one shared index file, and the OCI distribution API has no lock to stop two pushes from overwriting each other... we would have to basically implement a locking system on top of oci."*
   - **Matt Fisher (2021-06-24)**: *"if we're utilizing the distribution api servers as in what's hosted on azure acr, docker hub... we can't run a small daemon to automatically generate an index file [like ChartMuseum]."*
   - **Scott Rigby (issue `helm/helm#10553`, "Add shell completion for OCI feature", 2022-01-14)**: *"a container registry could hold helm charts, other non-container artifacts, and other containers. Because of that it doesn't make sense to query the ORAS API for all the images/artifacts within a repo, because helm would have to parse them all to know whether each is a chart or not."*
   - **Matt Farina (`helm/helm#31022` review, 2025-07-07)**: *"OCI registries aren't really Helm repositories. Helm repositories have an `index.yaml` file. Helm repos can be searched offline. There are differences."*
   - **Matt Farina (2026-01-08 Dev Call)**: *"OCI and Helm chart repositories are separate things. It's much cleaner not to mix the concepts and especially the code."*

### 2.2 Strategic Takeaway for This HIP
Every historical objection above was aimed at either:
- **Auto-mutating `index.yaml` during `helm push <chart>.tgz`** (race condition with no OCI lock), OR
- **Pretending a raw OCI registry without `index.yaml` is a Helm repo** (`helm/helm#31022`, `helm/helm#31837`, mixing live `/tags/list` queries into `helm search repo`).

Our proposal **avoids both**:
1. An OCI Helm repository **literally has an `index.yaml`** wrapped in a standard OCI 1.1 artifact, cached locally on `helm repo add`/`update`, and searched **offline** by `helm search repo`.
2. Chart upload (`helm push <chart>.tgz`) remains completely decoupled from index publication (`helm repo index` + `helm repo push`), matching static HTTP/S3/GitHub Pages chart repositories and requiring **zero distributed locks or server-side daemons**.
3. Code separation is preserved: `pkg/registry` handles OCI artifact pull/push, `pkg/repo/v1` handles `index.yaml` and local repo caching, and `OCIGetter` bridges them just like `HTTPGetter`.

---

## 3. Evidence from Past HIPs & Maintainer Review Rubrics

### 3.1 Official Maintainer Rubrics in `helm/community`
`helm/community` now contains `.agents/skills/hip-author` (merged in `#438` by `@gjenkins8`) and `.agents/skills/hip-reviewer` (open in `#440` by `@gjenkins8`), plus `hip-0001.md` clarifications (`#458`, `#459`). Key rules:
- **File & Preamble**: Must be submitted as `hips/hip-9999.md` with `hip: "9999"` and `status: "draft"` (`@scottrigby` requested this rename on `#410`: "please change to hip-9999 to start until a number is assigned").
- **Brevity & Focus**: `hip-author` explicitly warns: *"The single most common reason HIPs get rejected or stall is being too broad... Prefer focus over length — padding a section to hit a number buries its substance."*
  - Typical accepted feature HIP word counts: **827–1,858 words** (`hip-0008`: 827w, `hip-0020`: 867w, `hip-0022`: 994w, `hip-0023`: 1575w, `hip-0006`: 1858w).
- **Five Maintainer Review Dimensions (`hip-reviewer`)**:
  1. **Motivation & Rationale**: Concrete pain points, affected user roles, inadequacy of workarounds, and **why this belongs in Helm core rather than a plugin** (`#410`, `#458`).
  2. **Change Applicability (Breadth)**: Broad benefit (air-gapped ops, Harbor/Zot users, platform teams, GitOps/UI tools); zero overhead for users not using it.
  3. **Backwards Compatibility (`HIP-0004`)**: Purely additive; no CLI flag removals/repurposing; no breaking changes to `Chart.yaml`, `index.yaml`, or `repositories.yaml` (new fields in `repositories.yaml` must be optional).
  4. **Implementation Complexity & Feasibility**: Single-repo (`helm/helm`), zero new Go dependencies, no external CLI tools (`oras`/`crane`) required for normal Helm usage (`@sabre1041` pushed back on `#424` specifically for requiring external tools to publish).
  5. **Security Implications**: Must proactively address credential scoping, size/DoS bounds, plain-HTTP opt-in, and digest integrity — never dismiss with `"None"` when network/auth boundaries are touched.

### 3.2 Why Other OCI HIPs Stalled (Lessons Learned)
- `helm/community#424` (*OCI Artifact Selection and Referrers Support*): Bundled two independent features (Image Index selection + `--subject` Referrers API) and required external tools (`oras`, `crane`) to assemble artifacts (`@sabre1041` requested changes).
- `helm/helm#31022` & `#31837` (*`helm search repo oci://...`*): Submitted code without a HIP and conflated live OCI tag listing with offline `index.yaml` repo search (`@mattfarina` requested changes).
- `helm/community#441` (*Expanding digest support*): `@gjenkins8` and `@TerryHowe` pushed back against adding redundant CLI flag variations when standard OCI URI syntax (`repo:tag@sha256:...`) already expresses tags and digests cleanly.

---

## 4. Codebase Audit (`helm/helm` `main` at `726597fae`)

### 4.1 Relevant Packages & Existing Precedents
Helm v4 already has all foundational machinery in place (`go.mod` already includes `github.com/opencontainers/image-spec v1.1.1` and `oras.land/oras-go/v2 v2.7.0` — **zero new dependencies**):

- **`pkg/registry/generic.go` & `pkg/registry/plugin.go`**:
  - Helm v4 introduced `GenericClient.PullGeneric` and `Client.PullPlugin` (commit `7d22bb25`, Scott Rigby).
  - `PullPlugin` already implements the OCI v1.1 **read** path for non-chart artifacts, which is the precedent the index artifact actually needs:
    - `manifest.MediaType`: `application/vnd.oci.image.manifest.v1+json`
    - `manifest.ArtifactType` is checked first, with a legacy fallback to `manifest.Config.MediaType` when `manifest.ArtifactType == ""` (`pkg/registry/plugin.go:89-96`) — the same fallback rule the distribution spec mandates for referrers listings.
    - When `artifactType` is set, **any** `config.mediaType` is accepted, and the config blob is never fetched (`PullPlugin`'s `GenericPullOptions.AllowedMediaTypes` omits it, so `PreCopy` skips it).
    - It is a precedent for the **classification rule only**. `PullPlugin` checks the artifact type *after* `PullGeneric` has copied every tar or tar+gzip layer into an unbounded memory store, so it is not a model for bounded pulls. An index pull must fetch and classify the manifest first (`FetchReference`), then fetch one size-checked layer.
- **Helm does not yet *write* `application/vnd.oci.empty.v1+json`**: `rg` over the tree finds that media type only in test fixtures (`internal/plugin/installer/oci_installer_test.go:113,157`). Production `pkg/registry/client.go:743-748` still writes `json.Marshal(Chart.yaml)` as the config blob for charts, and Helm has no `helm plugin push`. So the empty-config shape is **new for Helm**, not an established Helm precedent: it is spec-mandated *when* a config is empty (image-spec v1.1.1 `manifest.md`: "If the `config.mediaType` is set to the empty value, the `artifactType` MUST be defined") and is what ecosystem tooling (`oras`, `cosign`) produces. Consequences: (a) the HIP should say "follows the OCI 1.1 artifact shape used by ecosystem tooling", not "matches Helm's existing plugin artifacts"; (b) an implementation must not cite plugin artifacts as proof that Helm already writes this shape.
- **`pkg/registry/constants.go` & `HIP-0017`**:
  - Helm's IANA-registered vendor subtree is `application/vnd.cncf.helm.*`:
    - `application/vnd.cncf.helm.config.v1+json`
    - `application/vnd.cncf.helm.chart.content.v1.tar+gzip`
    - `application/vnd.cncf.helm.chart.provenance.v1.prov`
- **`pkg/getter/getter.go` & `pkg/getter/ocigetter.go`**:
  - `getter.Getters()` registers `OCIGetter` for scheme `"oci"`.
  - `getter.WithArtifactType(string)` **already exists** (`pkg/getter/getter.go:150`), switching `OCIGetter.get()` between `"chart"` (default) and `"plugin"` (`pkg/getter/ocigetter.go:67`). Adding `"repository-index"` (or constant) fits the exact existing pattern!
- **`pkg/repo/v1/chartrepo.go` & `pkg/repo/v1/index.go`**:
  - `NewChartRepository` looks up `getters.ByScheme(u.Scheme)` — so `u.Scheme == "oci"` **already resolves to `OCIGetter`**!
  - `DownloadIndexFile()` currently calls `ResolveReferenceURL(r.Config.URL, "index.yaml")`, fetches via `r.Client.Get(...)`, validates via `loadIndex()` (which supports both YAML and JSON via `jsonOrYamlUnmarshal` and enforces `MaxIndexEntries = 100_000`), and writes `<name>-index.yaml` and `<name>-charts.txt` to `$HELM_REPOSITORY_CACHE`.
- **`pkg/downloader/chart_downloader.go`**:
  - When installing/pulling `<reponame>/<chartname>`, `ResolveChartVersion` loads cached `<reponame>-index.yaml`, extracts `cv.URLs[0]`, resolves relative URLs via `repo.ResolveReferenceURL`, and returns `(cv.Digest, resolvedURL)`.
  - If `resolvedURL` has scheme `oci://`, `DownloadToCache`/`DownloadTo` select `OCIGetter` and pull the `.tgz` chart layer (and `.prov` if verifying). No registry client is injected on this path, so `OCIGetter` builds its own. That client:
    - carries no repository credentials;
    - reads only the **default** registry config path (`ClientOptCredentialsFile` is never set, so `--registry-config`/`HELM_REGISTRY_CONFIG` are ignored);
    - gets plain HTTP only from the CLI flag;
    - takes the TLS `ServerName` from the **repository** URL (`ocigetter.go:150-154`), not the chart host.
  - Digest verification: only `DownloadToCache` (install/upgrade/template/show) compares the downloaded bytes with `cv.Digest`; it was added by GHSA-7jrj-346p-74mh, commit `2c82bee41`. `DownloadTo` (`helm pull`, `helm dependency update/build`) uses the digest only as a cache key. `--repo` flows never see it, because `FindChartInRepoURL` returns only a URL.
  - The `hash` that `ResolveChartVersion` returns has two meanings: the chart tgz sha256 from the index for `<repo>/<chart>`, but the **manifest** digest for `oci://…:tag@digest` refs (`ValidateReference`). New verification code must tell them apart.
  - With `--repo`, `IsOCI` is checked on the *original* chart name (`install.go:938`, `pull.go:94`), so the command's registry client isn't injected for an `oci://` chart URL. Passing a `--version` range then fails in `ValidateReference` (`chart reference and version mismatch`); this already affects HTTP indexes that list `oci://` URLs today.

### 4.2 Recent Security Advisories in `main` (Dec 2026) That We Must Respect
1. **`GHSA-qjw6-785x-f32h` (commit `3624c86f`) — OCI Basic Auth Credential Scoping**:
   - Ad-hoc `--username`/`--password` credentials passed to `registry.Client` must be **scoped to the target registry host** via `registry.ClientOptBasicAuthForHost(host, user, pass)` unless `--pass-credentials-all` is set (`ClientOptBasicAuthAllHosts`), falling back to the credential store (`helm registry login` / Docker config) for other hosts.
   - **Code gap found**: `OCIGetter.newRegistryClient()` (`pkg/getter/ocigetter.go:103-172`) currently ignores `g.opts.username`, `g.opts.password`, and `g.opts.passCredentialsAll` completely, and it never sets the registry credentials file (see §4.1).
   - Wiring them in **unconditionally** would regress **HTTP** repositories whose charts live in a same-host OCI registry (Harbor serves both). The HTTP repository's credentials would become the ad-hoc credential for that host, and `ClientOptBasicAuthForHost` falls back to the credential store only for *other* hosts, so a working `helm registry login` credential would be shadowed. Gate the wiring on the repository URL being `oci://`.
   - `ClientOptBasicAuthAllHosts` (pass-credentials-all) bypasses the credential store entirely, so with it, other registries lose their `helm registry login` credentials.
2. **`GHSA-2hw7-vh8c-mm54` (commit `67823c3e`) — `MaxIndexGetSize` (100 MiB) & `MaxIndexEntries` (100,000)**:
   - Guards against OOM DoS from malicious or oversized `index.yaml` responses.
   - **Code gap found**: `OCIGetter` uses `oras.Copy` into `memory.New()`, which currently ignores `g.opts.maxResponseSize` (`WithMaxResponseBodySize`). For OCI index pulls, the layer descriptor size must be checked against the limit **before** fetching. Decompression must read at most `limit+1` bytes and **fail** when more arrive: a bare `io.LimitReader` silently truncates, and truncated YAML can still parse as a partial index.
   - `PreCopy` on `oras.Copy` is not enough on its own. It sees only descriptors, so it can't check `artifactType` before layers are fetched. `PullGeneric` → `newReference(...).String()` also drops `@digest` when a tag is present (Pitfall 1). A dedicated pull is needed: `FetchReference` for the manifest, then classification, a size check, and `Fetch` for one layer.
   - `MaxIndexEntries` is counted *after* the full unmarshal (`index.go:393-401`). Peak parse memory is bounded by the (decompressed) size limit, not by the entry count.

---

## 5. Pitfalls, Edge Cases & Design Trade-offs Discovered

### Pitfall 1: Registry Path Structure Restrictions (Why Explicit Index Artifact Reference Beats Implicit `/index:latest`)
The per-registry rules below come from common knowledge and were not checked against vendor docs; verify them in an interop run.
- **Harbor, GHCR**: Reject single-segment repositories (`harbor.io/myproject:latest` is invalid; must be at least `harbor.io/<project>/<repo>:<tag>`).
- **Quay**: quay.io uses `<namespace>/<repo>`; whether repositories nest deeper depends on the Quay version.
- **Docker Hub**: Rejects 3+ segment repositories (`docker.io/myorg/charts/index:latest` is invalid; strictly `<org>/<repo>:<tag>`).
- **Google Artifact Registry**: Requires 3+ segments (`<region>-docker.pkg.dev/<project>/<registry>/<repo>:<tag>`).
- **Versioned catalogs**: Platforms like Rancher maintain release-specific catalog branches (`v2.10`, `v2.11`) or digest-pinned air-gap catalogs (`@sha256:...`).
- **Conclusion**: `helm repo add <name> <oci-ref>` and `helm repo push <index-file> <oci-ref>` should take the **explicit OCI repository reference of the index artifact** (`oci://<host>/<path>[:<tag>][@<digest>]`), defaulting `:tag` to `:latest` when neither `:tag` nor `@digest` is given. Any valid OCI tag (not just SemVer — e.g. `latest`, `stable`, `v2.10`) or digest is allowed.
- **Bugs in `pkg/registry/reference.go:70-75` to watch during implementation**:
  - `newReference("ghcr.io/org/index")` produces `"ghcr.io/org/index@"` when both `Tag` and `Digest` are empty.
  - With **tag and digest**, `newReference("h/repo:1.0@sha256:…").String()` returns `h/repo:1.0` and the digest pin is silently dropped. `reference_test.go:48-54` codifies this behaviour.
  - Index references therefore need their own normaliser instead of changing `newReference`, which chart flows share. It defaults to `:latest`, and when both a tag and a digest are given, the digest wins.

### Pitfall 2: Air-Gap Mirroring / Harbor Replication & Relative Chart URLs (Plus Go `net/url` Colon Trap!)
- When an air-gapped operator replicates an upstream OCI project (e.g., `registry.suse.com/rancher/*` -> `harbor.internal/mirror/rancher/*`) using Harbor replication, `skopeo`, `oras cp`, or `hauler`, blobs are copied byte-for-byte (preserving digests and signatures).
- If `index.yaml` only contained hardcoded absolute URLs (`oci://registry.suse.com/rancher/fleet:0.11.0`), `helm install fleet rancher/fleet` against the air-gapped mirror would still try to pull the chart from `registry.suse.com` and fail!
- **Solution**: Support both absolute `oci://...` URLs and **RFC 3986 relative URI references** (`./<chart>:<version>`, e.g. `./fleet:0.11.0`, or `<subpath>/<chart>:<version>`) in `index.yaml` `urls`.
  - **Go `net/url` trap**: Bare `"fleet:0.11.0"` (without `./`) is parsed by RFC 3986 / Go's `url.Parse` as `Scheme: "fleet", Opaque: "0.11.0", IsAbs: true`! A bare digest form `"fleet@sha256:abc"` fails to parse (`first path segment in URL cannot contain colon`). Prefixing with `./` (`"./fleet:0.11.0"`) is standard RFC 3986 Section 4.2 syntax for relative segments containing colons (`IsAbs: false`, `Scheme: ""`, `Path: "./fleet:0.11.0"`).
  - **Resolution rule**: When `repoURL` is `oci://<host>/<namespace>/<index-repo>[:<tag>][@<digest>]`, relative chart URLs resolve against the index artifact's parent namespace `oci://<host>/<namespace>/` (e.g., `oci://harbor.internal/mirror/rancher/index:v2.10` + `./fleet:0.11.0` -> `oci://harbor.internal/mirror/rancher/fleet:0.11.0`). Works identically for 1-segment (`localhost:5000/index`), 2-segment (`docker.io/org/index`, `harbor.io/proj/index`), and N-segment paths!
  - **This is plain RFC 3986 resolution, but not what Helm does today.** `ResolveReferenceURL` forces directory semantics by appending `/` to the base (`chartrepo.go:270-272`), so today `oci://h/team/index:latest` + `./fleet:0.11.0` gives `oci://h/team/index:latest/fleet:0.11.0`. An `oci://`-only branch is needed. It must also ignore a trailing `/` on the base, which would otherwise bring directory semantics back.
- **`helm repo index` fix**:
  - Today `helm repo index dir --url oci://example.com/charts` writes broken URLs `oci://example.com/charts/alpine-0.1.0.tgz`.
  - Today `--url oci://` writes `oci://alpine-0.1.0.tgz`, where the file name becomes the **host**, and for sub-directories `oci://universe/zarthal-1.0.0.tgz`. That happens because `IndexDirectory` pre-joins `URLJoin("oci://", "")`, which returns `"oci:"`, before `MustAdd` runs, so the fix has to be in `IndexDirectory` too.
  - With `--url oci://<host>/<path>`: emit `oci://<host>/<path>/<name>:<version>`.
  - With `--url oci://` (scheme only, empty host — zero new CLI flags needed!): emit relative `./<name>:<version>`.
  - Without `--url`: unchanged (`<name>-<version>.tgz`) for 100% HTTP backwards compatibility.

### Pitfall 3: Wire Size of `index.yaml` Over OCI (transport compression is not a lever)
- `pkg/getter/ocigetter.go:120` sets `DisableCompression: true` on the transport it builds in `newRegistryClient()`, and OCI blob storage/CDN redirects serve blobs without HTTP `Content-Encoding: gzip` in practice. `HTTPGetter` sets `DisableCompression: true` as well (`httpgetter.go:143,167`), so Helm doesn't transport-gzip HTTP index downloads either.
- **Nuance, verified**: that transport is used only when no registry client is injected. `helm pull oci://...`, `helm install oci://...` and OCI `helm dependency` all inject one (`pkg/action/pull.go:96`, `pkg/action/install.go:939`, `pkg/downloader/manager.go:358`), and the injected client's transport (`pkg/registry/transport.go` `defaultTransport()`) clones `http.DefaultTransport`, i.e. compression **enabled**. Paths built from `getter.All` without a client get the disabled-compression transport: `helm repo add`/`repo update`, `FindChartInRepoURL`, chart pulls for `<repo>/<chart>` that resolve to `oci://`, and chart pulls after `--repo` (where `IsOCI` is checked on the original name).
- Consequence: HTTP-level gzip is path-dependent, so `helm repo push`/pull must not rely on it. Compression has to live in the artifact layer, which is also the safer design — a CDN that gzips a manifest body breaks `Docker-Content-Digest` verification of content-addressed data.
- Large real-world `index.yaml` files are 15–60 MB uncompressed YAML, but 1–4 MB gzipped (~12–15x smaller). These figures were not measured during planning; measure them before quoting.
- **Solution**:
  - Follow OCI Image Spec v1.1 "Guidelines for Artifact Usage" #2:
    - `mediaType`: `application/vnd.oci.image.manifest.v1+json`
    - `artifactType`: `application/vnd.cncf.helm.repository.index.v1+yaml` (with pull fallback to `config.mediaType` for pre-OCI-1.1 registries)
    - `config`: `application/vnd.oci.empty.v1+json` (`{}`, 2 bytes, `sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a`) — new for Helm, not an existing Helm convention (see §4.1). Required because `config` is a REQUIRED descriptor: `artifactType` alone cannot express "no config".
    - `layers[0]`: `helm repo push` writes gzip-compressed `application/vnd.cncf.helm.repository.index.v1.yaml+gzip`. On pull, Helm accepts **both** `application/vnd.cncf.helm.repository.index.v1.yaml+gzip` and uncompressed `application/vnd.cncf.helm.repository.index.v1+yaml` (so pushing raw `index.yaml` via `oras push` also works seamlessly).

### Pitfall 4: `helm push` vs `helm repo push`
- `helm push <chart.tgz> oci://<host>/<prefix>` takes a **namespace prefix without basename or tag** and derives `<name>:<version>` from `Chart.yaml`.
- `index.yaml` has no `name` or `version` field; its destination must be an explicit OCI repository reference `oci://<host>/<path>[:<tag>]`.
- Adding `helm repo push [INDEX_FILE] [OCI_URL]` under `helm repo` avoids overloading `helm push` with conflicting argument rules, validates the index via `repo.LoadIndexFile` before upload, and requires zero external tooling (`oras`).

### Pitfall 5: `Chart.yaml` `dependencies[].repository` Disambiguation
- In HIP-0006, `dependencies[].repository: "oci://example.com/charts"` means "direct OCI chart prefix; pull `oci://example.com/charts/<dep.name>:<dep.version>` without an index".
- Meanwhile, `pkg/downloader/manager.go:605` currently rewrites `@myrepo` / `alias:myrepo` to `repo.URL`, and `internal/resolver/resolver.go:124` then checks `if !registry.IsOCI(d.Repository)`, skipping the cached `index.yaml`!
- Other places that treat every `oci://` dependency as a prefix:
  - `resolveRepoNames` checks `IsOCI` *before* alias and URL matching (`manager.go:594`), so an `oci://` URL can never match an entry;
  - `resolver.go:178` skips the "has URLs" check for all OCI dependencies;
  - `findChartURL` returns early for `oci://` (`manager.go:726`);
  - `parseOCIRef`'s regex breaks digest URLs (`manager.go:380`);
  - `downloadAll` injects the shared CLI registry client, built with `registryHost=nil`, so entry credentials and `plain_http` are lost (`manager.go:352-359`);
  - `hasAllRepos` skips OCI dependencies (`manager.go:479`).
- `Chart.lock` stores only the URL. A literal `oci://…/index` dependency is therefore index-backed where that URL is configured, and a prefix elsewhere. `@alias` fails clearly when the repository is missing.
- **Clean rule**:
  - Unmanaged `repository: "oci://..."` in `Chart.yaml` keeps HIP-0006's direct prefix behavior (100% backwards compatible).
  - When a dependency references a repository configured in `repositories.yaml` (via `@<name>`, `alias:<name>`, or matching a configured `repo.URL`), Helm resolves the dependency from that repository's cached `index.yaml`!

### Pitfall 6: `--plain-http` Persistence in `repositories.yaml` & `ChartDownloader` Option Propagation
- HTTP repositories encode TLS vs plain HTTP in the scheme (`https://` vs `http://`). OCI URLs always use `oci://`.
- Adding `--plain-http` to `helm repo add` and persisting `plain_http: true` (`omitempty`) on `repo.Entry` in `repositories.yaml` ensures `helm repo update` and `helm install <repo>/<chart>` honor plain HTTP consistently.
- Also noted in `pkg/downloader/chart_downloader.go:455`: `ResolveChartVersion` currently propagates `CertFile`/`KeyFile`/`CAFile` and `Username`/`Password` from `r.Config`, and must also propagate `InsecureSkipTLSVerify` and `PlainHTTP`. Three refinements:
  - `InsecureSkipTLSVerify` is already missing there for HTTP repositories (a pre-existing gap);
  - propagation must be **host-scoped**: `ClientOptPlainHTTP` is client-wide, and an entry's `plain_http` must not downgrade other registries named by absolute chart URLs;
  - on the dependency path, getter options do nothing while `downloadAll` injects `WithRegistryClient`.

### Pitfall 7: Why Not a Downloader Plugin? (Key Maintainer Question)
- `getter.Getters()` (`pkg/getter/getter.go:224`) already registers built-in `OCIGetter` for the `oci` scheme **ahead of** `pluginDownloaders` in `Providers.ByScheme()`. A downloader plugin cannot override `oci://` and would require a non-standard scheme (e.g., `oci-repo://`), fragmenting `index.yaml` and ecosystem interoperability across Helm, Harbor, Rancher, Flux, and Argo CD.

---

## 6. Verified Spec and Library Facts

### 6.1 Spec facts verified against upstream tags (not from memory)
- `opencontainers/image-spec` **v1.1.0** published 2024-02-15; **v1.1.1** 2025-03-03. `opencontainers/distribution-spec` **v1.1.0** published 2024-02-15; **v1.1.1** 2025-01-29. So "OCI specifications v1.1 (February 2024)" in the HIP is accurate.
- `artifactType` and `subject` do **not** exist in image-spec **v1.0.2** (`manifest.md`, `image-index.md`); both were introduced in v1.1, together with `artifactType` on `Descriptor`, "Guidance for an Empty Descriptor", and "Guidelines for Artifact Usage".
- Empty descriptor: `application/vnd.oci.empty.v1+json`, payload `{}`, size `2`, digest `sha256:44136fa3...`; preferred over a 0-byte blob because *"practice has shown that not to be ubiquitously supported."*
- `manifest.md` (v1.1.1): `artifactType` *"MUST be set when `config.mediaType` is set to the empty value"*, and implementations *"MUST NOT error on encountering an `artifactType` that is unknown"*. Consumers that do not know `config.mediaType` *"MUST NOT attempt to parse the referenced content... and instead consider the referenced content as arbitrary binary data"*.
- `descriptor.md` (v1.1.1): descriptor `artifactType` *"is the value of the config descriptor `mediaType` when the descriptor references an image manifest"* — `artifactType` is a hoisted copy of `config.mediaType`, which is why the fallback rule is sound rather than a hack.
- `distribution-spec` v1.1.1 referrers listing: descriptors *"MUST include an `artifactType` field... If the `artifactType` is empty or missing in the image manifest, the value of `artifactType` MUST be set to the config descriptor `mediaType` value."*
- `config` is a REQUIRED manifest property, so "no config" is not expressible; that is the whole reason the empty-JSON convention exists.
- `distribution-spec` v1.1.1 `spec.md` does not mention `/v2/_catalog` at all. It is a Docker Registry API extension implemented by `distribution/distribution`, not part of the OCI spec.
- `sha256("{}") = 44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a` (verified locally).

### 6.2 Library facts (oras-go v2.7.0)
- `oras.PackManifest(ctx, pusher, oras.PackManifestVersion1_1, artifactType, opts)` (`pack.go:139`, `packManifestV1_1` at `:306`) writes exactly the index shape: the empty-JSON config, top-level `mediaType`, `artifactType`, the given layers, and a `created` annotation if one is missing. `PackManifestVersion1_0` without a config descriptor puts `artifactType` into `config.mediaType` with a `{}` blob, which is exactly the legacy fallback shape. No new dependency is needed.
- `remote.Repository` limits manifest fetches to 4 MiB (`MaxMetadataBytes`), and `content.ReadAll` checks size and digest against the descriptor.

---

## Appendix A: OCI Artifact Anatomy Diagrams

All diagrams reference image-spec v1.1.1 / distribution-spec v1.1.1 shapes and the Helm code paths cited in §4.

### A.1 Anatomy: what a reference resolves to

```
  oci://harbor.example.com/team/mychart:1.2.3
                  |
                  |  tag  ->  manifest digest  (content-addressed)
                  v
  +---------------------------------------------------------------------------+
  |  MANIFEST BLOB                     (its sha256 is what a digest pin names)|
  |                                                                           |
  |   schemaVersion : 2                                                       |
  |   mediaType     : application/vnd.oci.image.manifest.v1+json  .. [SLOT 1] | "I am a manifest"
  |   artifactType  : <artifact kind, OPTIONAL>                   .. [SLOT 2] | "what artifact am I"
  |   annotations   : { org.opencontainers.image.*: ... }                     |
  |   subject       : <descriptor of another manifest, OPTIONAL>              | -> referrers API
  |                                                                           |
  |   config  { mediaType, digest, size }        ONE, REQUIRED                |
  |      |                                                                    |
  |      +-.mediaType ....................................... [SLOT 3]        | "legacy kind slot"
  |                                                                           |
  |   layers [ { mediaType, digest, size, annotations? }, ... ]  N, >=0       |
  |      +-.mediaType ....................................... [SLOT 4]        | "what is in this blob"
  +-----+--------------------+------------------------------------------------+
        |                    |
        v                    v
  +-------------------+  +----------------------------------+
  | CONFIG BLOB       |  | LAYER BLOB(S)                    |
  | (JSON)            |  | (opaque bytes; may be empty set) |
  | "about the thing" |  | "the thing"                      |
  +-------------------+  +----------------------------------+

  NB: blobs are NOT self-describing. Their type lives only in the descriptor
      that points at them, which is why the 4 slots above are the whole story.
```

### A.2 Examples

```
 (A) CONTAINER IMAGE  --  multi-arch, extends nothing
 oci://registry.example.com/app:1.0
   |
   +--> INDEX        mediaType    = application/vnd.oci.image.index.v1+json
        |             artifactType = (absent)
        |             manifests[]  = { platform:{os,architecture}, artifactType:(absent) }
        v
      MANIFEST       mediaType    = application/vnd.oci.image.manifest.v1+json
                     artifactType = (absent)                     <- legal: not required for images
        +-- config        mediaType = application/vnd.oci.image.config.v1+json
        |                 blob      = { architecture, os, config:{Entrypoint,Cmd,Env,...},
        |                               rootfs:{diff_ids:[...]}, history:[...] }
        |                             ^ ImageID == this blob's digest
        +-- layers[0]     mediaType = application/vnd.oci.image.layer.v1.tar+gzip
        +-- layers[1]     mediaType = application/vnd.oci.image.layer.v1.tar+gzip

 (B) HELM CHART  --  HIP-0006, what `helm push` does today  (pre-1.1 shape)
 oci://registry.example.com/team/mychart:1.2.3
   |
   v
   MANIFEST             mediaType    = (absent from the manifest JSON: tagManifest, client.go:976,
                                        omits it; only the descriptor/Content-Type carries
                                        application/vnd.oci.image.manifest.v1+json)
                        artifactType = (absent)
     +-- config          mediaType = application/vnd.cncf.helm.config.v1+json
     |                    blob      = json.Marshal(Chart.yaml)
     |                                {name,version,appVersion,description,...}
     |                                <- metadata only, NOT chart content
     +-- layers[0]        mediaType = application/vnd.cncf.helm.chart.content.v1.tar+gzip
     |                    blob      = mychart-1.2.3.tgz
     +-- layers[1]        mediaType = application/vnd.cncf.helm.chart.provenance.v1.prov  (opt)
                          blob      = mychart-1.2.3.tgz.prov

 (C) HELM PLUGIN  --  Helm v4 `plugin install oci://...` (1.1 shape on read)
   MANIFEST             mediaType    = application/vnd.oci.image.manifest.v1+json
                        artifactType = application/vnd.helm.plugin.v1+json
     +-- config          mediaType = application/vnd.oci.empty.v1+json
     |                    blob      = {}                                   (2 bytes)
     +-- layers[0]        mediaType = application/vnd.oci.image.layer.v1.tar
     |                    annotations { org.opencontainers.image.title: myplug-0.1.0.tgz }
     +-- layers[1]        mediaType = ... optional .prov
                          (pkg/registry/plugin.go accepts this on PULL; the empty-config
                           variant exists only in Helm's test fixtures, see §4.1.
                           Helm has no `plugin push`.)

 (D) HELM REPOSITORY INDEX  --  THIS HIP  (1.1 shape, empty config)
 oci://harbor.example.com/team/index:latest
   |
   v
   MANIFEST             mediaType    = application/vnd.oci.image.manifest.v1+json
                        artifactType = application/vnd.cncf.helm.repository.index.v1+yaml
     +-- config          mediaType = application/vnd.oci.empty.v1+json
     |                    blob      = {}   sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a
     +-- layers[0]        mediaType = application/vnd.cncf.helm.repository.index.v1.yaml+gzip
                          annotations { org.opencontainers.image.title: index.yaml.gz }
                          blob      = gzip(index.yaml)
                          (pull also accepts ...index.v1+yaml, uncompressed: `oras push` interop)

 (E) FALLBACK SHAPE  --  what any of B/C/D look like with artifactType stripped
   MANIFEST             artifactType = (absent)
     +-- config          mediaType    = <the artifact kind goes here>
     rule: kind := manifest.artifactType  ??  manifest.config.mediaType
```

### A.3 The same four slots, side by side

```
                            artifactType [2]                       config.mediaType [3]                  layers[].mediaType [4]
                          ------------------------------------  --------------------------------------  ----------------------------------------
 container image           (absent)                              ...oci.image.config.v1+json             ...oci.image.layer.v1.tar+gzip
 helm chart (HIP-0006)     (absent)                              ...cncf.helm.config.v1+json             ...cncf.helm.chart.content.v1.tar+gzip
                                                                                                         ...cncf.helm.chart.provenance.v1.prov
 helm plugin (v4)          ...helm.plugin.v1+json                application/vnd.oci.empty.v1+json       ...oci.image.layer.v1.tar
 helm repo index (HIP)     ...cncf.helm.repository.index.v1+yaml application/vnd.oci.empty.v1+json       ...index.v1.yaml+gzip
                                                                                                         ...index.v1+yaml
```

### A.4 Why `{}` and why the pair

```
  config is REQUIRED  ->  "no config" is not expressible
                          |
                          +--> point it at the canonical empty JSON blob
                               application/vnd.oci.empty.v1+json   payload {}   size 2
                               (spec: a 0-byte blob is preferable but "not ubiquitously
                                supported", hence {} rather than nothing)
                          |
                          +--> therefore identity MOVES to artifactType:
                               "if config.mediaType is the empty value,
                                artifactType MUST be defined"
                               |
                               +--> and therefore a client can classify the artifact from
                                    the manifest header alone: no blob fetch, no parse.
```

### A.5 Three notes that go with the diagrams

- **`[1]` is a manifest, `[4]` is a blob.** `manifest.mediaType` describes the document just fetched; `layers[].mediaType` describes unrelated bytes elsewhere. That split is why the HIP keys selection on `artifactType` (slot 2) rather than on a layer type.
- **Slot 2 is a hoisted copy of slot 3** for image-shaped manifests (see §6.1), which is why the fallback rule in (E) is sound rather than a hack.
- **(B) and (D) are legitimately inconsistent.** Helm charts still use the "config carries Chart.yaml" shape; the index uses "empty config + `artifactType`". Different artifact kinds, both spec-legal. A reviewer may ask why the index does not reuse Helm's chart config media type; the answer is that an index has no per-artifact metadata beyond the YAML itself, and the empty-config form is what generic tooling (`oras`, `cosign`, `skopeo`) recognises.
