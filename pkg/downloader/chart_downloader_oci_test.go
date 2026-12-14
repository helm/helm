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

package downloader

import (
	"context"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/getter"
	"helm.sh/helm/v4/pkg/helmpath"
	"helm.sh/helm/v4/pkg/provenance"
	"helm.sh/helm/v4/pkg/repo/v1"
	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

const (
	ociRepoConfigFixture = "testdata/repositories-oci.yaml"
	ociChartArchive      = "../cmd/testdata/testcharts/oci-dependent-chart-0.1.0.tgz"
)

func TestResolveChartVersion_OCIIndex(t *testing.T) {
	c := ChartDownloader{
		RepositoryConfig: ociRepoConfigFixture,
		RepositoryCache:  repoCache,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: ociRepoConfigFixture,
			RepositoryCache:  repoCache,
		}),
	}

	for _, tt := range []struct {
		name, ref, version, expectURL, expectDigest, expectErr string
	}{
		{
			name:         "relative URL in the index",
			ref:          "platform/mychart",
			version:      "1.2.3",
			expectURL:    "oci://h.io/team/mychart:1.2.3",
			expectDigest: "0e6661f193211d7a5206918d42f5c2a9470b737d7dd4f82c1aa12f0c4d4c8b0a1",
		},
		{
			name:         "absolute URL in the index",
			ref:          "platform/abschart",
			version:      "1.2.3",
			expectURL:    "oci://other.io/x/abschart:1.2.3",
			expectDigest: "0e6661f193211d7a5206918d42f5c2a9470b737d7dd4f82c1aa12f0c4d4c8b0a1",
		},
		{
			name:      "URL without a tag or digest",
			ref:       "platform/notag",
			version:   "1.2.3",
			expectErr: `chart URL "oci://h.io/team/notag" in the platform index has no tag or digest`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			digest, u, err := c.ResolveChartVersion(tt.ref, tt.version)
			if tt.expectErr != "" {
				require.EqualError(t, err, tt.expectErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expectURL, u.String())
			assert.Equal(t, tt.expectDigest, digest)
		})
	}
}

// ociRepoFixture is a chart repository hosted in an OCI registry: the registry
// with its chart, the entry of the repository, and the index of the
// repository as Helm caches it. The registry is reached over plain HTTP and
// needs the login that the fixture's entry holds.
type ociRepoFixture struct {
	srv      *repotest.OCIServer
	entry    *repo.Entry
	index    *repo.IndexFile
	digest   string
	settings *cli.EnvSettings
}

// newOCIRepoFixture starts the registry and prepares its entry and index.
// The files are written by write.
func newOCIRepoFixture(t *testing.T) *ociRepoFixture {
	t.Helper()

	dir := t.TempDir()
	copyOCIChartArchive(t, dir)

	srv, err := repotest.NewOCIServer(t, dir)
	require.NoError(t, err)
	srv.Run(t)
	t.Cleanup(func() {
		stopRegistry(t, srv)
	})

	// Run packages the chart again before it pushes it. The archive of the
	// test data is pushed in its place, so that its digest is known.
	archive, err := os.ReadFile(ociChartArchive)
	require.NoError(t, err)
	_, err = srv.Client.Push(archive, srv.RegistryURL+"/u/ocitestuser/oci-dependent-chart:0.1.0")
	require.NoError(t, err, "pushing the chart archive of the test data")

	digest, err := provenance.DigestFile(ociChartArchive)
	require.NoError(t, err)

	c, err := loader.Load(ociChartArchive)
	require.NoError(t, err)
	index := repo.NewIndexFile()
	require.NoError(t, index.MustAdd(c.Metadata, "", "oci://", digest))

	settings := &cli.EnvSettings{
		RepositoryConfig: filepath.Join(dir, "repositories.yaml"),
		RepositoryCache:  filepath.Join(dir, "repository"),
		ContentCache:     filepath.Join(dir, "content"),
	}
	return &ociRepoFixture{
		srv: srv,
		entry: &repo.Entry{
			Name:      "platform",
			URL:       "oci://" + srv.RegistryURL + "/u/ocitestuser/index",
			Username:  srv.TestUsername,
			Password:  srv.TestPassword,
			PlainHTTP: true,
		},
		index:    index,
		digest:   digest,
		settings: settings,
	}
}

