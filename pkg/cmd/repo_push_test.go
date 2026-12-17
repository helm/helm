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
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/internal/test"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/repo/v1"
)

// runRepoPush runs "helm repo push" with the given arguments and returns its output.
func runRepoPush(t *testing.T, args ...string) (string, error) {
	t.Helper()
	defer resetEnv()()

	_, out, err := executeActionCommandC(storageFixture(), "repo push "+strings.Join(args, " "))
	return out, err
}

// recordingRegistry starts an HTTP server that records the method and path of
// every request and answers each with 404. It returns its host, to be used as
// the registry of oci:// references, and the recorded requests.
func recordingRegistry(t *testing.T) (string, func() []string) {
	t.Helper()

	var mutex sync.Mutex
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutex.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mutex.Unlock()
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	return strings.TrimPrefix(srv.URL, "http://"), func() []string {
		mutex.Lock()
		defer mutex.Unlock()
		return slices.Clone(requests)
	}
}

// setMaxIndexEntries limits the number of chart versions of an index until the
// test ends.
func setMaxIndexEntries(t *testing.T, limit int) {
	t.Helper()

	previous := repo.MaxIndexEntries
	repo.MaxIndexEntries = limit
	t.Cleanup(func() { repo.MaxIndexEntries = previous })
}

// setMaxIndexGetSize limits the size of an index until the test ends.
func setMaxIndexGetSize(t *testing.T, limit uint64) {
	t.Helper()

	previous := repo.MaxIndexGetSize
	repo.MaxIndexGetSize = limit
	t.Cleanup(func() { repo.MaxIndexGetSize = previous })
}

// writeHTTPIndexFile writes an index that lists the chart archives under an HTTP
// repository, and returns its path.
func writeHTTPIndexFile(t *testing.T, archives ...string) string {
	t.Helper()

	index := repo.NewIndexFile()
	for _, archive := range archives {
		c, err := loader.Load(archive)
		require.NoError(t, err)
		require.NoError(t, index.MustAdd(c.Metadata, filepath.Base(archive), "https://charts.example.com/charts", ""))
	}
	indexFile := filepath.Join(t.TempDir(), "index.yaml")
	require.NoError(t, index.WriteFile(indexFile, 0o644))
	return indexFile
}

// pushedDigest returns the digest that "helm repo push" reported.
func pushedDigest(t *testing.T, out string) string {
	t.Helper()

	_, after, found := strings.Cut(out, "Digest: ")
	require.True(t, found, "no digest in the output: %s", out)
	digest, _, _ := strings.Cut(after, "\n")
	return digest
}

func TestRepoPushCmd_Args(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"index.yaml"},
		{"index.yaml", "oci://example.com/charts/index", "extra"},
	} {
		t.Run(strconv.Itoa(len(args)), func(t *testing.T) {
			c := newRepoPushCmd(io.Discard)
			c.SetArgs(args)
			require.ErrorContains(t, c.Execute(), `"push" requires 2 arguments`)
		})
	}
}

func TestRepoPushCmd_NonOCIRemote(t *testing.T) {
	_, err := runRepoPush(t, "index.yaml", "https://example.com/charts/index.yaml")
	require.EqualError(t, err, "destination must be an oci:// reference")
}

func TestRepoPushCmd_MissingFile(t *testing.T) {
	_, err := runRepoPush(t, filepath.Join(t.TempDir(), "index.yaml"), "oci://example.com/charts/index")
	require.ErrorContains(t, err, "no such file")
}

func TestRepoPushCmd_Directory(t *testing.T) {
	_, err := runRepoPush(t, t.TempDir(), "oci://example.com/charts/index")
	require.ErrorContains(t, err, "must be an index file, not a directory")
}

func TestRepoPushCmd_InvalidIndex(t *testing.T) {
	registryHost, requests := recordingRegistry(t)
	indexFile := filepath.Join(t.TempDir(), "index.yaml")
	require.NoError(t, os.WriteFile(indexFile, []byte("entries: {}\n"), 0o644))

	_, err := runRepoPush(t, indexFile, "oci://"+registryHost+"/u/ocitestuser/index", "--plain-http")

	require.ErrorIs(t, err, repo.ErrNoAPIVersion)
	assert.Empty(t, requests(), "the index was pushed although it is invalid")
}

func TestRepoPushCmd_TooManyEntries(t *testing.T) {
	registryHost, requests := recordingRegistry(t)
	setMaxIndexEntries(t, 1)
	indexFile := writeHTTPIndexFile(t,
		"testdata/testcharts/reqtest-0.1.0.tgz",
		"testdata/testcharts/compressedchart-0.2.0.tgz",
	)

	_, err := runRepoPush(t, indexFile, "oci://"+registryHost+"/u/ocitestuser/index", "--plain-http")

	require.ErrorContains(t, err, "exceeding the maximum of 1")
	assert.Empty(t, requests(), "the index was pushed although it has too many entries")
}

func TestRepoPushCmd_TooLarge(t *testing.T) {
	registryHost, requests := recordingRegistry(t)
	setMaxIndexGetSize(t, 10)
	indexFile := writeHTTPIndexFile(t, "testdata/testcharts/reqtest-0.1.0.tgz")

	_, err := runRepoPush(t, indexFile, "oci://"+registryHost+"/u/ocitestuser/index", "--plain-http")

	require.ErrorContains(t, err, "exceeds the maximum repository index size")
	assert.Empty(t, requests(), "the index was pushed although it is too large")
}

