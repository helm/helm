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
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/internal/test/ensure"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/getter"
	"helm.sh/helm/v4/pkg/registry"
	"helm.sh/helm/v4/pkg/repo/v1"
	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

const (
	repoConfig = "testdata/repositories.yaml"
	repoCache  = "testdata/repository"
)

func TestResolveChartRef(t *testing.T) {
	tests := []struct {
		name, ref, expect, version string
		fail                       bool
	}{
		{name: "full URL", ref: "http://example.com/foo-1.2.3.tgz", expect: "http://example.com/foo-1.2.3.tgz"},
		{name: "full URL, HTTPS", ref: "https://example.com/foo-1.2.3.tgz", expect: "https://example.com/foo-1.2.3.tgz"},
		{name: "full URL, with authentication", ref: "http://username:password@example.com/foo-1.2.3.tgz", expect: "http://username:password@example.com/foo-1.2.3.tgz"},
		{name: "reference, testing repo", ref: "testing/alpine", expect: "http://example.com/alpine-1.2.3.tgz"},
		{name: "reference, version, testing repo", ref: "testing/alpine", version: "0.2.0", expect: "http://example.com/alpine-0.2.0.tgz"},
		{name: "reference, version, malformed repo", ref: "malformed/alpine", version: "1.2.3", expect: "http://dl.example.com/alpine-1.2.3.tgz"},
		{name: "reference, querystring repo", ref: "testing-querystring/alpine", expect: "http://example.com/alpine-1.2.3.tgz?key=value"},
		{name: "reference, testing-relative repo", ref: "testing-relative/foo", expect: "http://example.com/helm/charts/foo-1.2.3.tgz"},
		{name: "reference, testing-relative repo", ref: "testing-relative/bar", expect: "http://example.com/helm/bar-1.2.3.tgz"},
		{name: "reference, testing-relative repo", ref: "testing-relative/baz", expect: "http://example.com/path/to/baz-1.2.3.tgz"},
		{name: "reference, testing-relative-trailing-slash repo", ref: "testing-relative-trailing-slash/foo", expect: "http://example.com/helm/charts/foo-1.2.3.tgz"},
		{name: "reference, testing-relative-trailing-slash repo", ref: "testing-relative-trailing-slash/bar", expect: "http://example.com/helm/bar-1.2.3.tgz"},
		{name: "encoded URL", ref: "encoded-url/foobar", expect: "http://example.com/with%2Fslash/charts/foobar-4.2.1.tgz"},
		{name: "full URL, HTTPS, irrelevant version", ref: "https://example.com/foo-1.2.3.tgz", version: "0.1.0", expect: "https://example.com/foo-1.2.3.tgz", fail: true},
		{name: "full URL, file", ref: "file:///foo-1.2.3.tgz", fail: true},
		{name: "invalid", ref: "invalid-1.2.3", fail: true},
		{name: "not found", ref: "nosuchthing/invalid-1.2.3", fail: true},
		{name: "ref with tag", ref: "oci://example.com/helm-charts/nginx:15.4.2", expect: "oci://example.com/helm-charts/nginx:15.4.2"},
		{name: "no repository", ref: "oci://", fail: true},
		{name: "oci ref", ref: "oci://example.com/helm-charts/nginx", version: "15.4.2", expect: "oci://example.com/helm-charts/nginx:15.4.2"},
		{name: "oci ref with sha256 and version mismatch", ref: "oci://example.com/install/by/sha:0.1.1@sha256:d234555386402a5867ef0169fefe5486858b6d8d209eaf32fd26d29b16807fd6", version: "0.1.2", fail: true},
	}

	// Create a mock registry client for OCI references
	registryClient, err := registry.NewClient()
	require.NoError(t, err)

	c := ChartDownloader{
		Out:              os.Stderr,
		RepositoryConfig: repoConfig,
		RepositoryCache:  repoCache,
		RegistryClient:   registryClient,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: repoConfig,
			RepositoryCache:  repoCache,
		}),
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, u, err := c.ResolveChartVersion(tt.ref, tt.version)
			if err != nil {
				require.True(t, tt.fail)
			} else {
				got := u.String()
				assert.Equalf(t, tt.expect, got, "%s: expected %s, got %s", tt.name, tt.expect, got)
			}
		})
	}
}

