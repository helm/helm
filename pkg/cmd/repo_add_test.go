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
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"helm.sh/helm/v4/internal/test"
	"helm.sh/helm/v4/pkg/helmpath"
	"helm.sh/helm/v4/pkg/helmpath/xdg"
	"helm.sh/helm/v4/pkg/repo/v1"
	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

func TestRepoAddCmd(t *testing.T) {
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/testserver/*.*"),
	)
	defer srv.Stop()

	// A second test server is setup to verify URL changing
	srv2 := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/testserver/*.*"),
	)
	defer srv2.Stop()

	tmpdir := filepath.Join(t.TempDir(), "path-component.yaml", "data")
	require.NoError(t, os.MkdirAll(tmpdir, 0o777))
	repoFile := filepath.Join(tmpdir, "repositories.yaml")

	tests := []cmdTestCase{
		{
			name:   "add a repository",
			cmd:    fmt.Sprintf("repo add test-name %s --repository-config %s --repository-cache %s", srv.URL(), repoFile, tmpdir),
			golden: "output/repo-add.txt",
		},
		{
			name:   "add repository second time",
			cmd:    fmt.Sprintf("repo add test-name %s --repository-config %s --repository-cache %s", srv.URL(), repoFile, tmpdir),
			golden: "output/repo-add2.txt",
		},
		{
			name:      "add repository different url",
			cmd:       fmt.Sprintf("repo add test-name %s --repository-config %s --repository-cache %s", srv2.URL(), repoFile, tmpdir),
			wantError: true,
		},
		{
			name:   "add repository second time",
			cmd:    fmt.Sprintf("repo add test-name %s --repository-config %s --repository-cache %s --force-update", srv2.URL(), repoFile, tmpdir),
			golden: "output/repo-add.txt",
		},
	}

	runTestCmd(t, tests)
}

func TestRepoAdd(t *testing.T) {
	ts := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/testserver/*.*"),
	)
	defer ts.Stop()

	rootDir := t.TempDir()
	repoFile := filepath.Join(rootDir, "repositories.yaml")

	const testRepoName = "test-name"

	o := &repoAddOptions{
		name:        testRepoName,
		url:         ts.URL(),
		forceUpdate: false,
		repoFile:    repoFile,
	}
	t.Setenv(xdg.CacheHomeEnvVar, rootDir)

	require.NoError(t, o.run(io.Discard))

	f, err := repo.LoadFile(repoFile)
	require.NoError(t, err)

	assert.Truef(t, f.Has(testRepoName), "%s was not successfully inserted into %s", testRepoName, repoFile)

	idx := filepath.Join(helmpath.CachePath("repository"), helmpath.CacheIndexFile(testRepoName))
	_, err = os.Stat(idx)
	require.NotErrorIsf(t, err, fs.ErrNotExist, "Error cache index file was not created for repository %s", testRepoName)
	idx = filepath.Join(helmpath.CachePath("repository"), helmpath.CacheChartsFile(testRepoName))
	_, err = os.Stat(idx)
	require.NotErrorIsf(t, err, fs.ErrNotExist, "Error cache charts file was not created for repository %s", testRepoName)

	o.forceUpdate = true

	require.NoError(t, o.run(io.Discard), "Repository was not updated")
	assert.NoError(t, o.run(io.Discard), "Duplicate repository name was added")
}

func TestRepoAddCheckLegalName(t *testing.T) {
	ts := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/testserver/*.*"),
	)
	defer ts.Stop()
	defer resetEnv()()

	const testRepoName = "test-hub/test-name"

	rootDir := t.TempDir()
	repoFile := filepath.Join(t.TempDir(), "repositories.yaml")

	o := &repoAddOptions{
		name:        testRepoName,
		url:         ts.URL(),
		forceUpdate: false,
		repoFile:    repoFile,
	}
	t.Setenv(xdg.CacheHomeEnvVar, rootDir)

	wantErrorMsg := fmt.Sprintf("repository name (%s) contains '/', please specify a different name without '/'", testRepoName)
	require.EqualError(t, o.run(io.Discard), wantErrorMsg)
}

func TestRepoAddConcurrentGoRoutines(t *testing.T) {
	const testName = "test-name"
	repoFile := filepath.Join(t.TempDir(), "repositories.yaml")
	repoAddConcurrent(t, testName, repoFile)
}

func TestRepoAddConcurrentDirNotExist(t *testing.T) {
	const testName = "test-name-2"
	repoFile := filepath.Join(t.TempDir(), "foo", "repositories.yaml")
	repoAddConcurrent(t, testName, repoFile)
}

func TestRepoAddConcurrentNoFileExtension(t *testing.T) {
	const testName = "test-name-3"
	repoFile := filepath.Join(t.TempDir(), "repositories")
	repoAddConcurrent(t, testName, repoFile)
}

func TestRepoAddConcurrentHiddenFile(t *testing.T) {
	const testName = "test-name-4"
	repoFile := filepath.Join(t.TempDir(), ".repositories")
	repoAddConcurrent(t, testName, repoFile)
}

func repoAddConcurrent(t *testing.T, testName, repoFile string) {
	t.Helper()
	ts := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/testserver/*.*"),
	)
	defer ts.Stop()

	var wg sync.WaitGroup
	wg.Add(3)
	for i := range 3 {
		go func(name string) {
			defer wg.Done()
			o := &repoAddOptions{
				name:        name,
				url:         ts.URL(),
				forceUpdate: false,
				repoFile:    repoFile,
			}
			assert.NoError(t, o.run(io.Discard))
		}(fmt.Sprintf("%s-%d", testName, i))
	}
	wg.Wait()

	b, err := os.ReadFile(repoFile)
	require.NoError(t, err)

	var f repo.File
	require.NoError(t, yaml.Unmarshal(b, &f))

	var name string
	for i := range 3 {
		name = fmt.Sprintf("%s-%d", testName, i)
		assert.Truef(t, f.Has(name), "%s was not successfully inserted into %s: %s", name, repoFile, f.Repositories[0])
	}
}

func TestRepoAddFileCompletion(t *testing.T) {
	checkFileCompletion(t, "repo add", false)
	checkFileCompletion(t, "repo add reponame", false)
	checkFileCompletion(t, "repo add reponame https://example.com", false)
}

func TestRepoAddWithPasswordFromStdin(t *testing.T) {
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/testserver/*.*"),
		repotest.WithMiddleware(repotest.BasicAuthMiddleware(t)),
	)
	defer srv.Stop()

	defer resetEnv()()

	in, err := os.Open("testdata/password")
	require.NoError(t, err)

	tmpdir := t.TempDir()
	repoFile := filepath.Join(tmpdir, "repositories.yaml")

	store := storageFixture()

	const testName = "test-name"
	const username = "username"
	cmd := fmt.Sprintf("repo add %s %s --repository-config %s --repository-cache %s --username %s --password-stdin", testName, srv.URL(), repoFile, tmpdir, username)
	var result string
	_, result, err = executeActionCommandStdinC(store, in, cmd)

	require.NoError(t, err)
	assert.Contains(t, result, fmt.Sprintf("%q has been added to your repositories", testName), "Repo was not successfully added. Output: %s", result)
}

// ociRepoAdd returns a command that adds the repository name with url, for the
// OCI tests of this file. It stores the repositories in dir and caches the
// index there.
func ociRepoAdd(name, url, dir, flags string) string {
	return fmt.Sprintf("repo add %s %s --repository-config %s --repository-cache %s %s",
		name, url, filepath.Join(dir, "repositories.yaml"), dir, flags)
}

func TestRepoAdd_OCI_BasicAuth(t *testing.T) {
	defer resetEnv()()

	srv, indexRef, _, indexData := ociIndexFixture(t)
	dir := t.TempDir()

	_, out, err := executeActionCommandC(storageFixture(),
		ociRepoAdd("platform", indexRef, dir, fmt.Sprintf("--plain-http --username %s --password %s", srv.TestUsername, srv.TestPassword)))
	require.NoError(t, err, "output: %s", out)
	test.AssertGoldenString(t, out, "output/repo-add-oci.txt")

	f, err := repo.LoadFile(filepath.Join(dir, "repositories.yaml"))
	require.NoError(t, err)
	require.Len(t, f.Repositories, 1)
	e := f.Repositories[0]
	assert.Equal(t, "platform", e.Name)
	assert.Equal(t, indexRef, e.URL)
	assert.True(t, e.PlainHTTP, "plain_http is not stored with the repository")
	assert.Equal(t, srv.TestUsername, e.Username)
	assert.Equal(t, srv.TestPassword, e.Password)

	cached, err := os.ReadFile(filepath.Join(dir, helmpath.CacheIndexFile("platform")))
	require.NoError(t, err)
	assert.Equal(t, indexData, cached, "the cached index differs from the index artifact")
}

func TestRepoAdd_OCI_RegistryLogin(t *testing.T) {
	defer resetEnv()()

	_, indexRef, credentialsFile, indexData := ociIndexFixture(t)
	dir := t.TempDir()

	// No --username: the credentials of "helm registry login" are used.
	_, out, err := executeActionCommandC(storageFixture(), ociRepoAdd("platform", indexRef, dir, "--plain-http --registry-config "+credentialsFile))
	require.NoError(t, err, "output: %s", out)

	f, err := repo.LoadFile(filepath.Join(dir, "repositories.yaml"))
	require.NoError(t, err)
	require.Len(t, f.Repositories, 1)
	assert.Empty(t, f.Repositories[0].Username)

	cached, err := os.ReadFile(filepath.Join(dir, helmpath.CacheIndexFile("platform")))
	require.NoError(t, err)
	assert.Equal(t, indexData, cached)
}

func TestRepoAdd_OCI_Idempotent(t *testing.T) {
	defer resetEnv()()

	srv, indexRef, _, _ := ociIndexFixture(t)
	dir := t.TempDir()
	cmd := ociRepoAdd("platform", indexRef, dir, fmt.Sprintf("--plain-http --username %s --password %s", srv.TestUsername, srv.TestPassword))

	store := storageFixture()
	_, _, err := executeActionCommandC(store, cmd)
	require.NoError(t, err)

	_, out, err := executeActionCommandC(store, cmd)
	require.NoError(t, err)
	assert.Contains(t, out, `"platform" already exists with the same configuration, skipping`)
}

func TestRepoAdd_OCI_NotAnIndex(t *testing.T) {
	defer resetEnv()()

	srv, _, _, _ := ociIndexFixture(t)
	dir := t.TempDir()
	chartRef := fmt.Sprintf("oci://%s/u/ocitestuser/oci-dependent-chart:0.1.0", srv.RegistryURL)

	_, _, err := executeActionCommandC(storageFixture(), ociRepoAdd("x", chartRef, dir,
		fmt.Sprintf("--plain-http --username %s --password %s", srv.TestUsername, srv.TestPassword)))
	require.ErrorContains(t, err, "is a Helm chart, not a repository index")

	_, err = os.Stat(filepath.Join(dir, "repositories.yaml"))
	assert.ErrorIs(t, err, fs.ErrNotExist, "the repository was added although its download failed")
}

func TestRepoAdd_OCI_NamespaceNotIndex(t *testing.T) {
	defer resetEnv()()

	srv, _, _, _ := ociIndexFixture(t)
	dir := t.TempDir()
	// The path of a namespace, not of an index artifact: nothing is pushed under that name.
	namespaceRef := fmt.Sprintf("oci://%s/u/ocitestuser", srv.RegistryURL)

	_, _, err := executeActionCommandC(storageFixture(), ociRepoAdd("x", namespaceRef, dir,
		fmt.Sprintf("--plain-http --username %s --password %s", srv.TestUsername, srv.TestPassword)))
	require.ErrorContains(t, err, "u/ocitestuser:latest")
	assert.Contains(t, err.Error(), "the URL must name the index artifact, e.g. oci://<host>/<path>/index")
}

func TestRepoAdd_OCI_InvalidRef(t *testing.T) {
	defer resetEnv()()

	// The listener accepts connections but never answers them. The command must
	// reject the reference before it connects: otherwise it would hang here
	// until the getter times out.
	var listenConfig net.ListenConfig
	ln, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	var connections atomic.Int64
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			conn.Close()
		}
	}()

	dir := t.TempDir()
	_, _, err = executeActionCommandC(storageFixture(), ociRepoAdd("x", "oci://"+ln.Addr().String(), dir, "--plain-http"))
	require.ErrorContains(t, err, fmt.Sprintf("invalid OCI repository %q", "oci://"+ln.Addr().String()))
	assert.Zero(t, connections.Load(), "the command connected to the registry before rejecting the reference")
}

func TestRepoAdd_PlainHTTPRequiresOCI(t *testing.T) {
	defer resetEnv()()

	dir := t.TempDir()
	_, _, err := executeActionCommandC(storageFixture(), ociRepoAdd("x", "https://example.com", dir, "--plain-http"))
	require.EqualError(t, err, "--plain-http is only supported for oci:// repositories")
}
