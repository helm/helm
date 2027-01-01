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
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content/memory"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	remoteconfig "github.com/oras-project/oras-go/v3/registry/remote/config"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/policy"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
	"github.com/stretchr/testify/require"
)

// Inspired by oras test
// https://github.com/oras-project/oras-go/blob/05a2b09cbf2eab1df691411884dc4df741ec56ab/content_test.go#L1802
func TestTagManifestTransformsReferences(t *testing.T) {
	memStore := memory.New()
	client := &Client{out: io.Discard}
	ctx := t.Context()

	refWithPlus := "test-registry.io/charts/test:1.0.0+metadata"
	expectedRef := "test-registry.io/charts/test:1.0.0_metadata" // + becomes _

	configDesc := ocispec.Descriptor{MediaType: ConfigMediaType, Digest: "sha256:config", Size: 100}
	layers := []ocispec.Descriptor{{MediaType: ChartLayerMediaType, Digest: "sha256:layer", Size: 200}}

	parsedRef, err := newReference(refWithPlus)
	require.NoError(t, err)

	desc, err := client.tagManifest(ctx, memStore, configDesc, layers, nil, parsedRef)
	require.NoError(t, err)

	transformedDesc, err := memStore.Resolve(ctx, expectedRef)
	require.NoError(t, err, "Should find the reference with _ instead of +")
	require.Equal(t, desc.Digest, transformedDesc.Digest)

	_, err = memStore.Resolve(ctx, refWithPlus)
	require.Error(t, err, "Should NOT find the reference with the original +")
}

// Verifies that the authorizer is set on a new client and Login succeeds against a reachable registry.
func TestLogin_AuthorizerSetAndSucceeds(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			// Accept either HEAD or GET
			w.WriteHeader(http.StatusOK)
		} else {
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")

	credFile := filepath.Join(t.TempDir(), "config.json")
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(credFile),
	)
	require.NoError(t, err, "NewClient error")

	if c.authorizer == nil {
		t.Fatal("expected authorizer to be set")
	}

	// Call Login with plain HTTP against our test server
	if err := c.Login(host, LoginOptPlainText(true), LoginOptBasicAuth("u", "p")); err != nil {
		t.Fatalf("Login error: %v", err)
	}
}

// Verifies that Login returns an error when the registry is unreachable.
func TestLogin_FailsWhenUnreachable(t *testing.T) {
	t.Parallel()

	// Start and immediately close, so connections will fail
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
	host := strings.TrimPrefix(srv.URL, "http://")
	srv.Close()

	credFile := filepath.Join(t.TempDir(), "config.json")
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(credFile),
	)
	require.NoError(t, err, "NewClient error")

	// Invoke Login, expect an error since the server is closed
	if err := c.Login(host, LoginOptPlainText(true), LoginOptBasicAuth("u", "p")); err == nil {
		t.Error("expected Login to fail when server is unreachable")
	}
}

func TestLogin_NamespacedAuth(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	registryHost := strings.TrimPrefix(srv.URL, "http://")
	namespacedHost := registryHost + "/myrepo"

	// Pre-create a config.json with a sentinel auths entry so that
	// IsAuthConfigured() returns true and the credentials package does not
	// detect a native platform store (e.g., osxkeychain on macOS). This
	// ensures the credential is written into the plaintext config file
	// where we can inspect the storage key directly.
	credFile := filepath.Join(t.TempDir(), "config.json")
	err := os.WriteFile(credFile, []byte(`{"auths":{"_sentinel_":{}}}`), 0o600)
	require.NoError(t, err)

	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(credFile),
	)
	require.NoError(t, err)

	err = c.Login(namespacedHost, LoginOptPlainText(true), LoginOptBasicAuth("u", "p"))
	require.NoError(t, err)

	ctx := context.Background()

	// Credential lookup by namespaced key succeeds.
	cred, err := c.credentialsStore.Get(ctx, namespacedHost)
	require.NoError(t, err)
	require.Equal(t, "u", cred.Username)

	// Verify that the credential is stored on disk under the namespaced key,
	// and NOT under the hostname-only key. We inspect the JSON file directly
	// because the FileStore's Get() falls back to a hostname-based lookup,
	// which would mask whether the storage key itself is hostname-only or
	// namespaced.
	data, err := os.ReadFile(credFile)
	require.NoError(t, err)
	var parsed struct {
		Auths map[string]any `json:"auths"`
	}
	require.NoError(t, json.Unmarshal(data, &parsed))
	require.Contains(t, parsed.Auths, namespacedHost, "credential should be stored under namespaced key")
	require.NotContains(t, parsed.Auths, registryHost, "credential should not be stored under hostname-only key")

	// Logout removes the namespaced key.
	require.NoError(t, c.Logout(namespacedHost))
	data, err = os.ReadFile(credFile)
	require.NoError(t, err)
	parsed.Auths = nil
	require.NoError(t, json.Unmarshal(data, &parsed))
	require.NotContains(t, parsed.Auths, namespacedHost, "logout should remove the namespaced key")
}

