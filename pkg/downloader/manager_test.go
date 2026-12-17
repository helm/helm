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
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	"helm.sh/helm/v4/pkg/getter"
	"helm.sh/helm/v4/pkg/repo/v1"
	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

func TestVersionEquals(t *testing.T) {
	tests := []struct {
		name, v1, v2 string
		expect       bool
	}{
		{name: "semver match", v1: "1.2.3-beta.11", v2: "1.2.3-beta.11", expect: true},
		{name: "semver match, build info", v1: "1.2.3-beta.11+a", v2: "1.2.3-beta.11+b", expect: true},
		{name: "string match", v1: "abcdef123", v2: "abcdef123", expect: true},
		{name: "semver mismatch", v1: "1.2.3-beta.11", v2: "1.2.3-beta.22", expect: false},
		{name: "semver mismatch, invalid semver", v1: "1.2.3-beta.11", v2: "stinkycheese", expect: false},
	}

	for _, tt := range tests {
		assert.Equal(t, tt.expect, versionEquals(tt.v1, tt.v2), "%s: failed comparison of %q and %q (expect equal: %t)", tt.name, tt.v1, tt.v2, tt.expect)
	}
}

func TestFindChartURL(t *testing.T) {
	var b bytes.Buffer
	m := &Manager{
		Out:              &b,
		RepositoryConfig: repoConfig,
		RepositoryCache:  repoCache,
	}
	repos, err := m.loadChartRepositories()
	require.NoError(t, err)

	t.Run("a public chart", func(t *testing.T) {
		got, err := m.findChartURL("alpine", "0.1.0", "http://example.com/charts", repos)
		require.NoError(t, err)

		assert.Equal(t, "https://charts.helm.sh/stable/alpine-0.1.0.tgz", got.URL, "Unexpected URL %q", got.URL)
		assert.Empty(t, got.Username, "Unexpected username %q", got.Username)
		assert.Empty(t, got.Password, "Unexpected password %q", got.Password)
		assert.False(t, got.PassCredentialsAll, "Unexpected passcredentialsall %t", got.PassCredentialsAll)
		assert.False(t, got.InsecureSkipTLSVerify, "Unexpected insecureSkipTLSVerify %t", got.InsecureSkipTLSVerify)
	})

	t.Run("a chart of a repository with TLS settings", func(t *testing.T) {
		got, err := m.findChartURL("tlsfoo", "1.2.3", "https://example-https-insecureskiptlsverify.com", repos)
		require.NoError(t, err)

		assert.True(t, got.InsecureSkipTLSVerify, "Unexpected insecureSkipTLSVerify %t", got.InsecureSkipTLSVerify)
		assert.Equal(t, "https://example.com/tlsfoo-1.2.3.tgz", got.URL, "Unexpected URL %q", got.URL)
		assert.Empty(t, got.Username, "Unexpected username %q", got.Username)
		assert.Empty(t, got.Password, "Unexpected password %q", got.Password)
		assert.False(t, got.PassCredentialsAll, "Unexpected passcredentialsall %t", got.PassCredentialsAll)
	})

	t.Run("a chart with a relative URL", func(t *testing.T) {
		got, err := m.findChartURL("foo", "1.2.3", "http://example.com/helm", repos)
		require.NoError(t, err)

		assert.Equal(t, "http://example.com/helm/charts/foo-1.2.3.tgz", got.URL, "Unexpected URL %q", got.URL)
		assert.Empty(t, got.Username, "Unexpected username %q", got.Username)
		assert.Empty(t, got.Password, "Unexpected password %q", got.Password)
		assert.False(t, got.PassCredentialsAll, "Unexpected passcredentialsall %t", got.PassCredentialsAll)
		assert.False(t, got.InsecureSkipTLSVerify, "Unexpected insecureSkipTLSVerify %t", got.InsecureSkipTLSVerify)
	})
}

