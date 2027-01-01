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
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	godigest "github.com/opencontainers/go-digest"
	remoteconfig "github.com/oras-project/oras-go/v3/registry/remote/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authv2 "oras.land/oras-go/v2/registry/remote/auth"
)

func newCustomHTTPClient(t *testing.T, registriesConf string) *Client {
	t.Helper()
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptHTTPClient(&http.Client{}),
		ClientOptContainersConfig(true),
		withRegistriesConfigPath(writeRegistriesConf(t, registriesConf)),
	)
	require.NoError(t, err)
	return c
}

// With a custom HTTP client, Login and pull must resolve a registries.conf
// location rewrite to the same registry, and the repository must still accept
// references that name the alias.
func TestCustomHTTPClient_LocationRewrite(t *testing.T) {
	c := newCustomHTTPClient(t, `
[[registry]]
prefix = "alias.example.invalid"
location = "canonical.example.invalid"
`)

	reg, err := c.newRegistry("alias.example.invalid")
	require.NoError(t, err)
	repo, err := c.newRepository("alias.example.invalid/team/chart:1.0.0")
	require.NoError(t, err)

	assert.Equal(t, "canonical.example.invalid", reg.Reference.Registry)
	assert.Equal(t, reg.Reference.Registry, repo.Registry.Reference.Registry)
	assert.Same(t, c.authorizer, reg.Client)
	assert.Same(t, c.authorizer, repo.Registry.Client)

	ref, err := repo.ParseReference("alias.example.invalid/team/chart:1.0.0")
	require.NoError(t, err)
	assert.Equal(t, "canonical.example.invalid", ref.Registry)
}

// With a custom HTTP client, a registry blocked in registries.conf must not be
// contacted for pull, push or login.
func TestCustomHTTPClient_BlockedRegistry(t *testing.T) {
	c := newCustomHTTPClient(t, `
[[registry]]
prefix = "blocked.example.invalid"
blocked = true
`)

	_, err := c.newRepository("blocked.example.invalid/team/chart:1.0.0")
	require.ErrorIs(t, err, remoteconfig.ErrRegistryBlocked)
	_, err = c.newRegistry("blocked.example.invalid")
	require.ErrorIs(t, err, remoteconfig.ErrRegistryBlocked)
	_, err = c.newRegistry("blocked.example.invalid/team")
	require.ErrorIs(t, err, remoteconfig.ErrRegistryBlocked)
}

// With a custom HTTP client, Login stores the credential under the lowercased
// host, which is the key Logout and repository lookups use.
func TestCustomHTTPClient_LoginHostLowercased(t *testing.T) {
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptHTTPClient(&http.Client{}),
	)
	require.NoError(t, err)

	reg, err := c.newRegistry("Registry.Example.COM/team")
	require.NoError(t, err)
	assert.Equal(t, "registry.example.com", reg.Reference.Registry)
	assert.Equal(t, "team", reg.Reference.Repository)
}

// An oras-go v2 authorizer may leave Client nil, which means
// http.DefaultClient. Login options must not panic on it.
func TestLoginOptions_NilHTTPClient(t *testing.T) {
	tests := []struct {
		name    string
		option  LoginOption
		wantErr bool
	}{
		{name: "secure", option: LoginOptInsecure(false)},
		{name: "insecure", option: LoginOptInsecure(true), wantErr: true},
		{name: "tls config", option: LoginOptTLSClientConfigFromConfig(nil), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := NewClient(
				ClientOptWriter(io.Discard),
				ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
				ClientOptAuthorizer(authv2.Client{}),
			)
			require.NoError(t, err)

			op := &loginOperation{host: "example.invalid", client: c}
			require.NotPanics(t, func() { tt.option(op) })
			if tt.wantErr {
				require.ErrorContains(t, op.err, "no HTTP client")
			} else {
				require.NoError(t, op.err)
			}
		})
	}
}

// With ClientOptBasicAuthAllHosts, a mirror receives the supplied credentials
// rather than the credentials store's, as the primary registry does.
func TestBasicAuthAllHosts_Mirror(t *testing.T) {
	const manifest = `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.cncf.helm.config.v1+json","digest":"sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a","size":2},"layers":[]}`
	digest := godigest.FromString(manifest).String()
	var authorized atomic.Bool
	mirror := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "user" || pass != "pass" {
			w.Header().Set("Www-Authenticate", `Basic realm="mirror"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		authorized.Store(true)
		if r.URL.Path != "/v2/team/chart/manifests/1.0.0" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		w.Header().Set("Docker-Content-Digest", digest)
		w.Header().Set("Content-Length", strconv.Itoa(len(manifest)))
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, manifest)
		}
	}))
	t.Cleanup(mirror.Close)
	mirrorHost := strings.TrimPrefix(mirror.URL, "https://")

	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptBasicAuthAllHosts("user", "pass"),
		ClientOptContainersConfig(true),
		withRegistriesConfigPath(writeRegistriesConf(t, fmt.Sprintf(`
[[registry]]
prefix = "primary.example.invalid"
location = "127.0.0.1:1"
insecure = true

[[registry.mirror]]
location = %q
insecure = true
pull-from-mirror = "all"
`, mirrorHost))),
	)
	require.NoError(t, err)

	desc, err := c.Resolve("primary.example.invalid/team/chart:1.0.0")
	require.NoError(t, err)
	assert.Equal(t, digest, desc.Digest.String())
	assert.True(t, authorized.Load())
}
