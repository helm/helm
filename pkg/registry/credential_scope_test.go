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
	"path/filepath"
	"testing"

	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newScopedTestClient builds a Client with a fresh, empty credentials file so
// tests can populate the store directly without going through Login (which
// would also perform a network ping).
func newScopedTestClient(t *testing.T, opts ...ClientOption) *Client {
	t.Helper()
	credFile := filepath.Join(t.TempDir(), "config.json")
	allOpts := append([]ClientOption{
		ClientOptWriter(io.Discard),
		ClientOptCredentialsFile(credFile),
	}, opts...)
	c, err := NewClient(allOpts...)
	require.NoError(t, err, "NewClient error")
	require.NotNil(t, c.authorizer)
	require.NotNil(t, c.authorizer.CredentialFunc, "authorizer.CredentialFunc must be set")
	return c
}

// TestNewClient_ScopedCredential_MatchesOnlyNamedHost is the direct
// regression test for the defect: an ad-hoc credential set via
// ClientOptBasicAuthForHost must be returned only for the host it was scoped
// to, and EmptyCredential for every other host -- including a host an
// attacker-controlled chart might name.
func TestNewClient_ScopedCredential_MatchesOnlyNamedHost(t *testing.T) {
	t.Parallel()

	c := newScopedTestClient(t, ClientOptBasicAuthForHost("trusted.example.com", "user", "pass"))
	ctx := t.Context()

	cred, err := c.authorizer.CredentialFunc(ctx, properties.Resource{Registry: "trusted.example.com"})
	require.NoError(t, err)
	assert.Equal(t, credentials.Credential{Username: "user", Password: "pass"}, cred)

	cred, err = c.authorizer.CredentialFunc(ctx, properties.Resource{Registry: "attacker.example.com"})
	require.NoError(t, err)
	assert.Equal(t, credentials.EmptyCredential, cred, "credential must not be offered to a host other than the one it was scoped to")
}

// TestNewClient_ScopedCredential_FallsBackToStore pins the (c) improvement:
// an ad-hoc credential scoped to host A must not disable the credentials
// store for host B. This would fail against the pre-fix if/else, which
// disabled the store entirely whenever ad-hoc credentials were supplied.
func TestNewClient_ScopedCredential_FallsBackToStore(t *testing.T) {
	t.Parallel()

	c := newScopedTestClient(t, ClientOptBasicAuthForHost("host-a.example.com", "a-user", "a-pass"))
	ctx := t.Context()

	storedCred := credentials.Credential{Username: "b-user", Password: "b-pass"}
	require.NoError(t, c.credentialsStore.Put(ctx, "host-b.example.com", storedCred))

	credA, err := c.authorizer.CredentialFunc(ctx, properties.Resource{Registry: "host-a.example.com"})
	require.NoError(t, err)
	assert.Equal(t, credentials.Credential{Username: "a-user", Password: "a-pass"}, credA)

	credB, err := c.authorizer.CredentialFunc(ctx, properties.Resource{Registry: "host-b.example.com"})
	require.NoError(t, err)
	assert.Equal(t, storedCred, credB, "host B must still get its store-backed credential")
}

// TestNewClient_ScopedCredential_DockerIOAlias confirms that scoping to
// "docker.io" matches the "registry-1.docker.io" host ORAS actually presents
// to the callback, per credentials.StaticCredentialFunc's normalisation.
func TestNewClient_ScopedCredential_DockerIOAlias(t *testing.T) {
	t.Parallel()

	c := newScopedTestClient(t, ClientOptBasicAuthForHost("docker.io", "user", "pass"))
	ctx := t.Context()

	cred, err := c.authorizer.CredentialFunc(ctx, properties.Resource{Registry: "registry-1.docker.io"})
	require.NoError(t, err)
	assert.Equal(t, credentials.Credential{Username: "user", Password: "pass"}, cred)
}

// TestNewClient_ScopedCredential_PortSensitive matches the HTTP getter's
// stated intent (scheme+host+port): a scope naming one port must not answer
// for a request against a different port on the same host.
func TestNewClient_ScopedCredential_PortSensitive(t *testing.T) {
	t.Parallel()

	c := newScopedTestClient(t, ClientOptBasicAuthForHost("registry.example.com:5000", "user", "pass"))
	ctx := t.Context()

	cred, err := c.authorizer.CredentialFunc(ctx, properties.Resource{Registry: "registry.example.com:5001"})
	require.NoError(t, err)
	assert.Equal(t, credentials.EmptyCredential, cred)
}

