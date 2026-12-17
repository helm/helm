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

package cmd

import (
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/distribution/distribution/v3/configuration"
	"github.com/distribution/distribution/v3/registry"
	_ "github.com/distribution/distribution/v3/registry/auth/htpasswd"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/inmemory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"sigs.k8s.io/yaml"

	"helm.sh/helm/v4/pkg/chart/v2/loader"
	helmregistry "helm.sh/helm/v4/pkg/registry"
	"helm.sh/helm/v4/pkg/repo/v1"
	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

// basicAuth returns the value of the Authorization header that carries the
// credentials of user.
func basicAuth(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

// forget drops every recorded request.
func (c *authCapture) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.auths = nil
}

// saw reports whether a request carried the given Authorization header.
func (c *authCapture) saw(authorization string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Contains(c.auths, authorization)
}

// ociCredsFixture is two registries, for the tests of where the credentials
// of a chart repository hosted in an OCI registry are sent.
//
// Registry A holds the index artifact. Its login is userA with passA, given
// on the command line. Registry B holds the chart that the index lists, by
// its absolute URL. Its login is userB with passB, which is stored in the
// registry config. B is reached through a proxy that records the
// Authorization header of every request it receives.
type ociCredsFixture struct {
	a        *repotest.OCIServer
	indexRef string
	userA    string
	passA    string
	userB    string
	passB    string
	b        *authCapture
	// registryConfig is the registry config that holds the login of B.
	registryConfig string
}

func newOCICredsFixture(t *testing.T) *ociCredsFixture {
	t.Helper()

	f := &ociCredsFixture{
		userA: "userA",
		passA: "passA",
		userB: "userB",
		passB: "passB",
	}

	// A holds an index only. Its Run pushes a chart, which is not used.
	f.a = newOCIServerWithCredentials(t, f.userA, f.passA)
	b := newOCIServerWithCredentials(t, f.userB, f.passB)
	proxyHost, capture := newCredentialCapturingProxy(t, b.RegistryURL)
	f.b = capture

	// The index lists the chart on B. It lists no digest: these tests are
	// about the credentials, not the content.
	c, err := loader.Load(ociChartArchive)
	require.NoError(t, err)
	index := repo.NewIndexFile()
	require.NoError(t, index.MustAdd(c.Metadata, "", "oci://"+proxyHost+"/u/ocitestuser", ""))

	data, err := yaml.Marshal(index)
	require.NoError(t, err)
	indexRef := f.a.RegistryURL + "/" + ociIndexRef + ":latest"
	_, err = f.a.Client.PushRepositoryIndex(data, indexRef)
	require.NoError(t, err, "pushing the index to registry A")
	f.indexRef = "oci://" + indexRef

	// The login of B is stored in the registry config, as "helm registry
	// login" stores it.
	f.registryConfig = filepath.Join(t.TempDir(), "config.json")
	client, err := helmregistry.NewClient(helmregistry.ClientOptCredentialsFile(f.registryConfig))
	require.NoError(t, err)
	require.NoError(t, client.Login(proxyHost,
		helmregistry.LoginOptBasicAuth(f.userB, f.passB),
		helmregistry.LoginOptInsecure(true),
		helmregistry.LoginOptPlainText(true)),
		"storing the login of registry B")

	// The login checks its credentials with a request to B, which the proxy
	// recorded. Only what the commands send is of interest.
	f.b.forget()

	return f
}

// newOCIServerWithCredentials starts an OCI registry that accepts the login of
// username with password. It is reached over plain HTTP. Its Run pushes
// u/ocitestuser/oci-dependent-chart:0.1.0.
//
// repotest.NewOCIServer has one pair of credentials for every registry that
// it starts. A test of credentials that cross from one registry to another
// needs two registries whose credentials differ.
func newOCIServerWithCredentials(t *testing.T, username, password string) *repotest.OCIServer {
	t.Helper()

	dir := t.TempDir()
	copyFixtureChart(t, dir, "oci-dependent-chart-0.1.0.tgz")

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	require.NoError(t, err)
	htpasswd := filepath.Join(dir, "htpasswd")
	require.NoError(t, os.WriteFile(htpasswd, fmt.Appendf(nil, "%s:%s\n", username, string(hash)), 0o644))

	var listenConfig net.ListenConfig
	ln, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	config := &configuration.Configuration{}
	config.HTTP.Addr = addr
	config.Storage = map[string]configuration.Parameters{"inmemory": map[string]any{}}
	config.Auth = configuration.Auth{
		"htpasswd": configuration.Parameters{
			"realm": "localhost",
			"path":  htpasswd,
		},
	}

	r, err := registry.NewRegistry(t.Context(), config)
	require.NoError(t, err)

	srv := &repotest.OCIServer{
		Registry:     r,
		RegistryURL:  addr,
		Dir:          dir,
		TestUsername: username,
		TestPassword: password,
	}
	srv.Run(t)
	t.Cleanup(func() { stopOCIRegistry(t, srv) })
	return srv
}

// TestOCIIndex_RepoChart_CredsScoped reads a chart through a repository that
// was added with credentials for its own registry. The chart is on another
// registry, which must receive its own stored credentials, and never those
// of the repository.
func TestOCIIndex_RepoChart_CredsScoped(t *testing.T) {
	defer resetEnv()()

	f := newOCICredsFixture(t)
	dir := t.TempDir()

	flags := fmt.Sprintf("--plain-http --username %s --password %s", f.userA, f.passA)
	_, out, err := executeActionCommand(ociRepoAdd("platform", f.indexRef, dir, flags))
	require.NoError(t, err, out)

	cmd := fmt.Sprintf("template demo platform/oci-dependent-chart --plain-http --registry-config %s %s",
		f.registryConfig, ociRepoFilesFlags(dir))
	_, out, err = executeActionCommand(cmd)
	require.NoError(t, err, out)

	assert.True(t, f.b.saw(basicAuth(f.userB, f.passB)), "registry B did not receive its own credentials")
	assert.False(t, f.b.saw(basicAuth(f.userA, f.passA)), "registry B received the credentials of registry A")
}

// TestOCIIndex_RepoChart_PassCredentialsAll is the same with a repository
// that was added with --pass-credentials-all. The credentials of the
// repository are offered to the other registry, which has its own and rejects
// them. They take the place of the stored credentials on every registry.
func TestOCIIndex_RepoChart_PassCredentialsAll(t *testing.T) {
	defer resetEnv()()

	f := newOCICredsFixture(t)
	dir := t.TempDir()

	flags := fmt.Sprintf("--plain-http --pass-credentials-all --username %s --password %s", f.userA, f.passA)
	_, out, err := executeActionCommand(ociRepoAdd("platform", f.indexRef, dir, flags))
	require.NoError(t, err, out)

	cmd := fmt.Sprintf("template demo platform/oci-dependent-chart --plain-http --registry-config %s %s",
		f.registryConfig, ociRepoFilesFlags(dir))
	_, out, err = executeActionCommand(cmd)
	require.Error(t, err, "registry B accepted credentials that are not its own:\n%s", out)

	assert.True(t, f.b.saw(basicAuth(f.userA, f.passA)), "--pass-credentials-all did not offer the credentials to registry B")
	assert.False(t, f.b.saw(basicAuth(f.userB, f.passB)), "registry B received its stored credentials although they were replaced")
}

// TestOCIIndex_RepoFlag_CredsScoped reads a chart through --repo, with
// credentials for the registry of the repository on the command line. The
// chart is on another registry, which must receive its own stored
// credentials, and never those given on the command line.
func TestOCIIndex_RepoFlag_CredsScoped(t *testing.T) {
	defer resetEnv()()

	f := newOCICredsFixture(t)

	cmd := fmt.Sprintf("template demo oci-dependent-chart --repo %s --plain-http --username %s --password %s --registry-config %s %s",
		f.indexRef, f.userA, f.passA, f.registryConfig, ociRepoFilesFlags(t.TempDir()))
	_, out, err := executeActionCommand(cmd)
	require.NoError(t, err, out)

	assert.True(t, f.b.saw(basicAuth(f.userB, f.passB)), "registry B did not receive its own credentials")
	assert.False(t, f.b.saw(basicAuth(f.userA, f.passA)), "registry B received the credentials given for the repository")
}

// TestOCIIndex_RepoFlag_PassCredentialsAll is the same with
// --pass-credentials-all. The credentials given on the command line are
// offered to the other registry, which rejects them.
func TestOCIIndex_RepoFlag_PassCredentialsAll(t *testing.T) {
	defer resetEnv()()

	f := newOCICredsFixture(t)

	cmd := fmt.Sprintf("template demo oci-dependent-chart --repo %s --plain-http --pass-credentials-all --username %s --password %s --registry-config %s %s",
		f.indexRef, f.userA, f.passA, f.registryConfig, ociRepoFilesFlags(t.TempDir()))
	_, out, err := executeActionCommand(cmd)
	require.Error(t, err, "registry B accepted credentials that are not its own:\n%s", out)

	assert.True(t, f.b.saw(basicAuth(f.userA, f.passA)), "--pass-credentials-all did not offer the credentials to registry B")
	assert.False(t, f.b.saw(basicAuth(f.userB, f.passB)), "registry B received its stored credentials although they were replaced")
}