// TestFindChartURL_OCIIndex covers a chart of a repository that is configured
// with the reference of an index artifact in an OCI registry. The chart is
// looked up in the cached index of the repository, and is pulled from the
// registry by the URL of its entry. A dependency on an OCI repository that is
// not configured is pulled from a repository under the given reference.
func TestFindChartURL_OCIIndex(t *testing.T) {
	m := &Manager{
		Out:              new(bytes.Buffer),
		RepositoryConfig: ociIndexRepoConfig,
		RepositoryCache:  ociIndexRepoCache,
	}
	repos, err := m.loadChartRepositories()
	require.NoError(t, err)

	const digest020 = "0e6661f193211d7a5206918d42f5c2a9470b737d7dd4f82c1aa12f0c4d4c8b0a2"
	tests := []struct {
		name    string
		chart   string
		version string
		repoURL string
		want    chartURLResult
	}{
		{
			name:    "a chart of the configured repository",
			chart:   "ocichart",
			version: "0.2.0",
			repoURL: "oci://h.io/team/index",
			want: chartURLResult{
				URL:       "oci://h.io/team/ocichart:0.2.0",
				Username:  "platform-user",
				Password:  "platform-pass",
				Digest:    digest020,
				PlainHTTP: true,
				OCIIndex:  true,
			},
		},
		{
			name:    "the same repository, by a reference with its default tag",
			chart:   "ocichart",
			version: "0.2.0",
			repoURL: "oci://h.io/team/index:latest",
			want: chartURLResult{
				URL:       "oci://h.io/team/ocichart:0.2.0",
				Username:  "platform-user",
				Password:  "platform-pass",
				Digest:    digest020,
				PlainHTTP: true,
				OCIIndex:  true,
			},
		},
		{
			name:    "a chart that the index lists on another registry",
			chart:   "otherchart",
			version: "1.0.0",
			repoURL: "oci://h.io/team/index",
			want: chartURLResult{
				URL:       "oci://other.io/x/otherchart:1.0.0",
				Username:  "platform-user",
				Password:  "platform-pass",
				Digest:    "0e6661f193211d7a5206918d42f5c2a9470b737d7dd4f82c1aa12f0c4d4c8b0a3",
				PlainHTTP: true,
				OCIIndex:  true,
			},
		},
		{
			name:    "a repository that is not configured",
			chart:   "ocichart",
			version: "0.2.0",
			repoURL: "oci://other.io/x",
			want: chartURLResult{
				URL: "oci://other.io/x/ocichart:0.2.0",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := m.findChartURL(tt.chart, tt.version, tt.repoURL, repos)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("a chart that the index does not list", func(t *testing.T) {
		_, err := m.findChartURL("missing", "0.2.0", "oci://h.io/team/index", repos)
		require.ErrorContains(t, err, "entry not found")
	})
}

// ociIndexRepoConfig and ociIndexRepoCache are the repositories file and the
// cache of the index fixture of OCI repositories. The index is cached for the
// repository "platform", whose URL is oci://h.io/team/index.
const (
	ociIndexRepoConfig = "testdata/oci-index/repositories.yaml"
	ociIndexRepoCache  = "testdata/oci-index/repository"
)

// TestGetRepoNames_OCIIndex covers dependencies on a chart repository that is
// configured with the reference of an index artifact in an OCI registry. Such
// a dependency is resolved through the cached index of the repository when it
// names the repository by its alias, or by a reference that differs from the
// configured one by the default tag or by a trailing slash only. Any other
// OCI reference is a repository of its own, as before.
func TestGetRepoNames_OCIIndex(t *testing.T) {
	m := &Manager{
		Out:              new(bytes.Buffer),
		RepositoryConfig: ociIndexRepoConfig,
		RepositoryCache:  ociIndexRepoCache,
	}
	tests := []struct {
		name           string
		repository     string
		wantRepo       string
		wantRepository string
	}{
		{
			name:           "alias (@)",
			repository:     "@platform",
			wantRepo:       "platform",
			wantRepository: "oci://h.io/team/index",
		},
		{
			name:           "alias (alias:)",
			repository:     "alias:platform",
			wantRepo:       "platform",
			wantRepository: "oci://h.io/team/index",
		},
		{
			name:           "the configured reference",
			repository:     "oci://h.io/team/index",
			wantRepo:       "platform",
			wantRepository: "oci://h.io/team/index",
		},
		{
			name:           "the configured reference with its default tag",
			repository:     "oci://h.io/team/index:latest",
			wantRepo:       "platform",
			wantRepository: "oci://h.io/team/index:latest",
		},
		{
			name:           "the configured reference with a trailing slash",
			repository:     "oci://h.io/team/index/",
			wantRepo:       "platform",
			wantRepository: "oci://h.io/team/index/",
		},
		{
			name:           "a prefix of the configured reference",
			repository:     "oci://h.io/team",
			wantRepo:       "oci://h.io/team",
			wantRepository: "oci://h.io/team",
		},
		{
			name:           "another registry",
			repository:     "oci://other.io/x",
			wantRepo:       "oci://other.io/x",
			wantRepository: "oci://other.io/x",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := []*chart.Dependency{{Name: "ocichart", Repository: tt.repository}}

			repoNames, err := m.resolveRepoNames(deps)
			require.NoError(t, err)
			assert.Equal(t, tt.wantRepo, repoNames["ocichart"], "repository of the dependency")
			assert.Equal(t, tt.wantRepository, deps[0].Repository, "the dependency was rewritten")
		})
	}
}

func TestDownloadAll(t *testing.T) {
	chartPath := t.TempDir()
	m := &Manager{
		Out:              new(bytes.Buffer),
		RepositoryConfig: repoConfig,
		RepositoryCache:  repoCache,
		ChartPath:        chartPath,
	}
	signtest, err := loader.LoadDir(filepath.Join("testdata", "signtest"))
	require.NoError(t, err)
	require.NoError(t, chartutil.SaveDir(signtest, filepath.Join(chartPath, "testdata")))

	local, err := loader.LoadDir(filepath.Join("testdata", "local-subchart"))
	require.NoError(t, err)
	require.NoError(t, chartutil.SaveDir(local, filepath.Join(chartPath, "charts")))

	signDep := &chart.Dependency{
		Name:       signtest.Name(),
		Repository: "file://./testdata/signtest",
		Version:    signtest.Metadata.Version,
	}
	localDep := &chart.Dependency{
		Name:       local.Name(),
		Repository: "",
		Version:    local.Metadata.Version,
	}

	// create a 'tmpcharts' directory to test #5567
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "tmpcharts"), 0o755))
	require.NoError(t, m.downloadAll([]*chart.Dependency{signDep, localDep}))

	_, err = os.Stat(filepath.Join(chartPath, "charts", "signtest-0.1.0.tgz"))
	require.NotErrorIs(t, err, fs.ErrNotExist)

	// A chart with a bad name like this cannot be loaded and saved. Handling in
	// the loading and saving will return an error about the invalid name. In
	// this case, the chart needs to be created directly.
	badchartyaml := `apiVersion: v2
description: A Helm chart for Kubernetes
name: ../bad-local-subchart
version: 0.1.0`
	require.NoError(t, os.MkdirAll(filepath.Join(chartPath, "testdata", "bad-local-subchart"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(chartPath, "testdata", "bad-local-subchart", "Chart.yaml"), []byte(badchartyaml), 0o644))

	badLocalDep := &chart.Dependency{
		Name:       "../bad-local-subchart",
		Repository: "file://./testdata/bad-local-subchart",
		Version:    "0.1.0",
	}
	require.Error(t, m.downloadAll([]*chart.Dependency{badLocalDep}), "Expected error for bad dependency name")
}