// TestNewClient_ScopedCredential_EmptyScopeMatchesNothing pins the
// fail-closed property that rules out ever giving the empty string a
// sentinel meaning: an empty host derivation must authenticate to nothing,
// not to everything. Every host ORAS could actually present is checked here;
// the hostport=="" case is deliberately not, since credentials.StaticCredentialFunc("")
// does match an empty hostport by simple string equality -- a case that is
// unreachable in practice because ORAS never calls the credential callback
// with an empty host.
func TestNewClient_ScopedCredential_EmptyScopeMatchesNothing(t *testing.T) {
	t.Parallel()

	c := newScopedTestClient(t, ClientOptBasicAuthForHost("", "user", "pass"))
	ctx := t.Context()

	for _, host := range []string{"attacker.example.com", "trusted.example.com", "registry-1.docker.io"} {
		cred, err := c.authorizer.CredentialFunc(ctx, properties.Resource{Registry: host})
		require.NoError(t, err)
		// Compare against the ad-hoc credential, not EmptyCredential: hosts the
		// scope does not answer for fall back to the credentials store, which
		// includes the host's Docker config (CI runners are logged in to
		// Docker Hub, so registry-1.docker.io gets a credential from there).
		assert.NotEqualf(t, credentials.Credential{Username: "user", Password: "pass"}, cred, "host %q must not receive the ad-hoc credential from an empty scope", host)
	}
}

// TestNewClient_AllHosts_BypassesStore documents the deliberate (j)
// exception: under ClientOptBasicAuthAllHosts the credential is offered to
// every host, and the credentials store is not consulted at all -- even for
// a host that has its own store entry.
func TestNewClient_AllHosts_BypassesStore(t *testing.T) {
	t.Parallel()

	c := newScopedTestClient(t, ClientOptBasicAuthAllHosts("user", "pass"))
	ctx := t.Context()

	storedCred := credentials.Credential{Username: "store-user", Password: "store-pass"}
	require.NoError(t, c.credentialsStore.Put(ctx, "has-a-store-entry.example.com", storedCred))

	cred, err := c.authorizer.CredentialFunc(ctx, properties.Resource{Registry: "unrelated.example.com"})
	require.NoError(t, err)
	assert.Equal(t, credentials.Credential{Username: "user", Password: "pass"}, cred, "all-hosts credential must be offered to any host")

	cred, err = c.authorizer.CredentialFunc(ctx, properties.Resource{Registry: "has-a-store-entry.example.com"})
	require.NoError(t, err)
	assert.Equal(t, credentials.Credential{Username: "user", Password: "pass"}, cred, "all-hosts must win over a store entry, not merge with it")
}

// TestClientOptBasicAuth_DeprecatedEquivalentToAllHosts asserts that the
// deprecated ClientOptBasicAuth behaves exactly like
// ClientOptBasicAuthAllHosts, rather than restating the all-hosts
// expectations, so the //go:fix inline wrapper cannot silently drift from
// what it promises to be equivalent to.
func TestClientOptBasicAuth_DeprecatedEquivalentToAllHosts(t *testing.T) {
	t.Parallel()

	deprecated := newScopedTestClient(t, ClientOptBasicAuth("user", "pass"))
	allHosts := newScopedTestClient(t, ClientOptBasicAuthAllHosts("user", "pass"))
	ctx := t.Context()

	for _, host := range []string{"", "registry-1.docker.io", "anything.example.com"} {
		wantCred, wantErr := allHosts.authorizer.CredentialFunc(ctx, properties.Resource{Registry: host})
		gotCred, gotErr := deprecated.authorizer.CredentialFunc(ctx, properties.Resource{Registry: host})
		assert.Equal(t, wantErr, gotErr, "host %q", host)
		assert.Equal(t, wantCred, gotCred, "host %q", host)
	}
	assert.Equal(t, allHosts.username, deprecated.username)
	assert.Equal(t, allHosts.password, deprecated.password)
	assert.Equal(t, allHosts.adHocCredentialRegistryScope, deprecated.adHocCredentialRegistryScope)
}

