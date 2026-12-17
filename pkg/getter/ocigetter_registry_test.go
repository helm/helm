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

package getter_test

import (
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/getter"
	"helm.sh/helm/v4/pkg/registry"
	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

const testIndex = `apiVersion: v1
entries:
  examplechart:
    - name: examplechart
      version: 0.1.0
`

// The getter reads a repository index artifact like any other OCI artifact:
// as the bytes of its index.yaml layer, within the size limit it is given.
func TestOCIGetter_RepositoryIndex(t *testing.T) {
	indexData, err := os.ReadFile(filepath.Join("..", "registry", "testdata", "repository-index.yaml"))
	require.NoError(t, err, "no error reading the index fixture")

	dir := t.TempDir()
	copyFile(t,
		filepath.Join("..", "..", "pkg", "cmd", "testdata", "testcharts", "oci-dependent-chart-0.1.0.tgz"),
		filepath.Join(dir, "oci-dependent-chart-0.1.0.tgz"))
	srv, err := repotest.NewOCIServer(t, dir)
	require.NoError(t, err, "no error starting the test registry")
	srv.Run(t)
	ref := srv.RegistryURL + "/u/ocitestuser/index"
	_, err = srv.Client.PushRepositoryIndex(indexData, ref)
	require.NoError(t, err, "no error pushing the index")

	for _, tt := range []struct {
		name     string
		maxSize  uint64
		wantErr  string
		wantData string
	}{
		{name: "within the limit", maxSize: uint64(len(indexData)), wantData: string(indexData)},
		{name: "no limit", maxSize: 0, wantData: string(indexData)},
		{name: "below the index size", maxSize: 16, wantErr: "exceeds maximum"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g, err := getter.NewOCIGetter(getter.WithRegistryClient(srv.Client))
			require.NoError(t, err)

			buf, err := g.Get("oci://"+ref,
				getter.WithArtifactType("repository-index"),
				getter.WithMaxResponseBodySize(tt.maxSize),
			)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err, "no error pulling the repository index")
			data, err := io.ReadAll(buf)
			require.NoError(t, err)
			assert.Equal(t, tt.wantData, string(data))
		})
	}
}

// Ad-hoc credentials are used only for an oci:// repository, and then only
// for its registry, unless pass-credentials-all is set.
func TestOCIGetter_AdHocCredentials(t *testing.T) {
	ociTeam := func(host string) string { return "oci://" + host + "/team" }
	httpsHost := func(host string) string { return "https://" + host }

	for _, tt := range []struct {
		name     string
		repoURL  func(host string) string // the repository URL; nil for none
		passAll  bool
		artifact string // pulled from the registry "a", or from "b", another one
		target   string
		wantAuth bool // the registry is offered the credentials
	}{
		{
			name:     "scoped to the repository's host: index",
			repoURL:  ociTeam,
			artifact: "index",
			target:   "a",
			wantAuth: true,
		},
		{
			name:     "scoped to the repository's host: chart on another host",
			repoURL:  ociTeam,
			artifact: "chart",
			target:   "b",
		},
		{
			name:     "pass-credentials-all: chart on another host",
			repoURL:  ociTeam,
			passAll:  true,
			artifact: "chart",
			target:   "b",
			wantAuth: true,
		},
		{
			name:     "an HTTP repository keeps today's behavior",
			repoURL:  httpsHost,
			artifact: "chart",
			target:   "a",
		},
		{
			name:     "no repository URL keeps today's behavior",
			artifact: "chart",
			target:   "a",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := newFakeRegistry(t, false, true)
			b := newFakeRegistry(t, false, true)
			for _, r := range []*fakeRegistry{a, b} {
				r.addIndex(t, "team/index", []byte(testIndex))
				r.addChart(t, "team/chart", "1.0.0")
			}

			opts := []getter.Option{
				getter.WithBasicAuth("user", "pass"),
				getter.WithPassCredentialsAll(tt.passAll),
				getter.WithPlainHTTP(true),
			}
			if tt.repoURL != nil {
				opts = append(opts, getter.WithURL(tt.repoURL(a.host)))
			}
			g, err := getter.NewOCIGetter(opts...)
			require.NoError(t, err)

			target := map[string]*fakeRegistry{"a": a, "b": b}[tt.target]
			ref, path := "oci://"+target.host+"/team/"+tt.artifact, "/v2/team/"+tt.artifact+"/manifests/latest"
			if tt.artifact == "chart" {
				ref, path = ref+":1.0.0", "/v2/team/chart/manifests/1.0.0"
			}
			_, err = g.Get(ref, getter.WithArtifactType(artifactType(tt.artifact)))

			var wantAuth string
			if tt.wantAuth {
				wantAuth = basicAuthFor("user", "pass")
			}
			assert.Equal(t, wantAuth, target.authorization(path), "the credentials the registry was offered")
			if tt.wantAuth {
				require.NoError(t, err, "no error pulling with the credentials")
			} else {
				require.Error(t, err, "a pull without credentials from a registry that needs them")
			}
		})
	}
}

