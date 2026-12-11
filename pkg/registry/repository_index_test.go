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
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2/content"
)

var testRepositoryIndexDigest = "sha256:" + strings.Repeat("ab", 32)

func TestNormalizeRepositoryIndexReference(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		ref     string
		want    string
		wantErr string
	}{
		{
			name: "tag defaults to latest",
			ref:  "oci://h.io/team/index",
			want: "h.io/team/index:latest",
		},
		{
			name: "without scheme",
			ref:  "h.io/team/index",
			want: "h.io/team/index:latest",
		},
		{
			name: "trailing slash",
			ref:  "oci://h.io/team/index/",
			want: "h.io/team/index:latest",
		},
		{
			name: "registry with port",
			ref:  "oci://localhost:5000/index",
			want: "localhost:5000/index:latest",
		},
		{
			name: "explicit tag",
			ref:  "oci://h.io/team/index:v2.10",
			want: "h.io/team/index:v2.10",
		},
		{
			name: "digest",
			ref:  "oci://h.io/team/index@" + testRepositoryIndexDigest,
			want: "h.io/team/index@" + testRepositoryIndexDigest,
		},
		{
			name: "digest wins over tag",
			ref:  "oci://h.io/team/index:v1@" + testRepositoryIndexDigest,
			want: "h.io/team/index@" + testRepositoryIndexDigest,
		},
		{
			name:    "empty",
			ref:     "",
			wantErr: "invalid repository index reference",
		},
		{
			name:    "no repository",
			ref:     "oci://h.io",
			wantErr: "invalid repository index reference",
		},
		{
			name:    "upper case repository",
			ref:     "oci://h.io/Team/Index",
			wantErr: "invalid repository",
		},
		{
			name:    "plus in tag",
			ref:     "oci://h.io/team/index:a+b",
			wantErr: "invalid tag",
		},
		{
			name:    "bad digest",
			ref:     "oci://h.io/team/index@sha256:abc",
			wantErr: "invalid digest",
		},
		{
			name:    "other scheme",
			ref:     "https://h.io/x",
			wantErr: "not an oci:// reference",
		},
		{
			name:    "repeated scheme",
			ref:     "oci://oci://h.io/x",
			wantErr: "not an oci:// reference",
		},
		{
			name:    "other scheme with one slash",
			ref:     "https:/h.io/x",
			wantErr: "not an oci:// reference",
		},
		{
			name:    "file scheme",
			ref:     "file:/team/index",
			wantErr: "not an oci:// reference",
		},
		{
			name:    "registry with an empty port",
			ref:     "oci://h.io:/team/index",
			wantErr: "not an oci:// reference",
		},
		{
			name: "IPv6 registry with a port",
			ref:  "oci://[::1]:5000/index",
			want: "[::1]:5000/index:latest",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := NormalizeRepositoryIndexReference(tt.ref)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// testLayer is a layer of a manifest built by buildTestManifest.
type testLayer struct {
	mediaType string
	data      []byte
	// size is the size declared in the layer descriptor when above zero;
	// otherwise the descriptor carries the size of data
	size int64
	// served overrides the bytes the registry returns for the layer; nil
	// means data
	served []byte
}

// testManifest describes a manifest built by buildTestManifest. Its config is
// always the empty JSON blob.
type testManifest struct {
	// mediaType is the media type of the manifest response; empty means an
	// OCI image manifest
	mediaType       string
	artifactType    string
	configMediaType string
	annotations     map[string]string
	layers          []testLayer
	// raw replaces the marshalled manifest when set, to serve a manifest
	// that cannot be expressed by testManifest
	raw []byte
}

func buildTestManifest(t *testing.T, spec testManifest) (manifest []byte, blobs map[string][]byte) {
	t.Helper()

	emptyJSON := []byte("{}")
	config := content.NewDescriptorFromBytes(spec.configMediaType, emptyJSON)
	blobs = map[string][]byte{config.Digest.String(): emptyJSON}

	var layers []ocispec.Descriptor
	for _, layer := range spec.layers {
		descriptor := content.NewDescriptorFromBytes(layer.mediaType, layer.data)
		if layer.size > 0 {
			descriptor.Size = layer.size
		}
		layers = append(layers, descriptor)
		served := layer.served
		if served == nil {
			served = layer.data
		}
		blobs[descriptor.Digest.String()] = served
	}

	manifest, err := json.Marshal(ocispec.Manifest{
		SchemaVersion: 2,
		MediaType:     spec.mediaType,
		ArtifactType:  spec.artifactType,
		Config:        config,
		Layers:        layers,
		Annotations:   spec.annotations,
	})
	require.NoError(t, err, "no error marshalling the test manifest")

	if spec.raw != nil {
		manifest = spec.raw
	}
	return manifest, blobs
}

// fakeIndexRegistry is a minimal OCI registry. It serves one manifest under
// every reference and the blobs the manifest refers to, and counts blob
// downloads.
type fakeIndexRegistry struct {
	host              string
	manifestMediaType string
	manifest          []byte
	blobs             map[string][]byte
	blobGets          atomic.Int64
}

func newFakeIndexRegistry(t *testing.T, manifestMediaType string, manifest []byte, blobs map[string][]byte) *fakeIndexRegistry {
	t.Helper()

	reg := &fakeIndexRegistry{
		manifestMediaType: manifestMediaType,
		manifest:          manifest,
		blobs:             blobs,
	}
	server := httptest.NewServer(http.HandlerFunc(reg.serve))
	t.Cleanup(server.Close)
	reg.host = strings.TrimPrefix(server.URL, "http://")
	return reg
}

func (r *fakeIndexRegistry) serve(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	path := strings.TrimPrefix(req.URL.Path, "/v2/")
	if _, _, found := strings.Cut(path, "/manifests/"); found {
		serveOCIContent(w, req, r.manifestMediaType, digestOf(r.manifest), r.manifest)
		return
	}
	_, digest, found := strings.Cut(path, "/blobs/")
	if !found {
		writeOCIError(w, http.StatusNotFound, "NAME_UNKNOWN", "unknown repository")
		return
	}
	blob, found := r.blobs[digest]
	if !found {
		writeOCIError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to registry")
		return
	}
	if req.Method == http.MethodGet {
		r.blobGets.Add(1)
	}
	serveOCIContent(w, req, "application/octet-stream", digest, blob)
}

// serveOCIContent writes body the way a registry serves stored content: with
// its media type, the digest the client asked for and its length.
func serveOCIContent(w http.ResponseWriter, req *http.Request, contentType, contentDigest string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Docker-Content-Digest", contentDigest)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if req.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

// ociErrorBody is the error body format of the distribution specification.
type ociErrorBody struct {
	Errors []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

// writeOCIError writes an error response in the format of the distribution
// specification.
func writeOCIError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ociErrorBody{Errors: []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{{Code: code, Message: message}}})
}

func digestOf(data []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}

func newPlainHTTPTestClient(t *testing.T) *Client {
	t.Helper()

	client, err := NewClient(
		ClientOptPlainHTTP(),
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), CredentialsFileBasename)),
	)
	require.NoError(t, err, "no error creating the registry client")
	return client
}

