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
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestOCIGetterGetPluginReferences(t *testing.T) {
	layerBytes := []byte("fake-plugin-tarball")
	layerSum := sha256.Sum256(layerBytes)
	layerDigest := digest.Digest("sha256:" + hex.EncodeToString(layerSum[:]))

	configBytes := []byte(`{}`)
	configSum := sha256.Sum256(configBytes)
	configDigest := digest.Digest("sha256:" + hex.EncodeToString(configSum[:]))

	manifest := ocispec.Manifest{
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: registry.PluginArtifactType,
		Config: ocispec.Descriptor{
			MediaType: ocispec.MediaTypeEmptyJSON,
			Digest:    configDigest,
			Size:      int64(len(configBytes)),
		},
		Layers: []ocispec.Descriptor{
			{
				MediaType: "application/vnd.oci.image.layer.v1.tar+gzip",
				Digest:    layerDigest,
				Size:      int64(len(layerBytes)),
				Annotations: map[string]string{
					ocispec.AnnotationTitle: "myplugin-1.0.0.tgz",
				},
			},
		},
	}
	manifest.SchemaVersion = 2
	manifestBytes, err := json.Marshal(manifest)
	require.NoError(t, err)
	manifestSum := sha256.Sum256(manifestBytes)
	manifestDigest := "sha256:" + hex.EncodeToString(manifestSum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/v2/user/myplugin/manifests/"):
			w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
			w.Header().Set("Docker-Content-Digest", manifestDigest)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(manifestBytes)))
			if r.Method != http.MethodHead {
				_, _ = w.Write(manifestBytes)
			}
		case r.URL.Path == "/v2/user/myplugin/blobs/"+layerDigest.String():
			w.Header().Set("Content-Type", "application/vnd.oci.image.layer.v1.tar+gzip")
			w.Header().Set("Docker-Content-Digest", layerDigest.String())
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(layerBytes)))
			if r.Method != http.MethodHead {
				_, _ = w.Write(layerBytes)
			}
		case r.URL.Path == "/v2/user/myplugin/blobs/"+configDigest.String():
			w.Header().Set("Content-Type", ocispec.MediaTypeEmptyJSON)
			w.Header().Set("Docker-Content-Digest", configDigest.String())
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(configBytes)))
			if r.Method != http.MethodHead {
				_, _ = w.Write(configBytes)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	require.NoError(t, err)

	tests := []struct {
		name string
		ref  string
	}{
		{name: "tag only", ref: fmt.Sprintf("oci://%s/user/myplugin:v1.0.0", u.Host)},
		{name: "digest only", ref: fmt.Sprintf("oci://%s/user/myplugin@%s", u.Host, manifestDigest)},
		{name: "tag and digest", ref: fmt.Sprintf("oci://%s/user/myplugin:v1.0.0@%s", u.Host, manifestDigest)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g, err := NewOCIGetter(WithArtifactType("plugin"), WithPlainHTTP(true))
			require.NoError(t, err)

			buf, err := g.Get(tc.ref)
			require.NoError(t, err)
			assert.Equal(t, layerBytes, buf.Bytes())
		})
	}
}