func TestResolveChartOpts(t *testing.T) {
	tests := []struct {
		name, ref, version string
		expect             []getter.Option
	}{
		{
			name: "repo with CA-file",
			ref:  "testing-ca-file/foo",
			expect: []getter.Option{
				getter.WithURL("https://example.com/foo-1.2.3.tgz"),
				getter.WithTLSClientConfig("cert", "key", "ca"),
			},
		},
	}

	c := ChartDownloader{
		Out:              os.Stderr,
		RepositoryConfig: repoConfig,
		RepositoryCache:  repoCache,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: repoConfig,
			RepositoryCache:  repoCache,
		}),
	}

	// snapshot options
	snapshotOpts := c.Options

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// reset chart downloader options for each test case
			c.Options = snapshotOpts

			expect, err := getter.NewHTTPGetter(tt.expect...)
			require.NoError(t, err, "failed to setup http client")

			_, u, err := c.ResolveChartVersion(tt.ref, tt.version)
			require.NoError(t, err, "failed with error")

			got, err := getter.NewHTTPGetter(
				append(
					c.Options,
					getter.WithURL(u.String()),
				)...,
			)
			require.NoError(t, err, "failed to create http client")
			assert.Equal(t, expect, got)
		})
	}
}

func TestVerifyChart(t *testing.T) {
	v, err := VerifyChart("testdata/signtest-0.1.0.tgz", "testdata/signtest-0.1.0.tgz.prov", "testdata/helm-test-key.pub")
	require.NoError(t, err)
	// The verification is tested at length in the provenance package. Here,
	// we just want a quick sanity check that the v is not empty.
	assert.NotEmpty(t, v.FileHash, "Digest missing")
}

func TestIsTar(t *testing.T) {
	tests := map[string]bool{
		"foo.tgz":           true,
		"foo/bar/baz.tgz":   true,
		"foo-1.2.3.4.5.tgz": true,
		"foo.tar.gz":        false, // for our purposes
		"foo.tgz.1":         false,
		"footgz":            false,
	}

	for src, expect := range tests {
		assert.Equal(t, expect, isTar(src), "%q should be %t", src, expect)
	}
}

