/*
Copyright The Helm Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package registry

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"strings"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
)

const (
	// defaultRepositoryIndexMaxSize is the limit that PullRepositoryIndex
	// applies to the size of a repository index when no other limit is given:
	// 100 MiB, the same value as the limit on an index.yaml downloaded over
	// HTTP. It is repeated here because importing that limit would create an
	// import cycle: pkg/repo/v1 imports this package through pkg/getter.
	defaultRepositoryIndexMaxSize uint64 = 100 * 1024 * 1024

	// repositoryIndexMaxManifestSize is the limit on the size of the manifest
	// of a repository index artifact. A manifest holds descriptors only, so
	// a legitimate one is far smaller.
	repositoryIndexMaxManifestSize int64 = 4 * 1024 * 1024

	// repositoryIndexLayerTitle is the title annotation of the index.yaml.gz
	// layer of a pushed repository index (HIP-9999, section 1).
	repositoryIndexLayerTitle = "index.yaml.gz"
)

// repositoryIndexReference is an OCI reference to a repository index artifact,
// as normalized by parseRepositoryIndexReference.
type repositoryIndexReference struct {
	registry   string
	repository string
	// tag is the tag. It is empty when digest is set.
	tag string
	// digest is the digest, without the tag that may have accompanied it
	digest string
}

// String returns the reference in normalized form.
func (r repositoryIndexReference) String() string {
	if r.digest != "" {
		return r.name() + "@" + r.digest
	}
	return r.name() + ":" + r.tag
}

// name returns the registry and repository of the reference.
func (r repositoryIndexReference) name() string {
	return r.registry + "/" + r.repository
}

// reference returns the tag or the digest of the reference.
func (r repositoryIndexReference) reference() string {
	if r.digest != "" {
		return r.digest
	}
	return r.tag
}

// NormalizeRepositoryIndexReference normalizes an OCI reference to a
// repository index artifact (HIP-9999, section 2) and returns it in the form
// registry/repository:tag or registry/repository@digest.
//
//   - The oci:// prefix is optional. Any other URL scheme is rejected.
//   - A trailing slash is ignored.
//   - With neither a tag nor a digest, the tag is latest.
//   - With both, the digest wins and the tag is ignored.
//   - Any valid OCI tag is accepted as is: a plus sign is not converted to an
//     underscore, because an index tag is not derived from a chart version.
func NormalizeRepositoryIndexReference(ref string) (string, error) {
	parsed, err := parseRepositoryIndexReference(ref)
	if err != nil {
		return "", err
	}
	return parsed.String(), nil
}

func parseRepositoryIndexReference(ref string) (repositoryIndexReference, error) {
	raw := strings.TrimPrefix(ref, OCIScheme+"://")
	if strings.Contains(raw, "://") {
		return repositoryIndexReference{}, fmt.Errorf("invalid repository index reference %q: not an %s:// reference", ref, OCIScheme)
	}
	raw = strings.TrimRight(raw, "/")

	// ParseReference validates the registry and the repository, and the tag
	// or the digest. When both a tag and a digest are given, it drops the tag
	// without validating it, which is what the digest-wins rule wants.
	parsed, err := registry.ParseReference(raw)
	if err != nil {
		return repositoryIndexReference{}, fmt.Errorf("invalid repository index reference %q: %w", ref, err)
	}
	// A URL scheme followed by one slash, as in "https:/h.io/x" or
	// "file:/tmp/index", parses with the scheme as the registry. A registry
	// with a colon but no port is never valid, so both are rejected here.
	if _, port, err := net.SplitHostPort(parsed.Registry); err == nil && port == "" {
		return repositoryIndexReference{}, fmt.Errorf("invalid repository index reference %q: not an %s:// reference", ref, OCIScheme)
	}

	result := repositoryIndexReference{
		registry:   parsed.Registry,
		repository: parsed.Repository,
	}
	if strings.Contains(raw, "@") {
		result.digest = parsed.Reference
		return result, nil
	}
	result.tag = parsed.ReferenceOrDefault()
	return result, nil
}

type (
	// RepositoryIndexPushOption allows specifying various settings on a
	// repository index push.
	RepositoryIndexPushOption func(*repositoryIndexPushOperation)

	repositoryIndexPushOperation struct {
		creationTime string
	}
)

// PushRepositoryIndexOptCreationTime returns a function that sets the creation
// time written to the org.opencontainers.image.created annotation of the
// manifest. rfc3339 must be an RFC 3339 time stamp. Without it, the registry
// client uses the current time, so the same index pushed twice gets two
// different manifest digests.
func PushRepositoryIndexOptCreationTime(rfc3339 string) RepositoryIndexPushOption {
	return func(operation *repositoryIndexPushOperation) {
		operation.creationTime = rfc3339
	}
}

// RepositoryIndexPushResult is the result returned upon a successful
// repository index push.
type RepositoryIndexPushResult struct {
	// Ref is the normalized reference that was pushed.
	Ref string
	// ManifestDigest is the digest of the manifest.
	ManifestDigest string
}

// PushRepositoryIndex uploads indexData, the bytes of a chart repository's
// index.yaml, to a registry as a repository index artifact (HIP-9999,
// section 1): an OCI image manifest with an empty config and a single,
// gzip-compressed layer. ref names the artifact, for example
// oci://registry.example.com/team/index:latest; see
// NormalizeRepositoryIndexReference. A digest reference is rejected, since a
// digest is fixed by the content.
func (c *Client) PushRepositoryIndex(indexData []byte, ref string, options ...RepositoryIndexPushOption) (*RepositoryIndexPushResult, error) {
	operation := &repositoryIndexPushOperation{}
	for _, option := range options {
		option(operation)
	}

	parsed, err := parseRepositoryIndexReference(ref)
	if err != nil {
		return nil, err
	}
	if parsed.digest != "" {
		return nil, fmt.Errorf("cannot push a repository index to a digest reference: %s", parsed)
	}

	ctx := context.Background()
	store := memory.New()

	// The same index must give the same layer, and so the same manifest
	// digest, every time it is pushed.
	compressed, err := gzipDeterministic(indexData)
	if err != nil {
		return nil, fmt.Errorf("compressing repository index: %w", err)
	}
	layer, err := oras.PushBytes(ctx, store, RepositoryIndexGzipLayerMediaType, compressed)
	if err != nil {
		return nil, fmt.Errorf("staging repository index layer: %w", err)
	}
	layer.Annotations = map[string]string{ocispec.AnnotationTitle: repositoryIndexLayerTitle}

	// Like a chart push, an index pushed without a creation time gets the
	// current time.
	creationTime := operation.creationTime
	if creationTime == "" {
		creationTime = time.Now().UTC().Format(time.RFC3339)
	}
	annotations := map[string]string{ocispec.AnnotationCreated: creationTime}
	manifest, err := oras.PackManifest(ctx, store, oras.PackManifestVersion1_1, RepositoryIndexArtifactType,
		oras.PackManifestOptions{
			Layers:              []ocispec.Descriptor{layer},
			ManifestAnnotations: annotations,
		})
	if err != nil {
		return nil, fmt.Errorf("packing repository index manifest: %w", err)
	}
	if err := store.Tag(ctx, manifest, parsed.tag); err != nil {
		return nil, fmt.Errorf("tagging repository index manifest: %w", err)
	}

	repository, err := c.repositoryIndexRepository(parsed)
	if err != nil {
		return nil, err
	}
	ctx = withScopeHint(ctx, repository, auth.ActionPull, auth.ActionPush)
	desc, err := oras.Copy(ctx, store, parsed.tag, repository, parsed.tag, oras.DefaultCopyOptions)
	if err != nil {
		return nil, fmt.Errorf("pushing repository index %s: %w", parsed, err)
	}

	_, _ = fmt.Fprintf(c.out, "Pushed: %s\n", parsed)
	_, _ = fmt.Fprintf(c.out, "Digest: %s\n", desc.Digest)

	return &RepositoryIndexPushResult{
		Ref:            parsed.String(),
		ManifestDigest: desc.Digest.String(),
	}, nil
}

type (
	// RepositoryIndexPullOption allows specifying various settings on a
	// repository index pull.
	RepositoryIndexPullOption func(*repositoryIndexPullOperation)

	repositoryIndexPullOperation struct {
		maxSize uint64
	}
)

// PullRepositoryIndexOptMaxSize returns a function that sets the limit on the
// size in bytes of the repository index that is pulled, compressed and
// decompressed. A layer above the limit is not downloaded. maxSize 0 means
// no limit. Without this option, the limit is 100 MiB.
func PullRepositoryIndexOptMaxSize(maxSize uint64) RepositoryIndexPullOption {
	return func(operation *repositoryIndexPullOperation) {
		operation.maxSize = maxSize
	}
}

// RepositoryIndexPullResult is the result returned upon a successful
// repository index pull.
type RepositoryIndexPullResult struct {
	// Ref is the normalized reference that was pulled.
	Ref string
	// ManifestDigest is the digest of the manifest.
	ManifestDigest string
	// Data is the decompressed index.yaml.
	Data []byte
}

// PullRepositoryIndex downloads a repository index artifact (HIP-9999,
// section 1) from a registry and returns its decompressed index.yaml. ref
// names the artifact; see NormalizeRepositoryIndexReference.
//
// The manifest is checked to be a repository index artifact (either by
// artifactType, or by config.mediaType when artifactType is empty for
// pre-OCI-1.1 compatibility) before any layer is downloaded. Then one
// index.yaml layer is downloaded, within the size limit, and its content is
// verified against its digest. Layers of other media types are ignored. A
// manifest with no index.yaml layer, or more than one, is an error, as is a
// manifest that is not an OCI image manifest.
func (c *Client) PullRepositoryIndex(ref string, options ...RepositoryIndexPullOption) (*RepositoryIndexPullResult, error) {
	operation := &repositoryIndexPullOperation{maxSize: defaultRepositoryIndexMaxSize}
	for _, option := range options {
		option(operation)
	}

	parsed, err := parseRepositoryIndexReference(ref)
	if err != nil {
		return nil, err
	}

	repository, err := c.repositoryIndexRepository(parsed)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	ctx = withScopeHint(ctx, repository, auth.ActionPull)

	manifestDesc, manifestReader, err := repository.FetchReference(ctx, parsed.reference())
	if err != nil {
		return nil, fmt.Errorf("fetching repository index manifest %s: %w", parsed, err)
	}
	defer manifestReader.Close()

	if manifestDesc.MediaType != ocispec.MediaTypeImageManifest {
		return nil, fmt.Errorf("%s: expected an OCI image manifest, got %s", parsed, manifestDesc.MediaType)
	}
	if manifestDesc.Size > repositoryIndexMaxManifestSize {
		return nil, fmt.Errorf("%s: repository index manifest of %d bytes exceeds maximum size %d",
			parsed, manifestDesc.Size, repositoryIndexMaxManifestSize)
	}
	// ReadAll verifies the manifest against the size and the digest of the
	// descriptor, and reads no more than that size.
	manifestData, err := content.ReadAll(manifestReader, manifestDesc)
	if err != nil {
		return nil, fmt.Errorf("reading repository index manifest %s: %w", parsed, err)
	}

	var manifest ocispec.Manifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return nil, fmt.Errorf("%s: parsing repository index manifest: %w", parsed, err)
	}
	if err := classifyRepositoryIndexManifest(parsed, &manifest); err != nil {
		return nil, err
	}

	layer, err := repositoryIndexLayer(parsed, &manifest)
	if err != nil {
		return nil, err
	}
	if operation.maxSize > 0 && (layer.Size < 0 || uint64(layer.Size) > operation.maxSize) {
		return nil, fmt.Errorf("%s: repository index layer size %d exceeds maximum size %d",
			parsed, layer.Size, operation.maxSize)
	}

	layerReader, err := repository.Fetch(ctx, layer)
	if err != nil {
		return nil, fmt.Errorf("fetching repository index layer %s: %w", layer.Digest, err)
	}
	defer layerReader.Close()
	layerData, err := content.ReadAll(layerReader, layer)
	if err != nil {
		return nil, fmt.Errorf("reading repository index layer %s: %w", layer.Digest, err)
	}

	var data []byte
	switch layer.MediaType {
	case RepositoryIndexGzipLayerMediaType:
		data, err = decompressRepositoryIndex(layerData, operation.maxSize)
		if err != nil {
			return nil, err
		}
	case RepositoryIndexLayerMediaType:
		data = layerData
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%s: empty repository index", parsed)
	}

	_, _ = fmt.Fprintf(c.out, "Pulled: %s\n", parsed)
	_, _ = fmt.Fprintf(c.out, "Digest: %s\n", manifestDesc.Digest)

	return &RepositoryIndexPullResult{
		Ref:            parsed.String(),
		ManifestDigest: manifestDesc.Digest.String(),
		Data:           data,
	}, nil
}

// repositoryIndexRepository returns a new remote repository instance corresponding
// to an index reference, configured like the repositories chart operations use.
func (c *Client) repositoryIndexRepository(ref repositoryIndexReference) (*remote.Repository, error) {
	repo, err := remote.NewRepository(ref.name())
	if err != nil {
		return nil, fmt.Errorf("invalid repository index reference %q: %w", ref, err)
	}
	repo.PlainHTTP = c.plainHTTP
	repo.Client = c.authorizer
	return repo, nil
}

// classifyRepositoryIndexManifest returns an error unless manifest is a
// repository index artifact. A chart is named as such, because pulling a chart
// where an index is expected is a likely mistake.
func classifyRepositoryIndexManifest(parsed repositoryIndexReference, manifest *ocispec.Manifest) error {
	switch {
	case manifest.ArtifactType == RepositoryIndexArtifactType:
		return nil
	case manifest.ArtifactType == "" && manifest.Config.MediaType == RepositoryIndexArtifactType:
		// Tooling that predates OCI 1.1 leaves artifactType out and puts the
		// artifact type in the config media type.
		return nil
	case manifest.Config.MediaType == ConfigMediaType:
		return fmt.Errorf("%s is a Helm chart, not a repository index", parsed)
	default:
		return fmt.Errorf("%s: unsupported artifact type %q", parsed, manifest.ArtifactType)
	}
}

// repositoryIndexLayer returns the one index.yaml layer of a repository index
// manifest. Layers of any other media type are ignored.
func repositoryIndexLayer(parsed repositoryIndexReference, manifest *ocispec.Manifest) (ocispec.Descriptor, error) {
	var layers []ocispec.Descriptor
	for _, layer := range manifest.Layers {
		if layer.MediaType == RepositoryIndexGzipLayerMediaType || layer.MediaType == RepositoryIndexLayerMediaType {
			layers = append(layers, layer)
		}
	}
	switch len(layers) {
	case 0:
		return ocispec.Descriptor{}, fmt.Errorf("%s: no repository index layer", parsed)
	case 1:
		return layers[0], nil
	default:
		return ocispec.Descriptor{}, fmt.Errorf("%s: multiple repository index layers", parsed)
	}
}

// gzipDeterministic compresses data with gzip so that the same input always
// gives the same output: the header carries no file name and no time.
func gzipDeterministic(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	writer, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(data); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// decompressRepositoryIndex gunzips data. It fails when the result is larger
// than limit bytes instead of returning a truncated index. limit 0 means no
// limit.
func decompressRepositoryIndex(data []byte, limit uint64) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decompressing repository index layer: %w", err)
	}
	decompressed, err := readAllLimited(reader, limit)
	if err != nil {
		return nil, fmt.Errorf("decompressing repository index layer: %w", err)
	}
	if limit > 0 && uint64(len(decompressed)) > limit {
		return nil, fmt.Errorf("decompressed repository index exceeds maximum size %d", limit)
	}
	return decompressed, nil
}

// readAllLimited reads at most limit+1 bytes, so that the caller can tell
// that the content is over the limit without holding all of it. limit 0
// means no limit.
func readAllLimited(reader io.Reader, limit uint64) ([]byte, error) {
	if limit == 0 || limit >= math.MaxInt64 {
		return io.ReadAll(reader)
	}
	return io.ReadAll(io.LimitReader(reader, int64(limit)+1))
}