// Verifies that a namespaced login is rejected, and nothing is stored, when the
// credential could never be found again: Docker Hub only reads credentials
// under its server address, and an invalid path is never looked up.
func TestLogin_NamespacedAuthRejected(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		host string
	}{
		{"docker hub", "docker.io/myorg"},
		{"invalid repository path", "registry.example.test/Invalid_Path"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			credFile := filepath.Join(t.TempDir(), "config.json")
			require.NoError(t, os.WriteFile(credFile, []byte(`{"auths":{"_sentinel_":{}}}`), 0o600))
			c, err := NewClient(
				ClientOptWriter(io.Discard),
				ClientOptCredentialsFile(credFile),
			)
			require.NoError(t, err)

			require.Error(t, c.Login(tt.host, LoginOptBasicAuth("u", "p")))
			require.Error(t, c.Logout(tt.host))

			data, err := os.ReadFile(credFile)
			require.NoError(t, err)
			require.JSONEq(t, `{"auths":{"_sentinel_":{}}}`, string(data))
		})
	}
}

func TestClientBuilder_CredentialLookup(t *testing.T) {
	t.Parallel()

	credFile := filepath.Join(t.TempDir(), "config.json")
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(credFile),
	)
	require.NoError(t, err)

	ctx := context.Background()
	const host = "creds.example.test"
	require.NoError(t, c.credentialsStore.Put(ctx, host+"/org", credentials.Credential{Username: "orguser", Password: "p"}))
	require.NoError(t, c.credentialsStore.Put(ctx, "https://index.docker.io/v1/", credentials.Credential{Username: "hubuser", Password: "p"}))

	tests := []struct {
		name     string
		resource properties.Resource
		want     string
	}{
		{"namespaced credential applies to a deeper path", properties.Resource{Registry: host, Path: "org/repo"}, "orguser"},
		{"docker hub maps to its server address", properties.Resource{Registry: "docker.io", Path: "library/nginx"}, "hubuser"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			authClient, err := c.builder.Build(properties.NewRegistryFromReference(properties.Reference{
				Registry:   tt.resource.Registry,
				Repository: tt.resource.Path,
			}))
			require.NoError(t, err)
			cred, err := authClient.CredentialFunc(ctx, tt.resource)
			require.NoError(t, err)
			require.Equal(t, tt.want, cred.Username)
		})
	}
}

func TestNewClient_WithRegistriesConfigPath(t *testing.T) {
	t.Parallel()

	credFile := filepath.Join(t.TempDir(), "config.json")
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(credFile),
		ClientOptContainersConfig(true),
		withRegistriesConfigPath("/nonexistent/registries.conf"),
	)
	require.NoError(t, err) // nonexistent paths are silently skipped
	require.NotNil(t, c)
}

func TestLogin_LocationRewrite(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	canonicalHost := strings.TrimPrefix(srv.URL, "http://")
	aliasHost := "registry.example.test"

	// Write a registries.conf that maps the alias to the canonical host.
	registriesConf := filepath.Join(t.TempDir(), "registries.conf")
	err := os.WriteFile(registriesConf, fmt.Appendf(nil,
		"[[registry]]\nprefix = %q\nlocation = %q\n", aliasHost, canonicalHost,
	), 0o600)
	require.NoError(t, err)

	credFile := filepath.Join(t.TempDir(), "config.json")
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(credFile),
		ClientOptContainersConfig(true),
		withRegistriesConfigPath(registriesConf),
	)
	require.NoError(t, err)

	// Login via alias; the connection goes to the canonical host (plain HTTP).
	require.NoError(t, c.Login(aliasHost, LoginOptPlainText(true), LoginOptBasicAuth("u", "p")))

	// Credential must be stored under the canonical host, not the alias.
	cred, err := c.credentialsStore.Get(context.Background(), canonicalHost)
	require.NoError(t, err)
	require.Equal(t, "u", cred.Username, "credential should be stored under canonical host")

	aliasCred, err := c.credentialsStore.Get(context.Background(), aliasHost)
	require.NoError(t, err)
	require.Empty(t, aliasCred.Username, "credential must not be stored under alias")
}

