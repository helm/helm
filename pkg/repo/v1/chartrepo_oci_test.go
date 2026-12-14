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

package repo_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/getter"
	"helm.sh/helm/v4/pkg/helmpath"
	"helm.sh/helm/v4/pkg/provenance"
	"helm.sh/helm/v4/pkg/repo/v1"
	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

// ociIndexFixture is an index with one chart, named by a URL relative to the
// repository, as `helm repo index --url oci://` writes it.
const ociIndexFixture = "testdata/oci-index.yaml"

type ociRepository struct {
	*repotest.OCIServer

	// indexDigest is the manifest digest of the index in the registry.
	indexDigest string
}

// startOCIRepository pushes indexData as the index of a test registry, in the
// namespace u/ocitestuser. The charts the index lists need not be in the
// registry: nothing in this file downloads them.
func startOCIRepository(t *testing.T, indexData []byte) *ociRepository {
	t.Helper()

	// The server pushes this chart when it starts.
	dir := t.TempDir()
	chartBytes, err := os.ReadFile(filepath.Join("..", "..", "cmd", "testdata", "testcharts", "oci-dependent-chart-0.1.0.tgz"))
	require.NoError(t, err, "no error reading the chart")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "oci-dependent-chart-0.1.0.tgz"), chartBytes, 0o644))

	srv, err := repotest.NewOCIServer(t, dir)
	require.NoError(t, err, "no error starting the test registry")
	srv.Run(t)

	pushed, err := srv.Client.PushRepositoryIndex(indexData, srv.RegistryURL+"/u/ocitestuser/index")
	require.NoError(t, err, "no error pushing the index")

	// The functions under test write the index to the default cache.
	t.Setenv("HELM_REPOSITORY_CACHE", t.TempDir())
	return &ociRepository{OCIServer: srv, indexDigest: pushed.ManifestDigest}
}

func startOCIRepositoryWithFixture(t *testing.T) *ociRepository {
	t.Helper()

	indexData, err := os.ReadFile(ociIndexFixture)
	require.NoError(t, err, "no error reading the index fixture")
	return startOCIRepository(t, indexData)
}

// ociRepositoryEntry is an entry for a reference in the test registry's
// namespace, in plain HTTP with the registry's credentials.
func (r *ociRepository) entry(name, reference string) *repo.Entry {
	return &repo.Entry{
		Name:      name,
		URL:       "oci://" + r.RegistryURL + "/u/ocitestuser/" + reference,
		Username:  r.TestUsername,
		Password:  r.TestPassword,
		PlainHTTP: true,
	}
}

func TestDownloadIndexFile_OCI(t *testing.T) {
	indexData, err := os.ReadFile(ociIndexFixture)
	require.NoError(t, err, "no error reading the index fixture")

	srv := startOCIRepositoryWithFixture(t)

	for _, tt := range []struct {
		name      string
		reference string
		wantErr   string
	}{
		{name: "repository", reference: "index"},
		{name: "tag", reference: "index:latest"},
		{name: "digest", reference: "index@" + srv.indexDigest},
		{name: "chart", reference: "oci-dependent-chart:0.1.0", wantErr: "is a Helm chart"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := repo.NewChartRepository(srv.entry("oci", tt.reference), getter.Getters())
			require.NoError(t, err)
			r.CachePath = t.TempDir()

			idx, err := r.DownloadIndexFile()
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err, "no error downloading the index")

			cached, err := os.ReadFile(idx)
			require.NoError(t, err)
			assert.Equal(t, string(indexData), string(cached), "the cached index")

			charts, err := os.ReadFile(filepath.Join(r.CachePath, helmpath.CacheChartsFile("oci")))
			require.NoError(t, err)
			assert.Equal(t, "oci-dependent-chart\n", string(charts), "the chart list")
		})
	}
}

func TestDownloadIndexFile_OCI_MaxIndexGetSize(t *testing.T) {
	orig := repo.MaxIndexGetSize
	repo.MaxIndexGetSize = 64
	t.Cleanup(func() { repo.MaxIndexGetSize = orig })

	srv := startOCIRepositoryWithFixture(t)

	r, err := repo.NewChartRepository(srv.entry("big", "index"), getter.Getters())
	require.NoError(t, err)
	r.CachePath = t.TempDir()

	_, err = r.DownloadIndexFile()
	require.ErrorContains(t, err, "exceeds maximum")
	assert.Empty(t, listDir(t, r.CachePath), "an over-limit index must not be cached")
}

func TestDownloadIndexFile_OCI_MaxIndexEntries(t *testing.T) {
	orig := repo.MaxIndexEntries
	repo.MaxIndexEntries = 1
	t.Cleanup(func() { repo.MaxIndexEntries = orig })

	srv := startOCIRepository(t, []byte(`apiVersion: v1
entries:
  first:
    - name: first
      version: 1.0.0
      apiVersion: v2
      urls:
      - ./first:1.0.0
  second:
    - name: second
      version: 1.0.0
      apiVersion: v2
      urls:
      - ./second:1.0.0
generated: "2026-12-09T00:00:00Z"
`))

	r, err := repo.NewChartRepository(srv.entry("dense", "index"), getter.Getters())
	require.NoError(t, err)
	r.CachePath = t.TempDir()

	_, err = r.DownloadIndexFile()
	require.ErrorContains(t, err, "exceeding the maximum of 1")
	assert.Empty(t, listDir(t, r.CachePath), "an over-limit index must not be cached")
}

func listDir(t *testing.T, dir string) []os.DirEntry {
	t.Helper()

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	return entries
}

func TestFindChartInRepoURL_OCI(t *testing.T) {
	srv := startOCIRepositoryWithFixture(t)

	chartURL, err := repo.FindChartInRepoURL(
		"oci://"+srv.RegistryURL+"/u/ocitestuser/index",
		"oci-dependent-chart",
		getter.Getters(),
		repo.WithPlainHTTP(true),
		repo.WithUsernamePassword(srv.TestUsername, srv.TestPassword),
	)
	require.NoError(t, err)
	assert.Equal(t, "oci://"+srv.RegistryURL+"/u/ocitestuser/oci-dependent-chart:0.1.0", chartURL)
}

func TestFindChartVersionInRepoURL_OCI(t *testing.T) {
	srv := startOCIRepositoryWithFixture(t)

	// The digest is the one of the chart archive the fixture lists.
	wantDigest, err := provenance.DigestFile(filepath.Join("..", "..", "cmd", "testdata", "testcharts", "oci-dependent-chart-0.1.0.tgz"))
	require.NoError(t, err)

	for _, tt := range []struct {
		name    string
		version string
	}{
		{name: "latest"},
		{name: "version constraint", version: "^0.1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cv, chartURL, err := repo.FindChartVersionInRepoURL(
				"oci://"+srv.RegistryURL+"/u/ocitestuser/index",
				"oci-dependent-chart",
				getter.Getters(),
				repo.WithPlainHTTP(true),
				repo.WithUsernamePassword(srv.TestUsername, srv.TestPassword),
				repo.WithChartVersion(tt.version),
			)
			require.NoError(t, err)
			assert.Equal(t, "oci://"+srv.RegistryURL+"/u/ocitestuser/oci-dependent-chart:0.1.0", chartURL)
			require.NotNil(t, cv)
			assert.Equal(t, "0.1.0", cv.Version)
			assert.Equal(t, wantDigest, cv.Digest)
		})
	}
}