// write stores the entry and the index of the fixture where the settings of
// the fixture have Helm look for them.
func (f *ociRepoFixture) write(t *testing.T) {
	t.Helper()

	rf := repo.NewFile()
	rf.Add(f.entry)
	require.NoError(t, rf.WriteFile(f.settings.RepositoryConfig, 0o644))

	require.NoError(t, os.MkdirAll(f.settings.RepositoryCache, 0o755))
	data, err := yaml.Marshal(f.index)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(f.settings.RepositoryCache, helmpath.CacheIndexFile(f.entry.Name)), data, 0o644))
}

// downloader returns a downloader for the fixture, without plain HTTP, TLS
// or credential options of its own: a download succeeds only through what
// the entry of the repository provides.
func (f *ociRepoFixture) downloader(options ...getter.Option) *ChartDownloader {
	return &ChartDownloader{
		Out:              os.Stderr,
		RepositoryConfig: f.settings.RepositoryConfig,
		RepositoryCache:  f.settings.RepositoryCache,
		ContentCache:     f.settings.ContentCache,
		Getters:          getter.All(f.settings),
		Options:          options,
	}
}

// stopRegistry stops a registry of the tests. The listener closes first, so
// the registry no longer accepts connections. Connections that a client left
// open are not waited for: with the deadline, Shutdown returns after a second
// at the latest.
func stopRegistry(t *testing.T, srv *repotest.OCIServer) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func copyOCIChartArchive(t *testing.T, dir string) {
	t.Helper()

	data, err := os.ReadFile(ociChartArchive)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "oci-dependent-chart-0.1.0.tgz"), data, 0o644))
}

// chartVersion returns the only entry of the chart in the index of the
// fixture.
func (f *ociRepoFixture) chartVersion(t *testing.T) *repo.ChartVersion {
	t.Helper()
	versions := f.index.Entries["oci-dependent-chart"]
	require.Len(t, versions, 1)
	return versions[0]
}