// mockRemoteClient records whether Do was called, for use in registryAuthorizer tests.
type mockRemoteClient struct {
	called bool
	inner  http.RoundTripper
}

func (m *mockRemoteClient) Do(req *http.Request) (*http.Response, error) {
	m.called = true
	return m.inner.RoundTrip(req)
}

func TestRegistryAuthorizer_UsedInLegacyPath(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		// Return empty tag list for any tags request.
		if strings.HasSuffix(r.URL.Path, "/tags/list") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"name":"testchart","tags":[]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	mock := &mockRemoteClient{inner: http.DefaultTransport}

	credFile := filepath.Join(t.TempDir(), "config.json")
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(credFile),
		ClientOptHTTPClient(&http.Client{}), // triggers customHTTPClient=true (legacy path)
		ClientOptRegistryAuthorizer(mock),
		ClientOptPlainHTTP(),
	)
	require.NoError(t, err)

	// Tags calls newRepository → legacy path → should use registryAuthorizer.
	_, err = c.Tags(host + "/testchart")
	require.NoError(t, err)
	require.True(t, mock.called, "registryAuthorizer.Do should have been called in legacy path")
}

func TestLogin_RegistryAuthorizerInLegacyPath(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptHTTPClient(&http.Client{}),
		ClientOptRegistryAuthorizer(&mockRemoteClient{inner: http.DefaultTransport}),
	)
	require.NoError(t, err)

	// remote.Login only accepts an *auth.Client, so Login must not hand it
	// the custom registry authorizer.
	require.NoError(t, c.Login(host, LoginOptPlainText(true), LoginOptBasicAuth("u", "p")))
}

func writeRegistriesConf(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "registries.conf")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestLogin_BlockedRegistry(t *testing.T) {
	t.Parallel()

	host := "blocked.example.test"
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptContainersConfig(true),
		withRegistriesConfigPath(writeRegistriesConf(t, fmt.Sprintf("[[registry]]\nprefix = %q\nblocked = true\n", host))),
	)
	require.NoError(t, err)

	err = c.Login(host, LoginOptBasicAuth("u", "p"))
	require.ErrorIs(t, err, remoteconfig.ErrRegistryBlocked)
}

// Verifies that the config-driven path fetches bearer tokens with the
// distribution spec GET unless registries.conf opts in to OAuth2, as Helm did
// with oras-go v2, instead of the oras-go v3 default of a POST first.
func TestNewRegistry_TokenFlow(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		tokenFlow   string
		wantMethods []string
		wantErr     bool
	}{
		{name: "default", tokenFlow: "", wantMethods: []string{http.MethodGet}},
		{name: "distribution", tokenFlow: "distribution", wantMethods: []string{http.MethodGet}},
		{name: "oauth2", tokenFlow: "oauth2", wantMethods: []string{http.MethodPost}},
		{name: "invalid", tokenFlow: "bogus", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server, methods := newBearerRegistry(t, http.StatusOK)
			host := strings.TrimPrefix(server.URL, "http://")
			conf := fmt.Sprintf("[[registry]]\nprefix = %q\n", host)
			if tt.tokenFlow != "" {
				conf += fmt.Sprintf("token-flow = %q\n", tt.tokenFlow)
			}
			c, err := NewClient(
				ClientOptWriter(io.Discard),
				ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
				ClientOptContainersConfig(true),
				ClientOptBasicAuthAllHosts("user", "pass"),
				ClientOptPlainHTTP(),
				withRegistriesConfigPath(writeRegistriesConf(t, conf)),
			)
			require.NoError(t, err)

			reg, err := c.newRegistry(host)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			authClient, ok := reg.Client.(*auth.Client)
			require.True(t, ok)
			resp, err := doBearerRequest(t, authClient, server)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Equal(t, tt.wantMethods, *methods)
		})
	}
}

