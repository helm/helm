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
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/oras-project/oras-go/v3/registry/remote"
	remoteconfig "github.com/oras-project/oras-go/v3/registry/remote/config"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A reference with neither a tag nor a digest must serialize without a
// trailing "@", which oras-go v3 rejects as a missing digest. Resolving it
// still needs a tag or digest, as it did with oras-go v2.
func TestReferenceString_Tagless(t *testing.T) {
	ref, err := newReference("oci://registry.example.com/charts/app")
	require.NoError(t, err)
	assert.Equal(t, "registry.example.com/charts/app", ref.String())
	_, err = properties.NewReference(ref.String())
	require.NoError(t, err)
}

func newTestStore(t *testing.T, hierarchical bool) credentials.Store {
	t.Helper()
	store, err := credentials.NewStore(filepath.Join(t.TempDir(), "config.json"), credentials.StoreOptions{
		AllowPlaintextPut:        true,
		Hierarchical:             hierarchical,
		IgnoreDefaultNativeStore: true,
	})
	require.NoError(t, err)
	return store
}

// A Helm login for the registry must win over a containers auth.json entry
// for the same registry, even though auth.json matches parent namespaces.
func TestSourceOrderGetter_HelmLoginWinsOverParentNamespaceMatch(t *testing.T) {
	ctx := t.Context()
	helmStore := newTestStore(t, false)
	authJSON := newTestStore(t, true)

	helmCred := credentials.Credential{Username: "helm", Password: "helm-pass"}
	containersCred := credentials.Credential{Username: "containers", Password: "containers-pass"}
	require.NoError(t, helmStore.Put(ctx, "registry.example.com", helmCred))
	require.NoError(t, authJSON.Put(ctx, "registry.example.com", containersCred))

	resolve := remote.NewCredentialFunc(sourceOrderGetter{helmStore, authJSON})
	cred, err := resolve(ctx, properties.Resource{Registry: "registry.example.com", Path: "team/chart"})
	require.NoError(t, err)
	assert.Equal(t, helmCred, cred)

	// The fallback store this replaces returned the auth.json credential.
	fallback := remote.NewCredentialFunc(credentials.NewStoreWithFallbacks(helmStore, authJSON))
	cred, err = fallback(ctx, properties.Resource{Registry: "registry.example.com", Path: "team/chart"})
	require.NoError(t, err)
	assert.Equal(t, containersCred, cred)
}

func TestSourceOrderGetter_FallsBackAndKeepsNamespaces(t *testing.T) {
	ctx := t.Context()
	helmStore := newTestStore(t, false)
	authJSON := newTestStore(t, true)

	nsCred := credentials.Credential{Username: "ns", Password: "ns-pass"}
	teamCred := credentials.Credential{Username: "team", Password: "team-pass"}
	dockerHubCred := credentials.Credential{Username: "hub", Password: "hub-pass"}
	require.NoError(t, helmStore.Put(ctx, "registry.example.com/team", nsCred))
	require.NoError(t, authJSON.Put(ctx, "other.example.com/team", teamCred))
	require.NoError(t, authJSON.Put(ctx, "https://index.docker.io/v1/", dockerHubCred))

	resolve := remote.NewCredentialFunc(sourceOrderGetter{helmStore, authJSON})

	cred, err := resolve(ctx, properties.Resource{Registry: "registry.example.com", Path: "team/chart"})
	require.NoError(t, err)
	assert.Equal(t, nsCred, cred, "Helm namespaced login applies to repositories below it")

	cred, err = resolve(ctx, properties.Resource{Registry: "other.example.com", Path: "team/chart"})
	require.NoError(t, err)
	assert.Equal(t, teamCred, cred, "auth.json is used when Helm has no credential")

	cred, err = resolve(ctx, properties.Resource{Registry: "docker.io", Path: "library/chart"})
	require.NoError(t, err)
	assert.Equal(t, dockerHubCred, cred, "Docker Hub resolves through its server address")

	cred, err = resolve(ctx, properties.Resource{Registry: "unknown.example.com", Path: "chart"})
	require.NoError(t, err)
	assert.Equal(t, credentials.EmptyCredential, cred)
}

// TLS options are applied to the transport oras-go builds, so combining them
// with a custom HTTP client must fail instead of silently ignoring them.
func TestNewClient_TLSOptionsWithCustomHTTPClient(t *testing.T) {
	base := []ClientOption{
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptHTTPClient(&http.Client{}),
	}

	_, err := NewClient(append(base, ClientOptTLSClientConfig("", "", "ca.crt"))...)
	require.ErrorContains(t, err, "cannot be combined with ClientOptHTTPClient")

	_, err = NewClient(append(base, ClientOptInsecureSkipVerifyTLS(true))...)
	require.ErrorContains(t, err, "cannot be combined with ClientOptHTTPClient")

	// Options that leave TLS unset stay compatible with a custom client.
	_, err = NewClient(append(base, ClientOptInsecureSkipVerifyTLS(false))...)
	require.NoError(t, err)
}

// Login lowercases the registry name, so Logout must find the credential
// whatever case the caller uses.
func TestLogout_RegistryNameCaseInsensitive(t *testing.T) {
	ctx := t.Context()
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
	)
	require.NoError(t, err)

	cred := credentials.Credential{Username: "u", Password: "p"}
	require.NoError(t, c.credentialsStore.Put(ctx, "https://index.docker.io/v1/", cred))
	require.NoError(t, c.credentialsStore.Put(ctx, "registry.example.com/team", cred))

	require.NoError(t, c.Logout("DOCKER.IO"))
	got, err := c.credentialsStore.Get(ctx, "https://index.docker.io/v1/")
	require.NoError(t, err)
	assert.Equal(t, credentials.EmptyCredential, got)

	require.NoError(t, c.Logout("Registry.Example.COM/team"))
	got, err = c.credentialsStore.Get(ctx, "registry.example.com/team")
	require.NoError(t, err)
	assert.Equal(t, credentials.EmptyCredential, got)
}

// Each mirror gets the certs.d settings for its own host.
func TestApplyMirrorCertsDirs(t *testing.T) {
	certsDir := t.TempDir()
	mirrorDir := filepath.Join(certsDir, "mirror.example.com:5000")
	require.NoError(t, os.MkdirAll(mirrorDir, 0o755))
	caPath := filepath.Join(mirrorDir, "ca.crt")
	require.NoError(t, os.WriteFile(caPath, []byte("ca"), 0o644))

	props := properties.NewRegistryFromReference(properties.Reference{Registry: "registry.example.com", Repository: "charts/app"})
	props.Mirrors = []properties.Mirror{
		{Location: "mirror.example.com:5000/cache"},
		{Location: "plain-mirror.example.com"},
	}
	configs := &remoteconfig.Configs{CertsDirPaths: []string{certsDir}}
	require.NoError(t, applyMirrorCertsDirs(configs, props))

	assert.Equal(t, []string{caPath}, props.Mirrors[0].Transport.CACerts)
	assert.Empty(t, props.Mirrors[1].Transport.CACerts)
	assert.Empty(t, props.Transport.CACerts, "primary registry is unchanged")
}