func TestDownloadTo_OCIIndex(t *testing.T) {
	for _, tt := range []struct {
		name string
		// prepare changes the fixture before its files are written.
		prepare func(t *testing.T, f *ociRepoFixture)
		// options are the downloader's own, as a command line gives them.
		options []getter.Option
		// expectErr is empty when the download succeeds.
		expectErr string
	}{
		{
			name: "plain HTTP from the repository entry",
		},
		{
			name:    "plain HTTP from the command line",
			prepare: func(_ *testing.T, f *ociRepoFixture) { f.entry.PlainHTTP = false },
			options: []getter.Option{getter.WithPlainHTTP(true)},
		},
		{
			name: "no plain HTTP anywhere",
			prepare: func(t *testing.T, f *ociRepoFixture) {
				t.Helper()
				f.entry.PlainHTTP = false
			},
			expectErr: "server gave HTTP response to HTTPS client",
		},
		{
			name: "the entry does not reach a chart on another registry",
			prepare: func(t *testing.T, f *ociRepoFixture) {
				t.Helper()
				other := newOCIChartRegistry(t)
				f.chartVersion(t).URLs = []string{"oci://" + other.RegistryURL + "/u/ocitestuser/oci-dependent-chart:0.1.0"}
			},
			expectErr: "server gave HTTP response to HTTPS client",
		},
		{
			name: "digest mismatch",
			prepare: func(t *testing.T, f *ociRepoFixture) {
				t.Helper()
				f.chartVersion(t).Digest = "0000000000000000000000000000000000000000000000000000000000000000"
			},
			expectErr: "downloaded content digest mismatched",
		},
		{
			name: "the index of an HTTP repository is not checked",
			prepare: func(t *testing.T, f *ociRepoFixture) {
				t.Helper()
				cv := f.chartVersion(t)
				cv.URLs = []string{"oci://" + f.srv.RegistryURL + "/u/ocitestuser/oci-dependent-chart:0.1.0"}
				cv.Digest = "0000000000000000000000000000000000000000000000000000000000000000"
				f.entry.URL = "http://" + f.srv.RegistryURL
				f.entry.Username, f.entry.Password = "", ""
				f.settings.RegistryConfig = filepath.Join(f.srv.Dir, "config.json")
			},
		},
		{
			name: "URL without a tag or digest",
			prepare: func(t *testing.T, f *ociRepoFixture) {
				t.Helper()
				f.chartVersion(t).URLs = []string{"./oci-dependent-chart"}
			},
			expectErr: "/u/ocitestuser/oci-dependent-chart\" in the platform index has no tag or digest",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newOCIRepoFixture(t)
			if tt.prepare != nil {
				tt.prepare(t, f)
			}
			f.write(t)

			dest := t.TempDir()
			where, _, err := f.downloader(tt.options...).DownloadTo("platform/oci-dependent-chart", "0.1.0", dest)

			files, _ := filepath.Glob(filepath.Join(dest, "*"))
			if tt.expectErr != "" {
				require.ErrorContains(t, err, tt.expectErr)
				assert.Empty(t, files, "a chart that was not verified is left in the destination")
				return
			}
			require.NoError(t, err)
			digest, err := provenance.DigestFile(where)
			require.NoError(t, err)
			assert.Equal(t, f.digest, digest, "the downloaded chart is not the chart of the index")
		})
	}
}

// TestDownloadTo_OCIIndexTLS reaches the registry through a proxy that speaks
// TLS with a self-signed certificate. The repository entry opts into skipping
// the verification of the certificate, as it can for an HTTP repository: the
// chart is pulled. Without the opt-in, the certificate is rejected.
func TestDownloadTo_OCIIndexTLS(t *testing.T) {
	f := newOCIRepoFixture(t)

	proxy := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(
		&url.URL{Scheme: "http", Host: f.srv.RegistryURL}))
	t.Cleanup(proxy.Close)
	proxyHost := strings.TrimPrefix(proxy.URL, "https://")

	f.entry.URL = "oci://" + proxyHost + "/u/ocitestuser/index"
	f.entry.PlainHTTP = false
	f.chartVersion(t).URLs = []string{"oci://" + proxyHost + "/u/ocitestuser/oci-dependent-chart:0.1.0"}

	for _, tt := range []struct {
		name             string
		skipTLSVerify    bool
		expectDownloaded bool
	}{
		{name: "TLS verification skipped by the repository entry", skipTLSVerify: true, expectDownloaded: true},
		{name: "TLS verification not skipped", skipTLSVerify: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f.entry.InsecureSkipTLSVerify = tt.skipTLSVerify
			f.write(t)

			dest := t.TempDir()
			where, _, err := f.downloader().DownloadTo("platform/oci-dependent-chart", "0.1.0", dest)

			if !tt.expectDownloaded {
				require.ErrorContains(t, err, "tls: failed to verify certificate")
				return
			}
			require.NoError(t, err)
			digest, err := provenance.DigestFile(where)
			require.NoError(t, err)
			assert.Equal(t, f.digest, digest)
		})
	}
}

// newOCIChartRegistry starts a second registry with the chart, for an index
// that lists its charts on another registry.
func newOCIChartRegistry(t *testing.T) *repotest.OCIServer {
	t.Helper()

	dir := t.TempDir()
	copyOCIChartArchive(t, dir)
	srv, err := repotest.NewOCIServer(t, dir)
	require.NoError(t, err)
	srv.Run(t)
	t.Cleanup(func() {
		stopRegistry(t, srv)
	})
	return srv
}