// Verifies that the authorizer built for a custom HTTP client also fetches
// bearer tokens with the distribution spec GET.
func TestNewClient_CustomHTTPClientTokenFlow(t *testing.T) {
	t.Parallel()

	server, methods := newBearerRegistry(t, http.StatusOK)
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptHTTPClient(&http.Client{}),
		ClientOptBasicAuthAllHosts("user", "pass"),
	)
	require.NoError(t, err)

	resp, err := doBearerRequest(t, c.authorizer, server)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, []string{http.MethodGet}, *methods)
}

// Verifies that login resolves registries.conf through oras-go, as pull and
// push do, so settings that Helm does not parse itself (such as blocked realm
// prefixes) apply, and that host-only logins drop the placeholder repository.
func TestLoginProperties(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		conf        string
		ref         string
		wantRef     properties.Reference
		wantBlocked []netip.Prefix
		wantErr     string
	}{
		{
			name:        "blocked realm prefixes apply",
			conf:        "[[registry]]\nprefix = \"realm.example.test\"\nblocked-realm-prefixes = [\"10.0.0.0/8\"]\n",
			ref:         "realm.example.test",
			wantRef:     properties.Reference{Registry: "realm.example.test"},
			wantBlocked: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		},
		{
			name:    "host rewrite",
			conf:    "[[registry]]\nprefix = \"alias.example.test\"\nlocation = \"canonical.example.test\"\n",
			ref:     "alias.example.test",
			wantRef: properties.Reference{Registry: "canonical.example.test"},
		},
		{
			name:    "host rewrite to a namespace",
			conf:    "[[registry]]\nprefix = \"alias.example.test\"\nlocation = \"canonical.example.test/team\"\n",
			ref:     "alias.example.test",
			wantRef: properties.Reference{Registry: "canonical.example.test", Repository: "team"},
		},
		{
			name:    "namespaced login through a host rewrite",
			conf:    "[[registry]]\nprefix = \"alias.example.test\"\nlocation = \"canonical.example.test\"\n",
			ref:     "alias.example.test/team",
			wantRef: properties.Reference{Registry: "canonical.example.test", Repository: "team"},
		},
		{
			name:    "rule for the placeholder repository is rejected",
			conf:    "[[registry]]\nprefix = \"conflict.example.test/" + loginPlaceholderRepository + "\"\ninsecure = true\n",
			ref:     "conflict.example.test",
			wantErr: "which Helm uses to look up the settings",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, err := NewClient(
				ClientOptWriter(io.Discard),
				ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
				ClientOptContainersConfig(true),
				withRegistriesConfigPath(writeRegistriesConf(t, tt.conf)),
			)
			require.NoError(t, err)

			props, err := c.loginProperties(tt.ref)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantRef, props.Reference)
			require.Equal(t, properties.Reference{}, props.Source)
			if tt.wantBlocked != nil {
				require.Equal(t, tt.wantBlocked, props.Attributes.BlockedRealmPrefixes)
			}

			reg, err := c.newRegistry(tt.ref)
			require.NoError(t, err)
			require.Equal(t, tt.wantRef, reg.Reference)
		})
	}
}

func TestNewPolicyEvaluator_SignatureVerification(t *testing.T) {
	t.Parallel()

	configs := &remoteconfig.Configs{
		PolicyConfig: policy.NewPolicy().SetDefault(&policy.PRSignedBy{KeyType: "GPGKeys", KeyData: "unused"}),
		RegistriesDConfig: &remoteconfig.RegistriesDConfig{
			DefaultDocker: &remoteconfig.RegistriesDDockerConfig{Lookaside: "file://" + t.TempDir()},
		},
	}
	image := policy.ImageReference{
		Transport: policy.TransportNameDocker,
		Scope:     "example.test/charts/mychart",
		Reference: "example.test/charts/mychart@sha256:" + strings.Repeat("a", 64),
	}

	t.Run("disabled leaves signedBy unverifiable", func(t *testing.T) {
		t.Parallel()
		eval, err := newPolicyEvaluator(configs, false)
		require.NoError(t, err)
		_, err = eval.IsImageAllowed(context.Background(), image)
		require.ErrorContains(t, err, "requires a SignedByVerifier")
	})

	t.Run("enabled installs a registries.d verifier", func(t *testing.T) {
		t.Parallel()
		eval, err := newPolicyEvaluator(configs, true)
		require.NoError(t, err)
		allowed, err := eval.IsImageAllowed(context.Background(), image)
		require.False(t, allowed, "an unsigned image must not be allowed")
		if err != nil {
			require.NotContains(t, err.Error(), "requires a SignedByVerifier")
		}
	})
}