func artifactType(artifact string) string {
	if artifact == "index" {
		return "repository-index"
	}
	return ""
}

// --registry-config is honored by the registry client the getter builds.
func TestOCIGetter_UsesRegistryConfig(t *testing.T) {
	a := newFakeRegistry(t, false, true)
	a.addIndex(t, "team/index", []byte(testIndex))

	configFile := filepath.Join(t.TempDir(), "registry.json")
	writeDockerConfig(t, configFile, map[string]string{a.host: "user:pass"})

	g, err := getter.All(&cli.EnvSettings{RegistryConfig: configFile}).ByScheme("oci")
	require.NoError(t, err)
	buf, err := g.Get("oci://"+a.host+"/team/index",
		getter.WithURL("oci://"+a.host+"/team"),
		getter.WithArtifactType("repository-index"),
		getter.WithPlainHTTP(true),
	)
	require.NoError(t, err, "no error pulling the repository index")
	data, err := io.ReadAll(buf)
	require.NoError(t, err)
	assert.Equal(t, testIndex, string(data))
	assert.Equal(t, basicAuthFor("user", "pass"), a.authorization("/v2/team/index/manifests/latest"))
}

// The name in the TLS handshake is the host the artifact is pulled from,
// not the host of the repository URL.
func TestOCIGetter_TLSServerNameFromHref(t *testing.T) {
	a := newFakeRegistry(t, true, false)
	a.addIndex(t, "team/index", []byte(testIndex))

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.server.Certificate().Raw})
	require.NoError(t, os.WriteFile(caFile, caPEM, 0o600))

	g, err := getter.NewOCIGetter(
		getter.WithURL("oci://other.invalid/team"),
		getter.WithTLSClientConfig("", "", caFile),
	)
	require.NoError(t, err)

	buf, err := g.Get("oci://"+a.host+"/team/index", getter.WithArtifactType("repository-index"))
	require.NoError(t, err, "no error pulling the repository index")
	data, err := io.ReadAll(buf)
	require.NoError(t, err)
	assert.Equal(t, testIndex, string(data))
}

// fakeRegistry is the part of the distribution API that a pull uses: a ping,
// manifests and blobs. With basicAuth set, it answers every request with a
// Basic challenge unless it carries the expected credentials.
type fakeRegistry struct {
	host      string
	server    *httptest.Server
	basicAuth bool
	mu        sync.Mutex
	requests  map[string]string // path → Authorization header of the last request
	manifests map[string][]byte // "repo/manifests/ref" → body
	blobs     map[string][]byte // digest → body
}

func newFakeRegistry(t *testing.T, tls, basicAuth bool) *fakeRegistry {
	t.Helper()

	r := &fakeRegistry{
		basicAuth: basicAuth,
		requests:  map[string]string{},
		manifests: map[string][]byte{},
		blobs:     map[string][]byte{},
	}
	if tls {
		r.server = httptest.NewTLSServer(http.HandlerFunc(r.serve))
		r.host = strings.TrimPrefix(r.server.URL, "https://")
	} else {
		r.server = httptest.NewServer(http.HandlerFunc(r.serve))
		r.host = strings.TrimPrefix(r.server.URL, "http://")
	}
	t.Cleanup(r.server.Close)
	return r
}

