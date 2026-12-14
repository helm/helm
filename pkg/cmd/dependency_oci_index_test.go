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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	"helm.sh/helm/v4/pkg/provenance"
	"helm.sh/helm/v4/pkg/repo/v1"
	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

// ociDependentParent saves a chart named "parent" in dir. It depends on the
// chart of the OCI fixtures, with the version range ^0.1, through repository.
// It returns the path of the chart.
func ociDependentParent(t *testing.T, dir, repository string) string {
	t.Helper()

	c := &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2,
			Name:       "parent",
			Version:    "0.1.0",
			Dependencies: []*chart.Dependency{
				{Name: "oci-dependent-chart", Version: "^0.1", Repository: repository},
			},
		},
	}
	require.NoError(t, chartutil.SaveDir(c, dir))
	return filepath.Join(dir, c.Name())
}

// ociDependencyFixture is a chart that depends on the chart of the OCI index
// fixture through the repository "platform", which is configured with the
// index artifact of the fixture.
//
// The repositories file, the cache of the indexes, the cache of charts and
// the chart are in one directory.
type ociDependencyFixture struct {
	srv       *repotest.OCIServer
	dir       string
	chartPath string
	// indexRef is the reference of the index artifact, as the repository
	// "platform" is configured with it.
	indexRef string
	// indexData is the index of the repository, as the fixture pushed it.
	indexData []byte
}

// newOCIDependencyFixture starts the OCI index fixture, adds its index artifact
// as the repository "platform", and saves a chart that depends on the chart
// of the fixture through repository. In repository, %s is replaced with the
// reference of the index artifact, without the oci:// prefix and without its
// tag.
//
// With entryCredentials, the repository has the credentials of the registry
// of the fixture. Without them, the repository is read with the login that
// the fixture stores in the registry config of its directory.
func newOCIDependencyFixture(t *testing.T, repository string, entryCredentials bool) *ociDependencyFixture {
	t.Helper()
	defer resetEnv()()

	srv, indexRef, _, indexData := ociIndexFixture(t)
	dir := t.TempDir()
	entryFlags := "--plain-http --registry-config " + filepath.Join(srv.Dir, "config.json")
	if entryCredentials {
		entryFlags = fmt.Sprintf("--plain-http --username %s --password %s", srv.TestUsername, srv.TestPassword)
	}
	_, out, err := executeActionCommandC(storageFixture(), ociRepoAdd("platform", indexRef, dir, entryFlags))
	require.NoError(t, err, "output: %s", out)

	if strings.Contains(repository, "%s") {
		// A dependency can name the index artifact without its default tag.
		repository = fmt.Sprintf(repository, strings.TrimSuffix(indexRef, ":latest"))
	}

	return &ociDependencyFixture{
		srv:       srv,
		dir:       dir,
		chartPath: ociDependentParent(t, dir, repository),
		indexRef:  indexRef,
		indexData: indexData,
	}
}

// noLogin is a registry config for the commands of a test that must not have
// any credentials: the file does not exist.
func (f *ociDependencyFixture) noLogin() string {
	return filepath.Join(f.dir, "registry.json")
}

// dependencyCmd returns a command of the dependency subcommands for the chart
// of the fixture, with registryConfig as its registry config.
func (f *ociDependencyFixture) dependencyCmd(subcommand, registryConfig string) string {
	return fmt.Sprintf("dependency %s %s %s --registry-config %s",
		subcommand, f.chartPath, ociRepoFilesFlags(f.dir), registryConfig)
}

// update runs "helm dependency update" on the chart of the fixture, without
// any stored credentials.
func (f *ociDependencyFixture) update(t *testing.T) string {
	t.Helper()
	_, out, err := executeActionCommand(f.dependencyCmd("update", f.noLogin()))
	require.NoError(t, err, "output: %s", out)
	return out
}

// chartFile is the path of the archive of the dependency in the charts
// directory of the chart.
func (f *ociDependencyFixture) chartFile() string {
	return filepath.Join(f.chartPath, "charts", "oci-dependent-chart-0.1.0.tgz")
}

// lock reads the lock file of the chart of the fixture.
func (f *ociDependencyFixture) lock(t *testing.T) *chart.Lock {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(f.chartPath, "Chart.lock"))
	require.NoError(t, err)
	lock := &chart.Lock{}
	require.NoError(t, yaml.Unmarshal(data, lock))
	return lock
}

// assertChartDownloaded checks that the charts directory of the chart holds
// the archive of the dependency, and that it is the chart of the test data.
func (f *ociDependencyFixture) assertChartDownloaded(t *testing.T) {
	t.Helper()

	require.FileExists(t, f.chartFile())
	digest, err := provenance.DigestFile(f.chartFile())
	require.NoError(t, err)
	assert.Equal(t, ociChartDigest(t), digest, "the charts directory holds another chart than the one the index lists")
}