func TestLogin_PathScopedLocationRewrite(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	canonicalHost := strings.TrimPrefix(srv.URL, "http://")
	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptContainersConfig(true),
		withRegistriesConfigPath(writeRegistriesConf(t, fmt.Sprintf(
			"[[registry]]\nprefix = %q\nlocation = %q\n", "alias.example.test/team", canonicalHost+"/org",
		))),
	)
	require.NoError(t, err)

	require.NoError(t, c.Login("alias.example.test/team", LoginOptPlainText(true), LoginOptBasicAuth("u", "p")))

	// Credential must be stored under the rewritten namespace.
	cred, err := c.credentialsStore.Get(context.Background(), canonicalHost+"/org")
	require.NoError(t, err)
	require.Equal(t, "u", cred.Username)

	// Logout with the same alias path must remove the rewritten credential.
	require.NoError(t, c.Logout("alias.example.test/team"))
	cred, err = c.credentialsStore.Get(context.Background(), canonicalHost+"/org")
	require.NoError(t, err)
	require.Equal(t, credentials.EmptyCredential, cred)
}

func TestLogin_PathScopedBlockedRegistry(t *testing.T) {
	t.Parallel()

	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptContainersConfig(true),
		withRegistriesConfigPath(writeRegistriesConf(t, "[[registry]]\nprefix = \"blocked.example.test/team\"\nblocked = true\n")),
	)
	require.NoError(t, err)

	err = c.Login("blocked.example.test/team", LoginOptBasicAuth("u", "p"))
	require.ErrorIs(t, err, remoteconfig.ErrRegistryBlocked)
}

type unsupportedTransport struct{}

func (unsupportedTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("unexpected request")
}

// Verifies that a LoginOption that cannot apply its TLS settings makes Login
// return an error, rather than panic, before any request is made.
func TestLogin_TLSOptionErrors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	badCA := filepath.Join(dir, "ca.crt")
	require.NoError(t, os.WriteFile(badCA, []byte("not a certificate"), 0o600))
	missing := filepath.Join(dir, "missing")

	tests := []struct {
		name       string
		clientOpts []ClientOption
		loginOpts  []LoginOption
		wantErr    string
	}{
		{
			name:      "missing client certificate",
			loginOpts: []LoginOption{LoginOptTLSClientConfig(missing+".crt", missing+".key", "")},
			wantErr:   "loading client certificate",
		},
		{
			name:      "missing CA file",
			loginOpts: []LoginOption{LoginOptTLSClientConfig("", "", missing)},
			wantErr:   "reading CA file",
		},
		{
			name:      "unparsable CA file",
			loginOpts: []LoginOption{LoginOptTLSClientConfig("", "", badCA)},
			wantErr:   "unable to parse CA file",
		},
		{
			name:       "TLS files with an unsupported transport",
			clientOpts: []ClientOption{ClientOptHTTPClient(&http.Client{Transport: unsupportedTransport{}})},
			loginOpts:  []LoginOption{LoginOptTLSClientConfig(tlsCert, tlsKey, tlsCA)},
			wantErr:    "unable to access TLS client configuration",
		},
		{
			name:       "TLS config with an unsupported transport",
			clientOpts: []ClientOption{ClientOptHTTPClient(&http.Client{Transport: unsupportedTransport{}})},
			loginOpts:  []LoginOption{LoginOptTLSClientConfigFromConfig(&tls.Config{})},
			wantErr:    "unable to access TLS client configuration",
		},
		{
			name: "first error is kept",
			loginOpts: []LoginOption{
				LoginOptTLSClientConfig("", "", missing),
				LoginOptTLSClientConfig("", "", badCA),
			},
			wantErr: "reading CA file",
		},
		{
			name:      "valid client certificate with an unparsable CA file",
			loginOpts: []LoginOption{LoginOptTLSClientConfig(tlsCert, tlsKey, badCA)},
			wantErr:   "unable to parse CA file",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			opts := append([]ClientOption{
				ClientOptWriter(io.Discard),
				ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
			}, tt.clientOpts...)
			c, err := NewClient(opts...)
			require.NoError(t, err)

			loginOpts := append([]LoginOption{LoginOptBasicAuth("u", "p")}, tt.loginOpts...)
			require.ErrorContains(t, c.Login("registry.example.test", loginOpts...), tt.wantErr)

			// A failed option leaves the client as it was, so later
			// operations do not pick up settings that could not be applied.
			require.Empty(t, c.tls.certFile)
			require.Empty(t, c.tls.keyFile)
			require.Empty(t, c.tls.caFile)
			if tlsConfig, err := ensureTLSConfig(c.authorizer, nil); err == nil {
				require.Empty(t, tlsConfig.Certificates)
				require.Nil(t, tlsConfig.RootCAs)
			}
		})
	}
}

