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

package getter

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/registry"
)

func TestOCIGetter(t *testing.T) {
	g, err := NewOCIGetter(WithURL("oci://example.com"))
	require.NoError(t, err)

	_, ok := g.(*OCIGetter)
	require.True(t, ok, "Expected NewOCIGetter to produce an *OCIGetter")

	cd := "../../testdata"
	join := filepath.Join
	ca, pub, priv := join(cd, "rootca.crt"), join(cd, "crt.pem"), join(cd, "key.pem")
	timeout := time.Second * 5
	transport := &http.Transport{}
	insecureSkipVerifyTLS := false
	plainHTTP := false

	// Test with getterOptions
	g, err = NewOCIGetter(
		WithBasicAuth("I", "Am"),
		WithTLSClientConfig(pub, priv, ca),
		WithTimeout(timeout),
		WithTransport(transport),
		WithInsecureSkipVerifyTLS(insecureSkipVerifyTLS),
		WithPlainHTTP(plainHTTP),
	)
	require.NoError(t, err)

	og, ok := g.(*OCIGetter)
	require.True(t, ok, "expected NewOCIGetter to produce an *OCIGetter")
	assert.Equal(t, "I", og.opts.username, "Expected NewOCIGetter to contain %q as the username, got %q", "I", og.opts.username)
	assert.Equal(t, "Am", og.opts.password, "Expected NewOCIGetter to contain %q as the password, got %q", "Am", og.opts.password)
	assert.Equal(t, pub, og.opts.certFile, "Expected NewOCIGetter to contain %q as the public key file, got %q", pub, og.opts.certFile)
	assert.Equal(t, priv, og.opts.keyFile, "Expected NewOCIGetter to contain %q as the private key file, got %q", priv, og.opts.keyFile)
	assert.Equal(t, ca, og.opts.caFile, "Expected NewOCIGetter to contain %q as the CA file, got %q", ca, og.opts.caFile)
	assert.Equal(t, timeout, og.opts.timeout, "Expected NewOCIGetter to contain %s as Timeout flag, got %s", timeout, og.opts.timeout)
	assert.Equal(t, transport, og.opts.transport, "Expected NewOCIGetter to contain %p as Transport, got %p", transport, og.opts.transport)
	assert.Equal(t, plainHTTP, og.opts.plainHTTP, "Expected NewOCIGetter to have plainHTTP as %t, got %t", plainHTTP, og.opts.plainHTTP)
	assert.Equal(t, insecureSkipVerifyTLS, og.opts.insecureSkipVerifyTLS, "Expected NewOCIGetter to have insecureSkipVerifyTLS as %t, got %t", insecureSkipVerifyTLS, og.opts.insecureSkipVerifyTLS)

	// Test if setting registryClient is being passed to the ops
	registryClient, err := registry.NewClient()
	require.NoError(t, err)

	g, err = NewOCIGetter(
		WithRegistryClient(registryClient),
	)
	require.NoError(t, err)
	og, ok = g.(*OCIGetter)
	require.True(t, ok, "expected NewOCIGetter to produce an *OCIGetter")
	assert.Equal(t, registryClient, og.opts.registryClient, "Expected NewOCIGetter to contain %p as RegistryClient, got %p", registryClient, og.opts.registryClient)
}

func TestOCIHTTPTransportReuse(t *testing.T) {
	g := OCIGetter{}

	_, err := g.newRegistryClient()

	require.NoError(t, err)

	require.NotNil(t, g.transport, "Expected non nil value for transport")

	transport1 := g.transport

	_, err = g.newRegistryClient()

	require.NoError(t, err)

	require.NotNil(t, g.transport, "Expected non nil value for transport")

	transport2 := g.transport

	require.Equal(t, transport2, transport1, "Expected default transport to be reused")
}

func TestOCIGetterGetPluginReferenceTypes(t *testing.T) {
	pluginName := "myplugin"
	pluginData := []byte("plugin data")
	configData := []byte("{}")

	layerDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(pluginData))
	configDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(configData))

	manifest := ocispec.Manifest{
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: registry.PluginArtifactType,
		Config: ocispec.Descriptor{
			MediaType: "application/vnd.oci.empty.v1+json",
			Digest:    digest.Digest(configDigest),
			Size:      int64(len(configData)),
		},
		Layers: []ocispec.Descriptor{
			{
				MediaType: "application/vnd.oci.image.layer.v1.tar",
				Digest:    digest.Digest(layerDigest),
				Size:      int64(len(pluginData)),
				Annotations: map[string]string{
					ocispec.AnnotationTitle: pluginName + "-1.0.0.tgz",
				},
			},
		},
	}
	manifestData, err := json.Marshal(manifest)
	require.NoError(t, err)
	manifestDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(manifestData))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/v2/"):
			w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/manifests/"):
			w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
			w.Header().Set("Docker-Content-Digest", manifestDigest)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(manifestData)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/blobs/"+layerDigest):
			w.Header().Set("Content-Type", "application/vnd.oci.image.layer.v1.tar")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(pluginData)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/blobs/"+configDigest):
			w.Header().Set("Content-Type", "application/vnd.oci.empty.v1+json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(configData)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	host := strings.TrimPrefix(server.URL, "http://")
	tests := []struct {
		name   string
		source string
	}{
		{
			name:   "tag",
			source: fmt.Sprintf("oci://%s/user/%s:v1.0.0", host, pluginName),
		},
		{
			name:   "digest",
			source: fmt.Sprintf("oci://%s/user/%s@%s", host, pluginName, manifestDigest),
		},
		{
			name:   "tag and digest",
			source: fmt.Sprintf("oci://%s/user/%s:v1.0.0@%s", host, pluginName, manifestDigest),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, err := NewOCIGetter(WithPlainHTTP(true), WithArtifactType("plugin"))
			require.NoError(t, err)

			buf, err := g.Get(tt.source)
			require.NoError(t, err)
			assert.Equal(t, pluginData, buf.Bytes())
		})
	}
}
