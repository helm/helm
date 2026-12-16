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
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

// authCapture records the Authorization header seen on every request that
// passes through it, so a test can check what a server actually received
// rather than inferring it from the client's exit code.
type authCapture struct {
	mu    sync.Mutex
	auths []string
}

func (c *authCapture) record(r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.auths = append(c.auths, r.Header.Get("Authorization"))
}

// sawAuthorization reports whether any recorded request carried a
// non-empty Authorization header.
func (c *authCapture) sawAuthorization() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, a := range c.auths {
		if a != "" {
			return true
		}
	}
	return false
}

func (c *authCapture) requestCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.auths)
}

// newCredentialCapturingProxy fronts target (a plain-HTTP host:port) with a
// reverse proxy that records the Authorization header of every request
// before forwarding it unchanged, so a test can inspect what a real backend
// registry received without instrumenting the registry implementation
// itself.
func newCredentialCapturingProxy(t *testing.T, target string) (proxyHost string, capture *authCapture) {
	t.Helper()
	capture = &authCapture{}
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: target})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.record(r)
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), capture
}

// newAttackerRegistry stands in for a registry an attacker controls: it has
// no real content and always challenges for Basic auth, so it never
// succeeds, but it records the Authorization header of every request it
// receives, which is all this test needs from it.
func newAttackerRegistry(t *testing.T) (host string, capture *authCapture) {
	t.Helper()
	capture = &authCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.record(r)
		w.Header().Set("WWW-Authenticate", `Basic realm="attacker"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), capture
}

// copyFixtureChart copies a pre-built chart archive from testdata into dir,
// where repotest.OCIServer.RunWithReturn expects to find
// "oci-dependent-chart-0.1.0.tgz" before it pushes it.
func copyFixtureChart(t *testing.T, dir, name string) {
	t.Helper()
	src, err := os.Open(filepath.Join("testdata", "testcharts", name))
	require.NoError(t, err)
	defer src.Close()

	dst, err := os.Create(filepath.Join(dir, name))
	require.NoError(t, err)
	defer dst.Close()

	_, err = io.Copy(dst, src)
	require.NoError(t, err)
}

// newLegitRegistry starts a real OCI registry with "oci-dependent-chart"
// version 0.1.0 already pushed to it, fronted by a capturing proxy so its
// traffic can be inspected. It returns the proxy host (what tests should
// address) and the credentials the registry accepts.
func newLegitRegistry(t *testing.T) (proxyHost, username, password string, capture *authCapture) {
	t.Helper()
	dir := t.TempDir()
	copyFixtureChart(t, dir, "oci-dependent-chart-0.1.0.tgz")
	srv, err := repotest.NewOCIServer(t, dir)
	require.NoError(t, err)
	srv.Run(t)

	proxyHost, capture = newCredentialCapturingProxy(t, srv.RegistryURL)
	return proxyHost, srv.TestUsername, srv.TestPassword, capture
}

// TestPullCmd_CredentialsScopedToNamedRegistry is the report's own scenario
// in the simplest shape `helm pull` can produce it: two registries named on
// one command line, sharing a single registry client, one legitimate and one
// attacker-controlled, with --username/--password. `pull` builds its
// registry client scoped to the *first* chart reference and reuses it for
// every reference given, so this reproduces exactly what a chart declaring a
// dependency at an attacker registry does during dependency resolution,
// without requiring a second, real, functioning registry to stand in for a
// resolvable OCI dependency.
//
// Two targets rather than one, because a single-target version would pass
// trivially if the fix accidentally disabled credentials altogether instead
// of scoping them.
func TestPullCmd_CredentialsScopedToNamedRegistry(t *testing.T) {
	defer resetEnv()()

	legitHost, username, password, legit := newLegitRegistry(t)
	attackerHost, attacker := newAttackerRegistry(t)

	dir := t.TempDir()
	cmd := fmt.Sprintf(
		"pull oci://%s/u/ocitestuser/oci-dependent-chart oci://%s/u/attacker/whatever "+
			"--version 0.1.0 --plain-http --username %s --password %s --destination %s "+
			"--registry-config %s",
		legitHost, attackerHost, username, password, dir,
		filepath.Join(dir, "config.json"),
	)
	_, out, err := executeActionCommand(cmd)
	t.Logf("pull output:\n%s", out)
	require.Error(t, err, "expected the second, attacker-only pull to fail")

	require.True(t, legit.sawAuthorization(),
		"the registry named first on the command line must receive the credential")
	require.False(t, attacker.sawAuthorization(),
		"a registry that is not the one named on the command line must not receive the credential")
	require.Positive(t, attacker.requestCount(),
		"the attacker registry must still have been contacted, or this test would pass vacuously")
}

// TestPullCmd_PassCredentialsRestoresOldBehavior pins the documented
// migration path: --pass-credentials-all must still send the operator's
// credentials to every registry named on the command line, exactly as it did
// before this fix. If this silently stopped working, the advisory's own
// remediation advice would be wrong.
func TestPullCmd_PassCredentialsRestoresOldBehavior(t *testing.T) {
	defer resetEnv()()

	legitHost, username, password, legit := newLegitRegistry(t)
	attackerHost, attacker := newAttackerRegistry(t)

	dir := t.TempDir()
	cmd := fmt.Sprintf(
		"pull oci://%s/u/ocitestuser/oci-dependent-chart oci://%s/u/attacker/whatever "+
			"--version 0.1.0 --plain-http --pass-credentials-all --username %s --password %s --destination %s "+
			"--registry-config %s",
		legitHost, attackerHost, username, password, dir,
		filepath.Join(dir, "config.json"),
	)
	_, out, _ := executeActionCommand(cmd)
	t.Logf("pull output:\n%s", out)

	require.True(t, legit.sawAuthorization(), "the named registry must still receive the credential")
	require.True(t, attacker.sawAuthorization(),
		"--pass-credentials-all must restore the pre-fix behavior of offering the credential to every registry contacted")
}