func TestUpdateBeforeBuild(t *testing.T) {
	// Set up a fake repo
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/*.tgz*"),
	)
	defer srv.Stop()
	require.NoError(t, srv.LinkIndices())
	dir := func(p ...string) string {
		return filepath.Join(append([]string{srv.Root()}, p...)...)
	}

	// Save dep
	d := &chart.Chart{
		Metadata: &chart.Metadata{
			Name:       "dep-chart",
			Version:    "0.1.0",
			APIVersion: "v1",
		},
	}
	require.NoError(t, chartutil.SaveDir(d, dir()))
	// Save a chart
	c := &chart.Chart{
		Metadata: &chart.Metadata{
			Name:       "with-dependency",
			Version:    "0.1.0",
			APIVersion: "v2",
			Dependencies: []*chart.Dependency{{
				Name:       d.Metadata.Name,
				Version:    ">=0.1.0",
				Repository: "file://../dep-chart",
			}},
		},
	}
	require.NoError(t, chartutil.SaveDir(c, dir()))

	// Set-up a manager
	b := bytes.NewBuffer(nil)
	g := getter.Providers{getter.Provider{
		Schemes: []string{"http", "https"},
		New:     getter.NewHTTPGetter,
	}}
	m := &Manager{
		ChartPath:        dir(c.Metadata.Name),
		Out:              b,
		Getters:          g,
		RepositoryConfig: dir("repositories.yaml"),
		RepositoryCache:  dir(),
	}

	// Update before Build. see issue: https://github.com/helm/helm/issues/7101
	require.NoError(t, m.Update())
	require.NoError(t, m.Build())
}

// TestUpdateWithNoRepo is for the case of a dependency that has no repo listed.
// This happens when the dependency is in the charts directory and does not need
// to be fetched.
func TestUpdateWithNoRepo(t *testing.T) {
	// Set up a fake repo
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/*.tgz*"),
	)
	defer srv.Stop()
	require.NoError(t, srv.LinkIndices())
	dir := func(p ...string) string {
		return filepath.Join(append([]string{srv.Root()}, p...)...)
	}

	// Setup the dependent chart
	d := &chart.Chart{
		Metadata: &chart.Metadata{
			Name:       "dep-chart",
			Version:    "0.1.0",
			APIVersion: "v1",
		},
	}

	// Save a chart with the dependency
	c := &chart.Chart{
		Metadata: &chart.Metadata{
			Name:       "with-dependency",
			Version:    "0.1.0",
			APIVersion: "v2",
			Dependencies: []*chart.Dependency{{
				Name:    d.Metadata.Name,
				Version: "0.1.0",
			}},
		},
	}
	require.NoError(t, chartutil.SaveDir(c, dir()))

	// Save dependent chart into the parents charts directory. If the chart is
	// not in the charts directory Helm will return an error that it is not
	// found.
	require.NoError(t, chartutil.SaveDir(d, dir(c.Metadata.Name, "charts")))

	// Set-up a manager
	b := bytes.NewBuffer(nil)
	g := getter.Providers{getter.Provider{
		Schemes: []string{"http", "https"},
		New:     getter.NewHTTPGetter,
	}}
	m := &Manager{
		ChartPath:        dir(c.Metadata.Name),
		Out:              b,
		Getters:          g,
		RepositoryConfig: dir("repositories.yaml"),
		RepositoryCache:  dir(),
	}

	// Test the update
	require.NoError(t, m.Update())
}

// This function is the skeleton test code of failing tests for #6416 and #6871 and bugs due to #5874.
//
// This function is used by below tests that ensures success of build operation
// with optional fields, alias, condition, tags, and even with ranged version.
// Parent chart includes local-subchart 0.1.0 subchart from a fake repository, by default.
// If each of these main fields (name, version, repository) is not supplied by dep param, default value will be used.
func checkBuildWithOptionalFields(t *testing.T, chartName string, dep chart.Dependency) {
	t.Helper()
	// Set up a fake repo
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/*.tgz*"),
	)
	defer srv.Stop()
	require.NoError(t, srv.LinkIndices())
	dir := func(p ...string) string {
		return filepath.Join(append([]string{srv.Root()}, p...)...)
	}

	// Set main fields if not exist
	if dep.Name == "" {
		dep.Name = "local-subchart"
	}
	if dep.Version == "" {
		dep.Version = "0.1.0"
	}
	if dep.Repository == "" {
		dep.Repository = srv.URL()
	}

	// Save a chart
	c := &chart.Chart{
		Metadata: &chart.Metadata{
			Name:         chartName,
			Version:      "0.1.0",
			APIVersion:   "v2",
			Dependencies: []*chart.Dependency{&dep},
		},
	}
	require.NoError(t, chartutil.SaveDir(c, dir()))

	// Set-up a manager
	b := bytes.NewBuffer(nil)
	g := getter.Providers{getter.Provider{
		Schemes: []string{"http", "https"},
		New:     getter.NewHTTPGetter,
	}}
	contentCache := t.TempDir()
	m := &Manager{
		ChartPath:        dir(chartName),
		Out:              b,
		Getters:          g,
		RepositoryConfig: dir("repositories.yaml"),
		RepositoryCache:  dir(),
		ContentCache:     contentCache,
	}

	// First build will update dependencies and create Chart.lock file.
	require.NoError(t, m.Build())

	// Second build should be passed. See PR #6655.
	require.NoError(t, m.Build())
}

func TestBuild_WithoutOptionalFields(t *testing.T) {
	// Dependency has main fields only (name/version/repository)
	checkBuildWithOptionalFields(t, "without-optional-fields", chart.Dependency{})
}

func TestBuild_WithSemVerRange(t *testing.T) {
	// Dependency version is the form of SemVer range
	checkBuildWithOptionalFields(t, "with-semver-range", chart.Dependency{
		Version: ">=0.1.0",
	})
}

func TestBuild_WithAlias(t *testing.T) {
	// Dependency has an alias
	checkBuildWithOptionalFields(t, "with-alias", chart.Dependency{
		Alias: "local-subchart-alias",
	})
}

func TestBuild_WithCondition(t *testing.T) {
	// Dependency has a condition
	checkBuildWithOptionalFields(t, "with-condition", chart.Dependency{
		Condition: "some.condition",
	})
}

func TestBuild_WithTags(t *testing.T) {
	// Dependency has several tags
	checkBuildWithOptionalFields(t, "with-tags", chart.Dependency{
		Tags: []string{"tag1", "tag2"},
	})
}

// Failing test for #6871
func TestBuild_WithRepositoryAlias(t *testing.T) {
	// Dependency repository is aliased in Chart.yaml
	checkBuildWithOptionalFields(t, "with-repository-alias", chart.Dependency{
		Repository: "@test",
	})
}

func TestErrRepoNotFound_Error(t *testing.T) {
	type fields struct {
		Repos []string
	}
	tests := []struct {
		name   string
		fields fields
		want   string
	}{
		{
			name: "OK",
			fields: fields{
				Repos: []string{"https://charts1.example.com", "https://charts2.example.com"},
			},
			want: "no repository definition for https://charts1.example.com, https://charts2.example.com",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := ErrRepoNotFound{
				Repos: tt.fields.Repos,
			}
			assert.EqualError(t, e, tt.want)
		})
	}
}

func TestKey(t *testing.T) {
	tests := []struct {
		name   string
		expect string
	}{
		{
			name:   "file:////tmp",
			expect: "afeed3459e92a874f6373aca264ce1459bfa91f9c1d6612f10ae3dc2ee955df3",
		},
		{
			name:   "https://example.com/charts",
			expect: "7065c57c94b2411ad774638d76823c7ccb56415441f5ab2f5ece2f3845728e5d",
		},
		{
			name:   "foo/bar/baz",
			expect: "15c46a4f8a189ae22f36f201048881d6c090c93583bedcf71f5443fdef224c82",
		},
	}

	for _, tt := range tests {
		o, err := key(tt.name)
		require.NoError(t, err, "unable to generate key for %q", tt.name)
		assert.Equal(t, tt.expect, o, "wrong key name generated for %q, expected %q but got %q", tt.name, tt.expect, o)
	}
}

// Test dedupeRepos tests that the dedupeRepos function correctly deduplicates
func TestDedupeRepos(t *testing.T) {
	tests := []struct {
		name  string
		repos []*repo.Entry
		want  []*repo.Entry
	}{
		{
			name: "no duplicates",
			repos: []*repo.Entry{
				{
					URL: "https://example.com/charts",
				},
				{
					URL: "https://example.com/charts2",
				},
			},
			want: []*repo.Entry{
				{
					URL: "https://example.com/charts",
				},
				{
					URL: "https://example.com/charts2",
				},
			},
		},
		{
			name: "duplicates",
			repos: []*repo.Entry{
				{
					URL: "https://example.com/charts",
				},
				{
					URL: "https://example.com/charts",
				},
			},
			want: []*repo.Entry{
				{
					URL: "https://example.com/charts",
				},
			},
		},
		{
			name: "duplicates with trailing slash",
			repos: []*repo.Entry{
				{
					URL: "https://example.com/charts",
				},
				{
					URL: "https://example.com/charts/",
				},
			},
			want: []*repo.Entry{
				{
					// the last one wins
					URL: "https://example.com/charts/",
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := dedupeRepos(tt.repos)
			assert.ElementsMatch(t, tt.want, got)
		})
	}
}

func TestWriteLock(t *testing.T) {
	fixedTime, err := time.Parse(time.RFC3339, "2025-07-04T00:00:00Z")
	require.NoError(t, err)
	lock := &chart.Lock{
		Generated: fixedTime,
		Digest:    "sha256:12345",
		Dependencies: []*chart.Dependency{
			{
				Name:       "fantastic-chart",
				Version:    "1.2.3",
				Repository: "https://example.com/charts",
			},
		},
	}
	expectedContent, err := yaml.Marshal(lock)
	require.NoError(t, err)

	t.Run("v2 lock file", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, writeLock(dir, lock, false))

		lockfilePath := filepath.Join(dir, "Chart.lock")
		_, err = os.Stat(lockfilePath)
		require.NoError(t, err, "Chart.lock should exist")

		content, err := os.ReadFile(lockfilePath)
		require.NoError(t, err)
		assert.Equal(t, expectedContent, content)

		// Check that requirements.lock does not exist
		_, err = os.Stat(filepath.Join(dir, "requirements.lock"))
		require.Error(t, err)
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("v1 lock file", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, writeLock(dir, lock, true))

		lockfilePath := filepath.Join(dir, "requirements.lock")
		_, err = os.Stat(lockfilePath)
		require.NoError(t, err, "requirements.lock should exist")

		content, err := os.ReadFile(lockfilePath)
		require.NoError(t, err)
		assert.Equal(t, expectedContent, content)

		// Check that Chart.lock does not exist
		_, err = os.Stat(filepath.Join(dir, "Chart.lock"))
		require.Error(t, err)
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("overwrite existing lock file", func(t *testing.T) {
		dir := t.TempDir()
		lockfilePath := filepath.Join(dir, "Chart.lock")
		require.NoError(t, os.WriteFile(lockfilePath, []byte("old content"), 0o644))
		require.NoError(t, writeLock(dir, lock, false))

		content, err := os.ReadFile(lockfilePath)
		require.NoError(t, err)
		assert.Equal(t, expectedContent, content)
	})

	t.Run("lock file is a symlink", func(t *testing.T) {
		dir := t.TempDir()
		dummyFile := filepath.Join(dir, "dummy.txt")
		require.NoError(t, os.WriteFile(dummyFile, []byte("dummy"), 0o644))

		lockfilePath := filepath.Join(dir, "Chart.lock")
		require.NoError(t, os.Symlink(dummyFile, lockfilePath))
		assert.ErrorContains(t, writeLock(dir, lock, false), "the Chart.lock file is a symlink to")
	})

	t.Run("chart path is not a directory", func(t *testing.T) {
		dir := t.TempDir()
		filePath := filepath.Join(dir, "not-a-dir")
		require.NoError(t, os.WriteFile(filePath, []byte("file"), 0o644))
		assert.Error(t, writeLock(filePath, lock, false))
	})
}