// TestDependencyUpdate_OCIIndex updates the dependencies of a chart that
// depends on a chart of a repository whose index is an artifact in an OCI
// registry. The version comes from the cached index of the repository, and
// the chart is pulled from the registry. The registry needs a login and is
// reached over plain HTTP.
func TestDependencyUpdate_OCIIndex(t *testing.T) {
	tests := []struct {
		name string
		// dependency is the repository of the dependency in Chart.yaml.
		dependency string
		// withLogin: the repository has no credentials. The login of the
		// registry is in the registry config of the command.
		withLogin bool
		// wantRepository is the repository of the dependency in Chart.lock.
		// The alias is replaced by the reference of the repository.
		wantRepository string
	}{
		{
			name:           "by alias",
			dependency:     "@platform",
			wantRepository: "%s:latest",
		},
		{
			name:           "by the reference of the repository",
			dependency:     "%s",
			wantRepository: "%s",
		},
		{
			name:           "by the reference of the repository with its default tag",
			dependency:     "%s:latest",
			wantRepository: "%s:latest",
		},
		{
			name:           "by alias, with the login of the registry config",
			dependency:     "@platform",
			withLogin:      true,
			wantRepository: "%s:latest",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOCIDependencyFixture(t, tt.dependency, !tt.withLogin)
			indexRef := strings.TrimSuffix(f.indexRef, ":latest")

			registryConfig := f.noLogin()
			if tt.withLogin {
				registryConfig = filepath.Join(f.srv.Dir, "config.json")
			}
			_, out, err := executeActionCommand(f.dependencyCmd("update", registryConfig))
			require.NoError(t, err, "output: %s", out)

			f.assertChartDownloaded(t)
			lock := f.lock(t)
			require.Len(t, lock.Dependencies, 1)
			dep := lock.Dependencies[0]
			assert.Equal(t, "oci-dependent-chart", dep.Name)
			assert.Equal(t, "0.1.0", dep.Version, "the version comes from the index")
			assert.Equal(t, fmt.Sprintf(tt.wantRepository, indexRef), dep.Repository)
		})
	}
}

// TestDependencyBuild_OCIIndex builds the dependencies of a chart from its
// lock file, for a dependency on a chart of a repository whose index is an
// artifact in an OCI registry.
func TestDependencyBuild_OCIIndex(t *testing.T) {
	f := newOCIDependencyFixture(t, "@platform", true)
	f.update(t)
	require.NoError(t, os.Remove(f.chartFile()))

	_, out, err := executeActionCommand(f.dependencyCmd("build", f.noLogin()))
	require.NoError(t, err, "output: %s", out)
	f.assertChartDownloaded(t)
}

// TestDependencyBuild_OCIIndexRepoRemoved builds the dependencies of a chart
// whose dependency names a repository by its alias, after that repository
// was removed. The dependency cannot be resolved, and the error names the
// alias.
func TestDependencyBuild_OCIIndexRepoRemoved(t *testing.T) {
	f := newOCIDependencyFixture(t, "@platform", true)
	f.update(t)

	_, out, err := executeActionCommand("repo remove platform --repository-config " + filepath.Join(f.dir, "repositories.yaml"))
	require.NoError(t, err, "output: %s", out)

	_, out, err = executeActionCommand(f.dependencyCmd("build", f.noLogin()))
	require.ErrorContains(t, err, "no repository definition for @platform")
	t.Logf("output: %s", out)
}

// TestDependencyUpdate_OCIIndexCrossHostUsesSharedClient updates a chart that
// depends on a chart repository whose index is in one registry and that lists
// its chart in another. The chart is pulled through the registry client of
// the command line, with the credentials of the registry config. The other
// registry must receive its own stored credentials, and never those of the
// repository: the settings of the repository apply to its own registry only.
func TestDependencyUpdate_OCIIndexCrossHostUsesSharedClient(t *testing.T) {
	entryFlags := map[string]string{
		"credentials of the repository":                     "--plain-http --username %s --password %s",
		"credentials of the repository, for all registries": "--plain-http --pass-credentials-all --username %s --password %s",
	}

	for name, flags := range entryFlags {
		t.Run(name, func(t *testing.T) {
			defer resetEnv()()

			f := newOCICredsFixture(t)
			dir := t.TempDir()

			_, out, err := executeActionCommand(ociRepoAdd("platform", f.indexRef, dir, fmt.Sprintf(flags, f.userA, f.passA)))
			require.NoError(t, err, "output: %s", out)
			chartPath := ociDependentParent(t, dir, "@platform")

			// Registry B is reached over plain HTTP, which is a setting of
			// the command line for a chart that is not on the registry of the
			// repository.
			cmd := fmt.Sprintf("dependency update %s %s --registry-config %s --plain-http", chartPath, ociRepoFilesFlags(dir), f.registryConfig)
			_, out, err = executeActionCommand(cmd)
			require.NoError(t, err, "output: %s", out)

			assert.True(t, f.b.saw(basicAuth(f.userB, f.passB)), "registry B did not receive its own credentials")
			assert.False(t, f.b.saw(basicAuth(f.userA, f.passA)), "registry B received the credentials of registry A")
		})
	}
}