// Verifies that login reads certs.d the way pull and push do: by the host the
// client connects to, and failing rather than skipping certificates it could
// not look up. An unparsable CA file shows which directory was read, because
// the builder loads it when the registry is created.
func TestNewRegistry_CertsDir(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		certDir string // certs.d subdirectory holding an unparsable ca.crt
		host    string
		wantErr string
	}{
		{"invalid host is rejected", "bad[host", "bad[host", "invalid registry"},
		{"docker.io reads the registry-1.docker.io directory", "registry-1.docker.io", "docker.io", "failed to parse CA certificate"},
		{"docker.io does not read the docker.io directory", "docker.io", "docker.io", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			certsDir := t.TempDir()
			if tt.certDir != "" {
				hostDir := filepath.Join(certsDir, tt.certDir)
				require.NoError(t, os.MkdirAll(hostDir, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(hostDir, "ca.crt"), []byte("not a certificate"), 0o600))
			}

			c, err := NewClient(
				ClientOptWriter(io.Discard),
				ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
				ClientOptContainersConfig(true),
				withRegistriesConfigPath(filepath.Join(t.TempDir(), "registries.conf")),
			)
			require.NoError(t, err)
			c.containers.configs.CertsDirPaths = []string{certsDir}

			_, err = c.newRegistry(tt.host)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestNewClient_DisableCache(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		enableCache bool
		wantCache   bool
	}{
		{name: "enabled", enableCache: true, wantCache: true},
		{name: "disabled", enableCache: false, wantCache: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, err := NewClient(
				ClientOptWriter(io.Discard),
				ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
				ClientOptEnableCache(tt.enableCache),
			)
			require.NoError(t, err)

			authClient, err := c.builder.Build(properties.NewRegistryFromReference(properties.Reference{
				Registry:   "cache.example.test",
				Repository: "charts/mychart",
			}))
			require.NoError(t, err)
			require.Equal(t, tt.wantCache, authClient.Cache != nil)

			// A client is built per operation, so the cache must be shared for
			// tokens to be reused across operations.
			other, err := c.builder.Build(properties.NewRegistryFromReference(properties.Reference{
				Registry:   "cache.example.test",
				Repository: "charts/other",
			}))
			require.NoError(t, err)
			require.Equal(t, authClient.Cache, other.Cache)
		})
	}
}

// Verifies that LoginOptBasicAuth applies only to the login, so a reused
// client does not send that credential to another registry.
func TestLogin_BasicAuthDoesNotLeak(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
	)
	require.NoError(t, err)

	require.NoError(t, c.Login(host, LoginOptPlainText(true), LoginOptBasicAuth("u", "p")))
	require.Empty(t, c.username)
	require.Empty(t, c.password)

	props := properties.NewRegistryFromReference(properties.Reference{
		Registry:   "other.example.test",
		Repository: "charts/mychart",
	})
	c.applyOverrides(props)
	require.Equal(t, credentials.EmptyCredential, props.Credential)
}

// Verifies that a login target carrying a tag or digest is rejected rather
// than stored under the target with the tag removed.
func TestLogin_RejectsTagAndDigest(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	for _, target := range []string{
		host + "/team:latest",
		host + "/team@sha256:" + strings.Repeat("a", 64),
	} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			credFile := filepath.Join(t.TempDir(), "config.json")
			require.NoError(t, os.WriteFile(credFile, []byte(`{"auths":{"_sentinel_":{}}}`), 0o600))
			c, err := NewClient(
				ClientOptWriter(io.Discard),
				ClientOptCredentialsFile(credFile),
			)
			require.NoError(t, err)

			err = c.Login(target, LoginOptPlainText(true), LoginOptBasicAuth("u", "p"))
			require.ErrorContains(t, err, "must not include a tag or digest")

			data, err := os.ReadFile(credFile)
			require.NoError(t, err)
			require.NotContains(t, string(data), host)
		})
	}
}