func gzipTestBytes(t *testing.T, data []byte) []byte {
	t.Helper()

	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	_, err := writer.Write(data)
	require.NoError(t, err, "no error compressing the test data")
	require.NoError(t, writer.Close(), "no error closing the gzip writer")
	return buf.Bytes()
}

// TestPullRepositoryIndexLimits covers the size and integrity bounds of a
// repository index pull against a registry that serves hand-written manifests.
func TestPullRepositoryIndexLimits(t *testing.T) {
	t.Parallel()

	const mib = 1 << 20
	gzipIndex := func(t *testing.T, data []byte) testLayer {
		t.Helper()

		return testLayer{mediaType: RepositoryIndexGzipLayerMediaType, data: gzipTestBytes(t, data)}
	}
	indexManifest := func(layers ...testLayer) testManifest {
		return testManifest{
			artifactType:    RepositoryIndexArtifactType,
			configMediaType: ocispec.MediaTypeEmptyJSON,
			layers:          layers,
		}
	}

	tests := []struct {
		name string
		// maxSize is the limit passed to the pull; 0 means unlimited
		maxSize      uint64
		manifest     testManifest
		wantErr      string
		wantErrIs    error
		wantBlobGets int64
		wantDataSize int
	}{
		{
			name:         "decompressed size equal to the limit",
			maxSize:      mib,
			manifest:     indexManifest(gzipIndex(t, bytes.Repeat([]byte("#"), mib))),
			wantBlobGets: 1,
			wantDataSize: mib,
		},
		{
			name:         "oversize layer descriptor is rejected before the download",
			maxSize:      mib,
			manifest:     indexManifest(testLayer{mediaType: RepositoryIndexGzipLayerMediaType, data: gzipTestBytes(t, bytes.Repeat([]byte("#"), 2*mib)), size: 2 << 30}),
			wantErr:      "exceeds maximum size",
			wantBlobGets: 0,
		},
		{
			name:         "oversize raw layer descriptor is rejected before the download",
			maxSize:      mib,
			manifest:     indexManifest(testLayer{mediaType: RepositoryIndexLayerMediaType, data: bytes.Repeat([]byte("#"), mib), size: 2 << 30}),
			wantErr:      "exceeds maximum size",
			wantBlobGets: 0,
		},
		{
			name:         "gzip bomb is stopped at the limit",
			maxSize:      mib,
			manifest:     indexManifest(gzipIndex(t, make([]byte, 2*mib))),
			wantErr:      "decompressed repository index exceeds maximum",
			wantBlobGets: 1,
		},
		{
			name:         "corrupt gzip layer",
			manifest:     indexManifest(testLayer{mediaType: RepositoryIndexGzipLayerMediaType, data: gzipTestBytes(t, []byte("entries: []\n"))[:8]}),
			wantErr:      "decompressing repository index layer",
			wantBlobGets: 1,
		},
		{
			name:         "no limit",
			maxSize:      0,
			manifest:     indexManifest(gzipIndex(t, make([]byte, 2*mib))),
			wantBlobGets: 1,
			wantDataSize: 2 * mib,
		},
		{
			name:         "uncompressed layer",
			manifest:     indexManifest(testLayer{mediaType: RepositoryIndexLayerMediaType, data: []byte("entries: []\n")}),
			wantBlobGets: 1,
			wantDataSize: len("entries: []\n"),
		},
		{
			name:         "empty index",
			manifest:     indexManifest(gzipIndex(t, nil)),
			wantErr:      "empty repository index",
			wantBlobGets: 1,
		},
		{
			// The served bytes have the length of the layer, so only the
			// digest check can catch the difference.
			name: "layer that does not match its digest",
			manifest: indexManifest(testLayer{
				mediaType: RepositoryIndexLayerMediaType,
				data:      []byte("entries: []\n"),
				served:    []byte("tamperedxxx\n"),
			}),
			wantErrIs:    content.ErrMismatchedDigest,
			wantBlobGets: 1,
		},
		{
			name:         "oversize manifest is rejected before any download",
			manifest:     testManifest{artifactType: RepositoryIndexArtifactType, configMediaType: ocispec.MediaTypeEmptyJSON, annotations: map[string]string{"pad": strings.Repeat("x", 5*mib)}},
			wantErr:      "exceeds maximum size",
			wantBlobGets: 0,
		},
		{
			name:         "image index",
			manifest:     testManifest{mediaType: ocispec.MediaTypeImageIndex, artifactType: RepositoryIndexArtifactType, configMediaType: ocispec.MediaTypeEmptyJSON},
			wantErr:      "expected an OCI image manifest",
			wantBlobGets: 0,
		},
		{
			name:         "malformed manifest",
			manifest:     testManifest{raw: []byte("{")},
			wantErr:      "parsing repository index manifest",
			wantBlobGets: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			manifest, blobs := buildTestManifest(t, tt.manifest)
			mediaType := tt.manifest.mediaType
			if mediaType == "" {
				mediaType = ocispec.MediaTypeImageManifest
			}
			reg := newFakeIndexRegistry(t, mediaType, manifest, blobs)
			client := newPlainHTTPTestClient(t)

			result, err := client.PullRepositoryIndex("oci://"+reg.host+"/team/index", PullRepositoryIndexOptMaxSize(tt.maxSize))
			if tt.wantErr != "" || tt.wantErrIs != nil {
				require.Error(t, err)
				if tt.wantErr != "" {
					require.ErrorContains(t, err, tt.wantErr)
				}
				if tt.wantErrIs != nil {
					require.ErrorIs(t, err, tt.wantErrIs)
				}
				assert.Nil(t, result)
			} else {
				require.NoError(t, err)
				require.NotNil(t, result)
				assert.Len(t, result.Data, tt.wantDataSize)
				assert.Equal(t, reg.host+"/team/index:latest", result.Ref)
			}
			assert.Equal(t, tt.wantBlobGets, reg.blobGets.Load(), "blob downloads")
		})
	}
}