// TestDependencyUpdate_OCIIndexDigestMismatch updates a chart that depends on
// a chart repository whose index lists a digest that is not the one of its
// chart. The update fails, and the charts directory is left as it was.
func TestDependencyUpdate_OCIIndexDigestMismatch(t *testing.T) {
	f := newOCIDependencyFixture(t, "@platform", true)

	index := repo.NewIndexFile()
	require.NoError(t, yaml.Unmarshal(f.indexData, &index))
	ociChartVersion(t, index).Digest = strings.Repeat("0", 64)
	publishOCIIndex(t, f.srv, index, f.dir)

	// A chart that was in the charts directory before the update.
	chartsDir := filepath.Join(f.chartPath, "charts")
	require.NoError(t, os.MkdirAll(chartsDir, 0o755))
	stale, err := os.ReadFile("testdata/testcharts/reqtest-0.1.0.tgz")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(chartsDir, "reqtest-0.1.0.tgz"), stale, 0o644))

	_, out, err := executeActionCommand(f.dependencyCmd("update", f.noLogin()))
	require.ErrorContains(t, err, "downloaded content digest mismatched")
	t.Logf("output: %s", out)

	entries, err := os.ReadDir(chartsDir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the charts directory was changed")
	assert.Equal(t, "reqtest-0.1.0.tgz", entries[0].Name())
	_, err = os.Stat(filepath.Join(f.chartPath, "Chart.lock"))
	assert.ErrorIs(t, err, os.ErrNotExist, "a lock file was written")
}

// TestDependencyUpdate_HTTPDigestMismatchUnchanged updates a chart that
// depends, by the alias of a configured repository, on a chart repository on
// an HTTP server whose index lists a digest that is not the one of its chart.
// The chart is downloaded as before: the digest of an entry is checked for an
// index in an OCI registry only.
func TestDependencyUpdate_HTTPDigestMismatchUnchanged(t *testing.T) {
	defer resetEnv()()

	srv := repotest.NewTempServer(t, repotest.WithChartSourceGlob("testdata/testcharts/*.tgz"))
	defer srv.Stop()

	indexPath := filepath.Join(srv.Root(), "index.yaml")
	index, err := repo.LoadIndexFile(indexPath)
	require.NoError(t, err)
	index.Entries["reqtest"][0].Digest = strings.Repeat("0", 64)
	data, err := yaml.Marshal(index)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(indexPath, data, 0o644))

	dir := t.TempDir()
	_, out, err := executeActionCommand(ociRepoAdd("classic", srv.URL(), dir, ""))
	require.NoError(t, err, "output: %s", out)

	parent := &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2,
			Name:       "parent",
			Version:    "0.1.0",
			Dependencies: []*chart.Dependency{
				{Name: "reqtest", Version: "0.1.0", Repository: "@classic"},
			},
		},
	}
	require.NoError(t, chartutil.SaveDir(parent, dir))

	cmd := fmt.Sprintf("dependency update %s %s", filepath.Join(dir, parent.Name()), ociRepoFilesFlags(dir))
	_, out, err = executeActionCommand(cmd)
	require.NoError(t, err, "output: %s", out)
	assert.FileExists(t, filepath.Join(dir, parent.Name(), "charts", "reqtest-0.1.0.tgz"))
}

// TestDependencyUpdate_OCIIndexDigestURL updates a chart that depends on a
// chart repository whose index lists its chart by the digest of the manifest
// of the chart, instead of by its tag.
func TestDependencyUpdate_OCIIndexDigestURL(t *testing.T) {
	f := newOCIDependencyFixture(t, "@platform", true)

	chartRef := f.srv.RegistryURL + "/u/ocitestuser/oci-dependent-chart:0.1.0"
	desc, err := f.srv.Client.Resolve(chartRef)
	require.NoError(t, err, "resolving the chart in the registry")

	c, err := loader.Load(ociChartArchive)
	require.NoError(t, err)
	index := repo.NewIndexFile()
	require.NoError(t, index.MustAdd(c.Metadata, "", "oci://", ociChartDigest(t)))
	ociChartVersion(t, index).URLs = []string{"./oci-dependent-chart@" + desc.Digest.String()}
	publishOCIIndex(t, f.srv, index, f.dir)

	_, out, err := executeActionCommand(f.dependencyCmd("update", f.noLogin()))
	require.NoError(t, err, "output: %s", out)

	// The archive has the name that the archives of dependencies have, not
	// one with the digest.
	f.assertChartDownloaded(t)

	lock := f.lock(t)
	require.Len(t, lock.Dependencies, 1)
	assert.Equal(t, "0.1.0", lock.Dependencies[0].Version)
}