func TestRepoPushCmd_Success(t *testing.T) {
	srv, _, _, indexData := ociIndexFixture(t)
	indexFile := filepath.Join(t.TempDir(), "index.yaml")
	require.NoError(t, os.WriteFile(indexFile, indexData, 0o644))
	ref := fmt.Sprintf("oci://%s/%s:v1", srv.RegistryURL, ociIndexRef)

	out, err := runRepoPush(t, indexFile, ref, "--plain-http",
		"--username", srv.TestUsername, "--password", srv.TestPassword)
	require.NoError(t, err, "output: %s", out)

	// The port of the registry changes with every run.
	test.AssertGoldenString(t, strings.ReplaceAll(out, srv.RegistryURL, "registry.example.com"), "output/repo-push.txt")

	// The pull gives back the bytes of the file, not a re-serialized copy of the index.
	pulled, err := srv.Client.PullRepositoryIndex(srv.RegistryURL + "/" + ociIndexRef + ":v1")
	require.NoError(t, err)
	assert.Equal(t, indexData, pulled.Data)
}

func TestRepoPushCmd_DefaultTagLatest(t *testing.T) {
	srv, _, _, indexData := ociIndexFixture(t)
	indexFile := filepath.Join(t.TempDir(), "index.yaml")
	require.NoError(t, os.WriteFile(indexFile, indexData, 0o644))

	out, err := runRepoPush(t, indexFile, "oci://"+srv.RegistryURL+"/u/ocitestuser/other-index", "--plain-http",
		"--username", srv.TestUsername, "--password", srv.TestPassword)
	require.NoError(t, err, "output: %s", out)
	assert.Contains(t, out, "Pushed: "+srv.RegistryURL+"/u/ocitestuser/other-index:latest\n")
}

func TestRepoPushCmd_JSONIndex(t *testing.T) {
	srv, _, _, _ := ociIndexFixture(t)
	dir := t.TempDir()
	require.NoError(t, linkOrCopy("testdata/testcharts/compressedchart-0.2.0.tgz", filepath.Join(dir, "compressedchart-0.2.0.tgz")))

	// "helm repo index --json" writes a JSON index to index.yaml.
	_, out, err := executeActionCommandC(storageFixture(), "repo index "+dir+" --json")
	require.NoError(t, err, "output: %s", out)
	indexFile := filepath.Join(dir, "index.yaml")
	jsonIndex, err := os.ReadFile(indexFile)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(jsonIndex), "{"), "the index was not written as JSON")

	out, err = runRepoPush(t, indexFile, "oci://"+srv.RegistryURL+"/u/ocitestuser/json-index", "--plain-http",
		"--username", srv.TestUsername, "--password", srv.TestPassword)
	require.NoError(t, err, "output: %s", out)

	pulled, err := srv.Client.PullRepositoryIndex(srv.RegistryURL + "/u/ocitestuser/json-index:latest")
	require.NoError(t, err)
	// Byte for byte: the JSON index is pushed as it is, not formatted again.
	assert.True(t, bytes.Equal(jsonIndex, pulled.Data), "the JSON index was not pushed as it is")
}

func TestRepoPushCmd_Deterministic(t *testing.T) {
	srv, _, _, indexData := ociIndexFixture(t)
	indexFile := filepath.Join(t.TempDir(), "index.yaml")
	require.NoError(t, os.WriteFile(indexFile, indexData, 0o644))

	push := func(t *testing.T, tag string) string {
		t.Helper()

		out, err := runRepoPush(t, indexFile, "oci://"+srv.RegistryURL+"/"+ociIndexRef+":"+tag, "--plain-http",
			"--username", srv.TestUsername, "--password", srv.TestPassword)
		require.NoError(t, err, "output: %s", out)
		return pushedDigest(t, out)
	}

	// The index of the fixture has a fixed generated time, so that two pushes
	// of it give the same manifest, and not one stamped with the time of each.
	t.Run("generated time of the index", func(t *testing.T) {
		t.Setenv("SOURCE_DATE_EPOCH", "")
		assert.Equal(t, push(t, "generated-first"), push(t, "generated-second"))
	})

	t.Run("SOURCE_DATE_EPOCH", func(t *testing.T) {
		t.Setenv("SOURCE_DATE_EPOCH", "0")
		assert.Equal(t, push(t, "epoch-first"), push(t, "epoch-second"))
	})

	// SOURCE_DATE_EPOCH takes precedence over the generated time of the index.
	t.Setenv("SOURCE_DATE_EPOCH", "0")
	epochDigest := push(t, "epoch")
	t.Setenv("SOURCE_DATE_EPOCH", "")
	generatedDigest := push(t, "generated")
	assert.NotEqual(t, generatedDigest, epochDigest, "SOURCE_DATE_EPOCH had no effect on the manifest")
}

func TestRepoPushCmd_RegistryConfigLogin(t *testing.T) {
	srv, _, credentialsFile, indexData := ociIndexFixture(t)
	indexFile := filepath.Join(t.TempDir(), "index.yaml")
	require.NoError(t, os.WriteFile(indexFile, indexData, 0o644))

	// No --username: the credentials of "helm registry login" are used.
	out, err := runRepoPush(t, indexFile, "oci://"+srv.RegistryURL+"/"+ociIndexRef+":login", "--plain-http",
		"--registry-config", credentialsFile)
	require.NoError(t, err, "output: %s", out)
	assert.Contains(t, out, "Pushed: "+srv.RegistryURL+"/"+ociIndexRef+":login\n")
}

func TestRepoPushFileCompletion(t *testing.T) {
	checkFileCompletion(t, "repo push", true)
	checkFileCompletion(t, "repo push index.yaml", false)
	checkFileCompletion(t, "repo push index.yaml oci://example.com/charts/index", false)
}