func (r *fakeRegistry) serve(w http.ResponseWriter, req *http.Request) {
	if r.basicAuth && req.Header.Get("Authorization") != basicAuthFor("user", "pass") {
		r.record(req)
		w.Header().Set("WWW-Authenticate", `Basic realm="fake"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if req.URL.Path == "/v2/" {
		w.WriteHeader(http.StatusOK)
		return
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	r.record(req)

	var body []byte
	var contentType string
	path := strings.TrimPrefix(req.URL.Path, "/v2/")
	if repo, ref, found := strings.Cut(path, "/manifests/"); found {
		body, found = r.manifests[repo+"/manifests/"+ref]
		contentType = ocispec.MediaTypeImageManifest
		if !found {
			body = nil
		}
	} else if _, digest, found := strings.Cut(path, "/blobs/"); found {
		body, contentType = r.blobs[digest], "application/octet-stream"
	}
	if body == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Docker-Content-Digest", digest.FromBytes(body).String())
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if req.Method == http.MethodGet {
		_, _ = w.Write(body)
	}
}

// record keeps the Authorization header of the request.
func (r *fakeRegistry) record(req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests[req.URL.Path] = req.Header.Get("Authorization")
}

// authorization returns the Authorization header the registry last saw on a
// request for path.
func (r *fakeRegistry) authorization(path string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests[path]
}

// addIndex stores a repository index artifact under repo, tagged latest.
func (r *fakeRegistry) addIndex(t *testing.T, repo string, data []byte) {
	t.Helper()

	layer := layerOf(registry.RepositoryIndexLayerMediaType, data)
	r.addManifest(t, repo, "latest", ocispec.Manifest{
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: registry.RepositoryIndexArtifactType,
		Config:       ocispec.DescriptorEmptyJSON,
		Layers:       []ocispec.Descriptor{layer},
	}, map[string][]byte{layer.Digest.String(): data})
}

// addChart stores a minimal chart artifact under repo:tag, as a registry has
// it after a chart push: a config blob and a chart layer.
func (r *fakeRegistry) addChart(t *testing.T, repo, tag string) {
	t.Helper()

	config, chart := []byte("{}"), []byte("chart bytes")
	configDesc := layerOf(registry.ConfigMediaType, config)
	chartDesc := layerOf(registry.ChartLayerMediaType, chart)
	r.addManifest(t, repo, tag, ocispec.Manifest{
		MediaType: ocispec.MediaTypeImageManifest,
		Config:    configDesc,
		Layers:    []ocispec.Descriptor{chartDesc},
	}, map[string][]byte{configDesc.Digest.String(): config, chartDesc.Digest.String(): chart})
}

func (r *fakeRegistry) addManifest(t *testing.T, repo, tag string, manifest ocispec.Manifest, blobs map[string][]byte) {
	t.Helper()

	manifestJSON, err := json.Marshal(manifest)
	require.NoError(t, err, "no error encoding the manifest")
	r.manifests[repo+"/manifests/"+tag] = manifestJSON
	r.manifests[repo+"/manifests/"+digest.FromBytes(manifestJSON).String()] = manifestJSON
	maps.Copy(r.blobs, blobs)
}

func basicAuthFor(username, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+password))
}

// writeDockerConfig writes a credentials file in the format of Docker.
func writeDockerConfig(t *testing.T, path string, auths map[string]string) {
	t.Helper()

	entries := map[string]map[string]string{}
	for host, cred := range auths {
		entries[host] = map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte(cred))}
	}
	configJSON, err := json.Marshal(map[string]any{"auths": entries})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, configJSON, 0o600))
}

// layerOf is the descriptor of data as a layer of the given media type.
func layerOf(mediaType string, data []byte) ocispec.Descriptor {
	return ocispec.Descriptor{
		MediaType: mediaType,
		Digest:    digest.FromBytes(data),
		Size:      int64(len(data)),
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()

	in, err := os.Open(src)
	require.NoError(t, err, "no error opening the source file")
	defer in.Close()
	out, err := os.Create(dst)
	require.NoError(t, err, "no error creating the destination file")
	defer out.Close()
	_, err = io.Copy(out, in)
	require.NoError(t, err, "no error copying the file")
}