func TestDownloadTo(t *testing.T) {
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/*.tgz*"),
		repotest.WithMiddleware(repotest.BasicAuthMiddleware(t)),
	)
	defer srv.Stop()
	require.NoError(t, srv.CreateIndex())
	require.NoError(t, srv.LinkIndices())

	contentCache := t.TempDir()

	c := ChartDownloader{
		Out:              os.Stderr,
		Verify:           VerifyAlways,
		Keyring:          "testdata/helm-test-key.pub",
		RepositoryConfig: repoConfig,
		RepositoryCache:  repoCache,
		ContentCache:     contentCache,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: repoConfig,
			RepositoryCache:  repoCache,
			ContentCache:     contentCache,
		}),
		Options: []getter.Option{
			getter.WithBasicAuth("username", "password"),
			getter.WithPassCredentialsAll(false),
		},
	}
	cname := "/signtest-0.1.0.tgz"
	dest := srv.Root()
	where, v, err := c.DownloadTo(srv.URL()+cname, "", dest)
	require.NoError(t, err)

	expect := filepath.Join(dest, cname)
	assert.Equalf(t, expect, where, "Expected download to %s, got %s", expect, where)
	assert.NotEmpty(t, v.FileHash, "File hash was empty, but verification is required.")

	_, err = os.Stat(filepath.Join(dest, cname))
	assert.NoError(t, err)
}

func TestDownloadTo_TLS(t *testing.T) {
	// Set up mock server w/ tls enabled
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/*.tgz*"),
		repotest.WithTLSConfig(repotest.MakeTestTLSConfig(t, "../../testdata")),
	)
	defer srv.Stop()
	require.NoError(t, srv.CreateIndex())
	require.NoError(t, srv.LinkIndices())

	repoConfig := filepath.Join(srv.Root(), "repositories.yaml")
	repoCache := srv.Root()
	contentCache := t.TempDir()

	c := ChartDownloader{
		Out:              os.Stderr,
		Verify:           VerifyAlways,
		Keyring:          "testdata/helm-test-key.pub",
		RepositoryConfig: repoConfig,
		RepositoryCache:  repoCache,
		ContentCache:     contentCache,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: repoConfig,
			RepositoryCache:  repoCache,
			ContentCache:     contentCache,
		}),
		Options: []getter.Option{
			getter.WithTLSClientConfig(
				"",
				"",
				filepath.FromSlash("../../testdata/rootca.crt"),
			),
		},
	}
	cname := "test/signtest"
	dest := srv.Root()
	where, v, err := c.DownloadTo(cname, "", dest)
	require.NoError(t, err)

	target := filepath.Join(dest, "signtest-0.1.0.tgz")
	expect := target
	assert.Equalf(t, expect, where, "Expected download to %s, got %s", expect, where)
	assert.NotEmpty(t, v.FileHash, "File hash was empty, but verification is required.")

	_, err = os.Stat(target)
	assert.NoError(t, err)
}

func TestDownloadToCache_RepoInsecureSkipTLSVerify(t *testing.T) {
	// Set up mock server w/ tls enabled. Its CA is not trusted by the downloader.
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/*.tgz*"),
		repotest.WithTLSConfig(repotest.MakeTestTLSConfig(t, "../../testdata")),
	)
	defer srv.Stop()
	require.NoError(t, srv.CreateIndex())
	require.NoError(t, srv.LinkIndices())

	tests := []struct {
		name                  string
		ref                   string
		insecureSkipTLSVerify bool
		expectErr             string
	}{
		{name: "chart reference, skip enabled", ref: "test/signtest", insecureSkipTLSVerify: true},
		{name: "chart reference, skip disabled", ref: "test/signtest", expectErr: "failed to verify certificate"},
		// The URL is listed in the index of the repo, but the user did not name the repo.
		{name: "chart URL, skip enabled", ref: srv.URL() + "/signtest-0.1.0.tgz", insecureSkipTLSVerify: true, expectErr: "failed to verify certificate"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rf, err := repo.LoadFile(filepath.Join(srv.Root(), "repositories.yaml"))
			require.NoError(t, err)
			entry := rf.Get("test")
			require.NotNil(t, entry)
			entry.InsecureSkipTLSVerify = tt.insecureSkipTLSVerify

			repoConfig := filepath.Join(t.TempDir(), "repositories.yaml")
			require.NoError(t, rf.WriteFile(repoConfig, 0o644))
			contentCache := t.TempDir()

			c := ChartDownloader{
				Out:              os.Stderr,
				Verify:           VerifyNever,
				RepositoryConfig: repoConfig,
				RepositoryCache:  srv.Root(),
				ContentCache:     contentCache,
				Getters: getter.All(&cli.EnvSettings{
					RepositoryConfig: repoConfig,
					RepositoryCache:  srv.Root(),
					ContentCache:     contentCache,
				}),
			}

			pth, _, err := c.DownloadToCache(tt.ref, "")
			if tt.expectErr != "" {
				require.ErrorContains(t, err, tt.expectErr)
				return
			}
			require.NoError(t, err)
			assert.FileExists(t, pth)
		})
	}
}

func TestChartDownloader_ReuseKeepsRepoOptionsSeparate(t *testing.T) {
	// Set up mock server w/ tls enabled. Its CA is not trusted by the downloader.
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/*.tgz*"),
		repotest.WithTLSConfig(repotest.MakeTestTLSConfig(t, "../../testdata")),
	)
	defer srv.Stop()
	require.NoError(t, srv.CreateIndex())

	rf := repo.NewFile()
	rf.Add(
		&repo.Entry{Name: "insecure", URL: srv.URL(), InsecureSkipTLSVerify: true},
		&repo.Entry{Name: "strict", URL: srv.URL()},
	)
	repoConfig := filepath.Join(srv.Root(), "repositories.yaml")
	require.NoError(t, rf.WriteFile(repoConfig, 0o644))
	for _, entry := range rf.Repositories {
		require.NoError(t, os.Symlink(
			filepath.Join(srv.Root(), "index.yaml"),
			filepath.Join(srv.Root(), entry.Name+"-index.yaml"),
		))
	}

	tests := []struct {
		name     string
		download func(c *ChartDownloader, ref string) error
	}{
		{name: "DownloadTo", download: func(c *ChartDownloader, ref string) error {
			_, _, err := c.DownloadTo(ref, "", t.TempDir())
			return err
		}},
		{name: "DownloadToCache", download: func(c *ChartDownloader, ref string) error {
			_, _, err := c.DownloadToCache(ref, "")
			return err
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			contentCache := t.TempDir()
			// The spare capacity shows whether the downloader writes into the caller's slice.
			options := make([]getter.Option, 1, 2)
			options[0] = getter.WithInsecureSkipVerifyTLS(false)

			c := ChartDownloader{
				Out:              os.Stderr,
				Verify:           VerifyNever,
				Options:          options,
				RepositoryConfig: repoConfig,
				RepositoryCache:  srv.Root(),
				ContentCache:     contentCache,
				Getters: getter.All(&cli.EnvSettings{
					RepositoryConfig: repoConfig,
					RepositoryCache:  srv.Root(),
					ContentCache:     contentCache,
				}),
			}

			require.NoError(t, tt.download(&c, "insecure/signtest"))
			// A different chart, so that it cannot come from the content cache.
			err := tt.download(&c, "strict/local-subchart")

			assert.Len(t, c.Options, 1)
			assert.Nil(t, options[:2][1])
			require.ErrorContains(t, err, "failed to verify certificate")
		})
	}
}

func TestDownloadTo_VerifyLater(t *testing.T) {
	ensure.HelmHome(t)

	dest := t.TempDir()

	// Set up a fake repo
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/*.tgz*"),
	)
	defer srv.Stop()
	require.NoError(t, srv.LinkIndices())
	contentCache := t.TempDir()

	c := ChartDownloader{
		Out:              os.Stderr,
		Verify:           VerifyLater,
		RepositoryConfig: repoConfig,
		RepositoryCache:  repoCache,
		ContentCache:     contentCache,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: repoConfig,
			RepositoryCache:  repoCache,
			ContentCache:     contentCache,
		}),
	}
	cname := "/signtest-0.1.0.tgz"
	where, _, err := c.DownloadTo(srv.URL()+cname, "", dest)
	require.NoError(t, err)

	expect := filepath.Join(dest, cname)
	assert.Equalf(t, expect, where, "Expected download to %s, got %s", expect, where)

	_, err = os.Stat(filepath.Join(dest, cname))
	require.NoError(t, err)

	_, err = os.Stat(filepath.Join(dest, cname+".prov"))
	require.NoError(t, err)
}

func TestScanReposForURL(t *testing.T) {
	c := ChartDownloader{
		Out:              os.Stderr,
		Verify:           VerifyLater,
		RepositoryConfig: repoConfig,
		RepositoryCache:  repoCache,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: repoConfig,
			RepositoryCache:  repoCache,
		}),
	}

	u := "http://example.com/alpine-0.2.0.tgz"
	rf, err := repo.LoadFile(repoConfig)
	require.NoError(t, err)

	entry, err := c.scanReposForURL(u, rf)
	require.NoError(t, err)

	assert.Equal(t, "testing", entry.Name, "Unexpected repo %q for URL %q", entry.Name, u)

	// A lookup failure should produce an ErrNoOwnerRepo
	u = "https://no.such.repo/foo/bar-1.23.4.tgz"
	_, err = c.scanReposForURL(u, rf)
	require.ErrorIs(t, err, ErrNoOwnerRepo)
}

func TestDownloadToCache(t *testing.T) {
	srv := repotest.NewTempServer(t,
		repotest.WithChartSourceGlob("testdata/*.tgz*"),
	)
	defer srv.Stop()
	require.NoError(t, srv.CreateIndex())
	require.NoError(t, srv.LinkIndices())

	// The repo file needs to point to our server.
	repoFile := filepath.Join(srv.Root(), "repositories.yaml")
	repoCache := srv.Root()
	contentCache := t.TempDir()

	c := ChartDownloader{
		Out:              os.Stderr,
		Verify:           VerifyNever,
		RepositoryConfig: repoFile,
		RepositoryCache:  repoCache,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: repoFile,
			RepositoryCache:  repoCache,
			ContentCache:     contentCache,
		}),
		Cache: &DiskCache{Root: contentCache},
	}

	// Case 1: Chart not in cache, download it.
	t.Run("download and cache chart", func(t *testing.T) {
		// Clear cache for this test
		os.RemoveAll(contentCache)
		os.MkdirAll(contentCache, 0o755)
		c.Cache = &DiskCache{Root: contentCache}

		pth, v, err := c.DownloadToCache("test/signtest", "0.1.0")
		require.NoError(t, err)
		require.NotNil(t, v)

		// Check that the file exists at the returned path
		_, err = os.Stat(pth)
		require.NoError(t, err, "chart should exist at returned path")

		// Check that it's in the cache
		digest, _, err := c.ResolveChartVersion("test/signtest", "0.1.0")
		require.NoError(t, err)

		digestBytes, err := hex.DecodeString(digest)
		require.NoError(t, err)
		var digestArray [sha256.Size]byte
		copy(digestArray[:], digestBytes)

		cachePath, err := c.Cache.Get(digestArray, CacheChart)
		require.NoError(t, err, "chart should now be in cache")
		require.Equal(t, pth, cachePath)
	})

	// Case 2: Chart is in cache, get from cache.
	t.Run("get chart from cache", func(t *testing.T) {
		// The cache should be populated from the previous test.
		// To prove it's coming from cache, we can stop the server.
		// But repotest doesn't support restarting.
		// Let's just call it again and assume it works if it's fast and doesn't error.
		pth, v, err := c.DownloadToCache("test/signtest", "0.1.0")
		require.NoError(t, err)
		require.NotNil(t, v)

		_, err = os.Stat(pth)
		require.NoError(t, err, "chart should exist at returned path")
	})

	// Case 3: Download with verification
	t.Run("download and verify", func(t *testing.T) {
		// Clear cache
		os.RemoveAll(contentCache)
		os.MkdirAll(contentCache, 0o755)
		c.Cache = &DiskCache{Root: contentCache}
		c.Verify = VerifyAlways
		c.Keyring = "testdata/helm-test-key.pub"

		_, v, err := c.DownloadToCache("test/signtest", "0.1.0")
		require.NoError(t, err)
		require.NotNil(t, v)
		require.NotEmpty(t, v.FileHash, "verification should have a file hash")

		// Check that both chart and prov are in cache
		digest, _, err := c.ResolveChartVersion("test/signtest", "0.1.0")
		require.NoError(t, err)

		digestBytes, err := hex.DecodeString(digest)
		require.NoError(t, err)
		var digestArray [sha256.Size]byte
		copy(digestArray[:], digestBytes)

		_, err = c.Cache.Get(digestArray, CacheChart)
		require.NoError(t, err, "chart should be in cache")

		_, err = c.Cache.Get(digestArray, CacheProv)
		require.NoError(t, err, "provenance file should be in cache")

		// Reset for other tests
		c.Verify = VerifyNever
		c.Keyring = ""
	})
}

// The content cache is shared across repositories, so DownloadToCache must key
// downloaded charts by the SHA256 of the bytes actually received, and refuse
// content that does not match the digest advertised by the repository.
func TestDownloadToCacheContentDigest(t *testing.T) {
	chartData, err := os.ReadFile("testdata/signtest-0.1.0.tgz")
	require.NoError(t, err)
	advertisedDigest := sha256.Sum256(chartData)

	tamperedData := []byte("content that does not match the repository index digest")
	tamperedDigest := sha256.Sum256(tamperedData)

	tests := map[string]struct {
		// served replaces the chart content after the index has been generated
		served []byte
		// directURL bypasses the repository index, so no digest is advertised
		directURL bool
		wantErr   string
		// wantCached is the content expected in the cache under its own digest
		wantCached []byte
	}{
		"repository digest matches content": {
			served:     chartData,
			wantCached: chartData,
		},
		"repository digest mismatches content": {
			served:  tamperedData,
			wantErr: "downloaded content digest mismatched",
		},
		"no repository digest": {
			served:     tamperedData,
			directURL:  true,
			wantCached: tamperedData,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			srv := repotest.NewTempServer(t,
				repotest.WithChartSourceGlob("testdata/*.tgz*"),
			)
			defer srv.Stop()
			require.NoError(t, srv.CreateIndex())
			require.NoError(t, srv.LinkIndices())

			// Swap the served chart after indexing so the index digest refers to
			// the original content.
			require.NoError(t, os.WriteFile(filepath.Join(srv.Root(), "signtest-0.1.0.tgz"), tc.served, 0o644))

			repoFile := filepath.Join(srv.Root(), "repositories.yaml")
			repoCache := srv.Root()
			contentCache := t.TempDir()

			c := ChartDownloader{
				Out:              os.Stderr,
				Verify:           VerifyNever,
				RepositoryConfig: repoFile,
				RepositoryCache:  repoCache,
				Getters: getter.All(&cli.EnvSettings{
					RepositoryConfig: repoFile,
					RepositoryCache:  repoCache,
					ContentCache:     contentCache,
				}),
				Cache: &DiskCache{Root: contentCache},
			}

			ref, version := "test/signtest", "0.1.0"
			if tc.directURL {
				ref, version = srv.URL()+"/signtest-0.1.0.tgz", ""
			}

			pth, _, err := c.DownloadToCache(ref, version)

			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)

				// Nothing may be written to the cache, in particular not under
				// the digest the repository advertised.
				_, err = c.Cache.Get(advertisedDigest, CacheChart)
				assert.True(t, os.IsNotExist(err), "advertised digest slot must not be populated")
				_, err = c.Cache.Get(tamperedDigest, CacheChart)
				assert.True(t, os.IsNotExist(err), "mismatched content must not be cached")
				return
			}
			require.NoError(t, err)

			cachePath, err := c.Cache.Get(sha256.Sum256(tc.wantCached), CacheChart)
			require.NoError(t, err, "chart should be cached under the digest of its content")
			assert.Equal(t, cachePath, pth)

			got, err := os.ReadFile(pth)
			require.NoError(t, err)
			assert.Equal(t, tc.wantCached, got)
		})
	}
}

func TestDownloadToCachePassesOptionsToProvenance(t *testing.T) {
	chartData, err := os.ReadFile("testdata/signtest-0.1.0.tgz")
	require.NoError(t, err)
	provData, err := os.ReadFile("testdata/signtest-0.1.0.tgz.prov")
	require.NoError(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		if !ok || username != "username" || password != "password" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/signtest-0.1.0.tgz":
			_, _ = w.Write(chartData)
		case "/signtest-0.1.0.tgz.prov":
			_, _ = w.Write(provData)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	contentCache := t.TempDir()
	c := ChartDownloader{
		Out:              os.Stderr,
		Verify:           VerifyLater,
		RepositoryConfig: repoConfig,
		RepositoryCache:  repoCache,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: repoConfig,
			RepositoryCache:  repoCache,
			ContentCache:     contentCache,
		}),
		Options: []getter.Option{
			getter.WithBasicAuth("username", "password"),
		},
		Cache: &DiskCache{Root: contentCache},
	}

	_, _, err = c.DownloadToCache(srv.URL+"/signtest-0.1.0.tgz", "")
	require.NoError(t, err)

	digest := sha256.Sum256(chartData)
	_, err = c.Cache.Get(digest, CacheProv)
	require.NoError(t, err, "provenance file should be in cache")
}

func TestDownloadTo_VerifyAlways_MissingProv(t *testing.T) {
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/local-subchart-0.1.0.tgz"),
	)
	defer srv.Stop()
	require.NoError(t, srv.CreateIndex())
	require.NoError(t, srv.LinkIndices())

	contentCache := t.TempDir()
	dest := t.TempDir()

	repoFile := filepath.Join(srv.Root(), "repositories.yaml")
	repoCache := srv.Root()

	c := ChartDownloader{
		Out:              os.Stderr,
		Verify:           VerifyAlways,
		Keyring:          "testdata/helm-test-key.pub",
		RepositoryConfig: repoFile,
		RepositoryCache:  repoCache,
		ContentCache:     contentCache,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: repoFile,
			RepositoryCache:  repoCache,
			ContentCache:     contentCache,
		}),
	}

	_, _, err := c.DownloadTo("test/local-subchart", "0.1.0", dest)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to fetch provenance")
}

func TestDownloadToCache_VerifyAlways_MissingProv(t *testing.T) {
	srv := repotest.NewTempServer(t,
		repotest.WithChartSourceGlob("testdata/local-subchart-0.1.0.tgz"),
	)
	defer srv.Stop()
	require.NoError(t, srv.CreateIndex())
	require.NoError(t, srv.LinkIndices())

	repoFile := filepath.Join(srv.Root(), "repositories.yaml")
	repoCache := srv.Root()
	contentCache := t.TempDir()

	c := ChartDownloader{
		Out:              os.Stderr,
		Verify:           VerifyAlways,
		Keyring:          "testdata/helm-test-key.pub",
		RepositoryConfig: repoFile,
		RepositoryCache:  repoCache,
		Getters: getter.All(&cli.EnvSettings{
			RepositoryConfig: repoFile,
			RepositoryCache:  repoCache,
			ContentCache:     contentCache,
		}),
		Cache: &DiskCache{Root: contentCache},
	}

	_, _, err := c.DownloadToCache("test/local-subchart", "0.1.0")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to fetch provenance")
}

func TestStripDigestAlgorithm(t *testing.T) {
	tests := map[string]struct {
		input    string
		expected string
	}{
		"sha256 prefixed digest": {
			input:    "sha256:aef46c66a7f2d5a12a7e3f54a64790daf5c9a9e66af3f46955efdaa6c900341d",
			expected: "aef46c66a7f2d5a12a7e3f54a64790daf5c9a9e66af3f46955efdaa6c900341d",
		},
		"sha512 prefixed digest": {
			input:    "sha512:abcdef1234567890",
			expected: "abcdef1234567890",
		},
		"plain hex digest without prefix": {
			input:    "aef46c66a7f2d5a12a7e3f54a64790daf5c9a9e66af3f46955efdaa6c900341d",
			expected: "aef46c66a7f2d5a12a7e3f54a64790daf5c9a9e66af3f46955efdaa6c900341d",
		},
		"empty string": {
			input:    "",
			expected: "",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result := stripDigestAlgorithm(tt.input)
			assert.Equalf(t, tt.expected, result, "stripDigestAlgorithm(%q) = %q, want %q", tt.input, result, tt.expected)
		})
	}
}
