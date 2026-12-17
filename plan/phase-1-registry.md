# Phase 1: `pkg/registry`, the artifact format, references, push and pull

Status: **Done** (2026-12-11). Results and deviations are under "Results" at the end of this file.

Goal: Helm can push and pull the HIP §1 artifact to and from any OCI registry, with the HIP's security bounds. Nothing user-visible changes in this phase.

## Files

- `pkg/registry/constants.go` (edit): media type constants.
- `pkg/registry/repository_index.go` (new): normaliser, push, pull.
- `pkg/registry/repository_index_test.go` (new): unit tests plus an `httptest` fake registry.
- `pkg/registry/registry_test.go`, `client_http_test.go`, `client_tls_test.go` (edit): add the push and pull test functions to the existing suites, so they run over plain HTTP, TLS and with auth.
- `pkg/registry/doc.go` (edit): one paragraph naming the index artifact.

## New exported API (all Helm-owned types, no oras types)

```go
// constants.go
const (
    // RepositoryIndexArtifactType is the artifactType of a Helm repository index artifact (HIP-9999).
    RepositoryIndexArtifactType = "application/vnd.cncf.helm.repository.index.v1+yaml"
    // RepositoryIndexLayerMediaType is an uncompressed index.yaml layer (accepted on pull).
    RepositoryIndexLayerMediaType = "application/vnd.cncf.helm.repository.index.v1+yaml"
    // RepositoryIndexGzipLayerMediaType is a gzip-compressed index.yaml layer (written by push).
    RepositoryIndexGzipLayerMediaType = "application/vnd.cncf.helm.repository.index.v1.yaml+gzip"
)

// repository_index.go
func NormalizeRepositoryIndexReference(ref string) (string, error)

type RepositoryIndexPullOption func(*repositoryIndexPullOperation)
func PullRepositoryIndexOptMaxSize(maxSize uint64) RepositoryIndexPullOption // 0 = unlimited
type RepositoryIndexPullResult struct {
    Ref            string // normalised reference that was pulled
    ManifestDigest string
    Data           []byte // decompressed index.yaml bytes
}
func (c *Client) PullRepositoryIndex(ref string, opts ...RepositoryIndexPullOption) (*RepositoryIndexPullResult, error)

type RepositoryIndexPushOption func(*repositoryIndexPushOperation)
func PushRepositoryIndexOptCreationTime(rfc3339 string) RepositoryIndexPushOption
type RepositoryIndexPushResult struct {
    Ref            string
    ManifestDigest string
}
func (c *Client) PushRepositoryIndex(indexData []byte, ref string, opts ...RepositoryIndexPushOption) (*RepositoryIndexPushResult, error)
```

Other phases need `NormalizeRepositoryIndexReference`: phase 6 for URL equality and phase 4 for early validation. The pull default with no max option is 100 MiB, the same value as `repo.MaxIndexGetSize`. It is duplicated here because `pkg/registry` cannot import `pkg/repo/v1`, and the default makes direct SDK callers fail safe.

## Step 1.1: reference normalisation (D3)

### Red

`TestNormalizeRepositoryIndexReference` (table) in `repository_index_test.go`:

| input | want |
|---|---|
| `oci://h.io/team/index` | `h.io/team/index:latest` |
| `h.io/team/index` | `h.io/team/index:latest` |
| `oci://h.io/team/index/` | `h.io/team/index:latest` |
| `oci://localhost:5000/index` | `localhost:5000/index:latest` |
| `oci://h.io/team/index:v2.10` | `h.io/team/index:v2.10` |
| `oci://h.io/team/index@sha256:<64 hex>` | `h.io/team/index@sha256:<64 hex>` |
| `oci://h.io/team/index:v1@sha256:<64 hex>` | `h.io/team/index@sha256:<64 hex>` (digest wins) |
| `oci://h.io` | error (no repository) |
| `oci://h.io/Team/Index` | error (oras rejects upper case) |
| `oci://h.io/team/index:a+b` | error (`+` is not a valid tag character. Chart pushes convert `+` to `_`, but index tags aren't SemVer-derived, so no conversion is done) |
| `oci://h.io/team/index@sha256:abc` | error (bad digest) |
| `https://h.io/x` | error (`not an oci:// reference`) |

The test is red because the function doesn't exist yet.

### Green

1. Trim `oci://`. Reject other schemes (`strings.Contains(ref, "://")` after the trim) and trim a trailing `/`.
2. Parse with `oras registry.ParseReference`. If there's an `@`, split it off first and validate the digest with `ValidateReferenceAsDigest`; drop any `:tag` before the `@`. Otherwise take the tag, or `latest` when there is none.
3. Return `Registry/Repository:tag` or `Registry/Repository@digest`.

`newReference` is deliberately **not** reused: it rewrites `+`, and it drops the digest when a tag is also present. `reference_test.go:48-54` codifies `repository:1.0@sha256:…` becoming `…/repository:1.0`, so a digest pin would be silently ignored.

## Step 1.2: push (D1, D12, D13)

### Red

These are added as suite tests: the `testPushRepositoryIndex(suite)` function, called from the HTTP, TLS and auth suites.

1. Push `testdata/repository-index.yaml` (new fixture: a small valid index) to `<host>/testrepo/index:latest` with `PushRepositoryIndexOptCreationTime("2026-12-09T00:00:00Z")`.
2. Fetch the raw manifest using oras in the test (tests may use oras) and assert:
   - `schemaVersion == 2`
   - `mediaType == application/vnd.oci.image.manifest.v1+json`
   - `artifactType == RepositoryIndexArtifactType`
   - `config` equals `ocispec.DescriptorEmptyJSON` (mediaType, digest `sha256:44136fa3…`, size 2)
   - exactly one layer, whose mediaType is `RepositoryIndexGzipLayerMediaType` and whose annotation `org.opencontainers.image.title` is `index.yaml.gz`
   - manifest annotation `org.opencontainers.image.created` equals the given time
   - gunzip(layer blob) equals the input bytes byte for byte
3. Determinism: push the same bytes with the same created time to `index:again`; the manifest digest must be the same.
4. Push to `…/index@sha256:<hex>`: error `cannot push a repository index to a digest reference`.
5. Push with no tag: the result's `Ref` ends with `:latest`.

Add a scope assertion in `client_scope_test.go`: the token request asks for `repository:testrepo/index:pull,push`.

### Green

```go
func (c *Client) PushRepositoryIndex(data []byte, ref string, options ...RepositoryIndexPushOption) (*RepositoryIndexPushResult, error) {
    op := &repositoryIndexPushOperation{}
    for _, o := range options { o(op) }
    norm, err := NormalizeRepositoryIndexReference(ref)            // step 1.1
    // reject digest refs: strings.Contains(norm, "@")
    gz := gzipDeterministic(data)                                   // gzip.NewWriterLevel(BestCompression); zero header
    store := memory.New()
    layer, _ := oras.PushBytes(ctx, store, RepositoryIndexGzipLayerMediaType, gz)
    layer.Annotations = map[string]string{ocispec.AnnotationTitle: "index.yaml.gz"} // D13
    ann := map[string]string{}
    if op.creationTime != "" { ann[ocispec.AnnotationCreated] = op.creationTime }
    manifest, _ := oras.PackManifest(ctx, store, oras.PackManifestVersion1_1, RepositoryIndexArtifactType,
        oras.PackManifestOptions{Layers: []ocispec.Descriptor{layer}, ManifestAnnotations: ann})
    _ = store.Tag(ctx, manifest, tag)
    repo := remote.NewRepository(norm); repo.PlainHTTP = c.plainHTTP; repo.Client = c.authorizer
    ctx = withScopeHint(ctx, repo, auth.ActionPull, auth.ActionPush)
    desc, err := oras.Copy(ctx, store, tag, repo, tag, oras.DefaultCopyOptions)
    fmt.Fprintf(c.out, "Pushed: %s\nDigest: %s\n", norm, desc.Digest)
    ...
}
```

`PackManifest` with Version1_1 pushes the empty config, sets `mediaType` and `artifactType`, and adds `created` if it's missing. It is in oras-go v2.7.0 (`pack.go:139`, `packManifestV1_1`), so no new dependency is needed.

## Step 1.3: pull (D2, D4, D5)

### Red

Suite tests, in `testPullRepositoryIndex(suite)`:

| case | setup (pushed by the test with oras or `PushRepositoryIndex`) | want |
|---|---|---|
| roundTrip | `PushRepositoryIndex` | `Data` equals the input; `LayerMediaType` is gzip |
| raw | oras manifest, layer `RepositoryIndexLayerMediaType` with raw YAML | ok, the bytes are equal |
| legacy | `oras.PackManifest(PackManifestVersion1_0, RepositoryIndexArtifactType, …)`, so `artifactType` is empty and `config.mediaType` is the index type | ok |
| byDigest | pull `…@<manifest digest>` | ok |
| tagAndDigest | pull `…:wrongtag@<digest>` | ok (D3: the digest wins) |
| chart | pull the chart pushed by `testPush` | error contains `is a Helm chart, not a repository index` |
| plugin | manifest with `artifactType: application/vnd.helm.plugin.v1+json` | error contains `unsupported artifact type` |
| otherArtifactTypeIndexConfig | `artifactType: x/y`, `config.mediaType` is the index type | error (artifactType wins) |
| noLayer | index artifactType with an empty-JSON layer only | error `no repository index layer` |
| twoLayers | two gzip index layers | error `multiple repository index layers` |
| extraLayer | gzip index layer plus an `application/octet-stream` layer | ok (D5) |
| imageIndex | the reference points to an OCI image index | error `expected an OCI image manifest` |

Unit tests in `repository_index_test.go`, against an `httptest` fake registry that serves a hand-written manifest and counts `/blobs/` GETs:

| case | want |
|---|---|
| oversizeDescriptor: layer `size` is 2 GiB, max is 1 MiB | error `exceeds maximum`; **0 blob requests** |
| gzipBomb: max 1 MiB, layer is gzip of 2 MiB of zeros (a few KB) | error `decompressed repository index exceeds maximum` |
| boundary: decompressed size exactly max | ok |
| corruptGzip | error |
| unlimited: `PullRepositoryIndexOptMaxSize(0)` with 2 MiB | ok |

These are red because the functions don't exist yet.

### Green

```go
func (c *Client) PullRepositoryIndex(ref string, options ...RepositoryIndexPullOption) (*RepositoryIndexPullResult, error) {
    op := &repositoryIndexPullOperation{maxSize: defaultRepositoryIndexMaxSize} // 100 MiB
    ...
    norm, err := NormalizeRepositoryIndexReference(ref)
    repo := remote.NewRepository(norm); repo.PlainHTTP/Client as in Push
    ctx = withScopeHint(ctx, repo, auth.ActionPull)
    mdesc, rc, err := repo.FetchReference(ctx, reference) // oras limits manifests to 4 MiB (MaxMetadataBytes)
    if mdesc.MediaType != ocispec.MediaTypeImageManifest { error }
    manifestBytes := content.ReadAll(rc, mdesc)              // verifies digest and size
    json.Unmarshal → ocispec.Manifest
    switch {
    case m.ArtifactType == RepositoryIndexArtifactType:
    case m.ArtifactType == "" && m.Config.MediaType == RepositoryIndexArtifactType:
    case m.Config.MediaType == ConfigMediaType: error "is a Helm chart, not a repository index"
    default: error "unsupported artifact type"
    }
    pick exactly one layer with MediaType in {gzip, raw}                  // D5
    if op.maxSize > 0 && uint64(layer.Size) > op.maxSize { error }        // before fetching
    lrc := repo.Fetch(ctx, layer); blob := content.ReadAll(lrc, layer)    // bounded by layer.Size and verified
    if gzip { data = readAllLimited(gzip.NewReader(blob), op.maxSize) }   // reads max+1, errors if exceeded
    if len(data) == 0 { error "empty repository index" }
}
```

The manifest is classified **before** any layer is fetched, and nothing is copied into a memory store. This is the difference from `PullPlugin`/`PullGeneric`: `PullPlugin` checks the artifact type only after `PullGeneric` has copied every matching layer into memory with no size limit.

## Done when

- [x] Every test above is green on the HTTP, TLS and auth suites.
- [x] `make test` is green, and phase-0 flaky tests are judged as `PLAN.md` says.
- [x] One commit, `feat(registry): push and pull Helm repository index artifacts (HIP-9999)`, signed off.
- [x] `TestExportedAPIDoesNotExposeOrasTypes` is green with `legacyOrasAPI` unchanged.
- [x] `make test-style` is green. `dupl`, with a threshold of 400, may flag repeated suite bodies; share helpers if it does.

## Results (2026-12-11)

### Outcome

- Code commit `b894dce02`, `feat(registry): push and pull Helm repository index artifacts (HIP-9999)`, signed off. It changes 9 files, all under `pkg/registry/`.
- The `crit` review of the uncommitted changes asked 7 questions, in 2 rounds. All were answered in Crit and the review was approved before the commit.
- No command uses the new functions yet, so nothing user-visible changed.

### What was implemented

- `repository_index.go` (new): `NormalizeRepositoryIndexReference`, `Client.PushRepositoryIndex`, `Client.PullRepositoryIndex`, and their option and result types, as the "New exported API" section lists.
- `constants.go`: the three media type constants. `doc.go`: a paragraph on the artifact.
- `repository_index_test.go` (new): the reference table, and a fake registry (`httptest`) that serves hand-written manifests and counts blob downloads.
- `registry_test.go`, `client_http_test.go`, `client_tls_test.go`: `testPushRepositoryIndex` and `testPullRepositoryIndex`, run by the HTTP and TLS suites (`Test_6_...`, `Test_7_...`).
- `client_scope_test.go`: push and pull scope assertions for `repository:testrepo/index`.
- `testdata/repository-index.yaml` (new): a small valid index.
- The result types have only the fields with a consumer: `Ref` and `ManifestDigest` for a push, and also `Data` for a pull. `LayerDigest`, `LayerSize` and `LayerMediaType`, which the "New exported API" section listed at first, are left out because no later phase uses them. Fields can be added later without breaking callers; they cannot be removed.

### Gates, on the final code

- `make format`: green, no change.
- `make test-style`: 0 issues.
- `make test`: fully green once. Repeated after a change to comments only, it failed on `TestUpgradeRelease_Success` alone, with the symptom recorded for it in `plan/baseline.md`, so it counts as green under the rule of `PLAN.md`, phase 0, step 3.
- `make tidy`: no change to `go.mod` or `go.sum`. `TestExportedAPIDoesNotExposeOrasTypes` passes with `legacyOrasAPI` unchanged.
- Deliberately breaking the pre-download size check, the artifact-type check, the `latest` default or the scheme check turns tests red. Breaking the bounded decompression read does not: the size check after reading gives the same error, and only peak memory differs.

### Differences from the steps above, and findings

- The file says oras limits a fetched manifest to 4 MiB. It does not on `FetchReference`, so `PullRepositoryIndex` enforces `repositoryIndexMaxManifestSize` (4 MiB) itself. A test covers it.
- The option's parameter is `maxSize`, not `max`, which the linter rejects as a builtin name.
- In the suites, the image-index case pulls from the fake registry through a separate plain-HTTP client, because that registry does not use TLS.
- A reference with a URL scheme and one slash, such as `https:/h.io/x` or `file:/team/index`, is rejected, where step 1.1 only rejects schemes followed by two slashes. oras accepted those with `https:` as the registry. The check uses `net.SplitHostPort`: a registry with a colon and no port is never valid.
- An index pushed without a creation time gets the current time, set by Helm as the chart push does, and not by oras.

### Review

The 7 questions of the review, and what each led to:

- why `pkg/repo/v1` cannot be imported: it would be an import cycle, since `pkg/repo/v1` imports `pkg/registry` through `pkg/getter`. The comment now says so;
- why `newReference` is not reused: it drops a digest when a tag is present, converts `+` to `_` in tags, and does not default the tag to `latest`. Nothing changed;
- why no URL parser: `url.Parse` reads the valid reference `localhost:5000/index` as scheme `localhost`. The question led to the scheme check above;
- why an operation struct and variadic options: they follow `Push` and `Pull` in this package, and allow new settings without a change of signature. Nothing changed;
- which fields the results need, and whether `PushResult` could be reused: only the fields with a consumer are kept, and `PushResult` is shaped for charts;
- what happens without a creation time: the manifest gets the current time, as for a chart.