// TestClientOptBasicAuthVariants_SetUsernamePassword ensures all three
// options set client.username/client.password identically, so a following
// Login stores the right credential regardless of which option built the
// client -- Login must not depend on which one the caller picked.
func TestClientOptBasicAuthVariants_SetUsernamePassword(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		opt  ClientOption
	}{
		{"ForHost", ClientOptBasicAuthForHost("host.example.com", "user", "pass")},
		{"AllHosts", ClientOptBasicAuthAllHosts("user", "pass")},
		{"Deprecated", ClientOptBasicAuth("user", "pass")}, //nolint:govet // SA1019: testing the deprecated wrapper itself.
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newScopedTestClient(t, tt.opt)
			assert.Equal(t, "user", c.username)
			assert.Equal(t, "pass", c.password)
		})
	}
}

// TestLogin_RejectsEmptyCredential pins the guard added to Login: it must
// refuse to store an empty credential rather than silently succeeding with
// one, which would otherwise be indistinguishable from "logged out".
func TestLogin_RejectsEmptyCredential(t *testing.T) {
	t.Parallel()

	c := newScopedTestClient(t)
	err := c.Login("registry.example.com", LoginOptPlainText(true))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no username/password credential set")
}

// The tests above cover the authorizer used with a custom HTTP client. The
// tests below cover the default, config-driven path, where the ad-hoc
// credential reaches the registry through applyOverrides.

// TestApplyOverrides_ScopedCredential_MatchesOnlyNamedHost is the
// config-driven counterpart of
// TestNewClient_ScopedCredential_MatchesOnlyNamedHost: a registry named by a
// chart dependency must not receive the scoped credential.
func TestApplyOverrides_ScopedCredential_MatchesOnlyNamedHost(t *testing.T) {
	t.Parallel()

	c := newScopedTestClient(t, ClientOptBasicAuthForHost("trusted.example.com", "user", "pass"))
	require.False(t, c.customHTTPClient)

	props := properties.NewRegistryFromReference(properties.Reference{Registry: "trusted.example.com", Repository: "charts/app"})
	c.applyOverrides(props)
	assert.Equal(t, credentials.Credential{Username: "user", Password: "pass"}, props.Credential)

	props = properties.NewRegistryFromReference(properties.Reference{Registry: "attacker.example.com", Repository: "charts/app"})
	c.applyOverrides(props)
	assert.Equal(t, credentials.EmptyCredential, props.Credential, "credential must not be offered to a host other than the one it was scoped to")
}

// TestApplyOverrides_ScopedCredential_PortAndDockerIO checks the config path
// matches hosts the same way credentials.StaticCredentialFunc does.
func TestApplyOverrides_ScopedCredential_PortAndDockerIO(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		scope    string
		registry string
		want     bool
	}{
		{"same port", "registry.example.com:5000", "registry.example.com:5000", true},
		{"different port", "registry.example.com:5000", "registry.example.com:5001", false},
		{"docker.io alias", "docker.io", "registry-1.docker.io", true},
		{"docker.io scope and reference", "docker.io", "docker.io", true},
		{"empty scope", "", "trusted.example.com", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newScopedTestClient(t, ClientOptBasicAuthForHost(tt.scope, "user", "pass"))
			props := properties.NewRegistryFromReference(properties.Reference{Registry: tt.registry, Repository: "app"})
			c.applyOverrides(props)
			assert.Equal(t, tt.want, props.Credential != credentials.EmptyCredential)
		})
	}
}

// TestApplyOverrides_ScopedCredential_RegistriesConfRewrite checks that a
// credential scoped to the registry the operator named still applies after
// registries.conf rewrites that registry to another location.
func TestApplyOverrides_ScopedCredential_RegistriesConfRewrite(t *testing.T) {
	t.Parallel()

	c := newScopedTestClient(t, ClientOptBasicAuthForHost("alias.example.com", "user", "pass"))
	props := properties.NewRegistryFromReference(properties.Reference{Registry: "real.example.com", Repository: "charts/app"})
	props.Source = properties.Reference{Registry: "alias.example.com", Repository: "charts/app"}
	c.applyOverrides(props)
	assert.Equal(t, credentials.Credential{Username: "user", Password: "pass"}, props.Credential)
}

// TestApplyOverrides_AllHosts documents that unscoped credentials apply to
// every registry on the config-driven path, as they do for the authorizer.
func TestApplyOverrides_AllHosts(t *testing.T) {
	t.Parallel()

	c := newScopedTestClient(t, ClientOptBasicAuthAllHosts("user", "pass"))
	props := properties.NewRegistryFromReference(properties.Reference{Registry: "anything.example.com", Repository: "app"})
	c.applyOverrides(props)
	assert.Equal(t, credentials.Credential{Username: "user", Password: "pass"}, props.Credential)
}