func TestNewClient_InvalidConfigDeferred(t *testing.T) {
	t.Parallel()

	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptContainersConfig(true),
		withRegistriesConfigPath(writeRegistriesConf(t, "[[registry]\nnot valid toml")),
	)
	require.NoError(t, err, "an unparsable config file must not fail NewClient")

	_, err = c.Tags("example.test/charts/mychart")
	require.ErrorContains(t, err, "failed to load registry configurations")

	err = c.Login("example.test", LoginOptBasicAuth("u", "p"))
	require.ErrorContains(t, err, "failed to load registry configurations")

	err = c.Logout("example.test")
	require.ErrorContains(t, err, "failed to load registry configurations")
}

func TestNewClient_ContainersConfigDisabled(t *testing.T) {
	t.Parallel()

	policyPath := filepath.Join(t.TempDir(), "policy.json")
	require.NoError(t, os.WriteFile(policyPath, []byte(`{"default":[{"type":"reject"}]}`), 0o600))

	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptPolicyEnforcement(true),
		withRegistriesConfigPath(writeRegistriesConf(t, "[[registry]\nnot valid toml")),
		withPolicyJSONPath(policyPath),
	)
	require.NoError(t, err)
	require.Nil(t, c.containers, "config files must not be read when disabled")
	require.Nil(t, c.policyEvaluator(), "policy must not be enforced when disabled")
	require.Nil(t, c.builder.PolicyEvaluator, "policy must not be enforced when disabled")
}

func TestNewClient_PolicyEnforcement(t *testing.T) {
	t.Parallel()

	policyPath := filepath.Join(t.TempDir(), "policy.json")
	require.NoError(t, os.WriteFile(policyPath, []byte(`{"default":[{"type":"reject"}]}`), 0o600))

	tests := []struct {
		name          string
		options       []ClientOption
		wantEvaluator bool
	}{
		{name: "not enforced by default", wantEvaluator: false},
		{name: "enforced when enabled", options: []ClientOption{ClientOptPolicyEnforcement(true)}, wantEvaluator: true},
		{name: "enforced with signature verification", options: []ClientOption{ClientOptSignatureVerification(true)}, wantEvaluator: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			options := append([]ClientOption{
				ClientOptWriter(io.Discard),
				ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
				ClientOptContainersConfig(true),
				withPolicyJSONPath(policyPath),
			}, tt.options...)
			c, err := NewClient(options...)
			require.NoError(t, err)

			require.Equal(t, tt.wantEvaluator, c.policyEvaluator() != nil)
			require.Equal(t, tt.wantEvaluator, c.builder.PolicyEvaluator != nil)
		})
	}
}

func TestClientOptTLSClientConfig(t *testing.T) {
	t.Parallel()

	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptTLSClientConfig("client.crt", "client.key", "ca.crt"),
		ClientOptInsecureSkipVerifyTLS(true),
	)
	require.NoError(t, err)
	require.False(t, c.customHTTPClient, "TLS options must keep the config-driven path")

	props := properties.NewRegistryFromReference(properties.Reference{Registry: "tls.example.test"})
	c.applyOverrides(props)
	require.Equal(t, "client.crt", props.Transport.Cert)
	require.Equal(t, "client.key", props.Transport.Key)
	require.Equal(t, "ca.crt", props.Transport.CACert, "the CA file replaces the system roots")
	require.NotContains(t, props.Transport.CACerts, "ca.crt")
	require.True(t, props.Transport.Insecure)
}

func TestClientOptTLSClientConfig_CertWithoutKey(t *testing.T) {
	t.Parallel()

	c, err := NewClient(
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(filepath.Join(t.TempDir(), "config.json")),
		ClientOptTLSClientConfig("client.crt", "", ""),
	)
	require.NoError(t, err)
	require.Empty(t, c.tls.certFile)
	require.Empty(t, c.tls.keyFile)
}
