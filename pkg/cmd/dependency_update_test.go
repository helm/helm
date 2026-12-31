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
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/internal/test/ensure"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	"helm.sh/helm/v4/pkg/helmpath"
	"helm.sh/helm/v4/pkg/provenance"
	"helm.sh/helm/v4/pkg/repo/v1"
	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

func TestDependencyUpdateCmd(t *testing.T) {
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/testcharts/*.tgz"),
	)
	defer srv.Stop()
	t.Logf("Listening on directory %s", srv.Root())

	ociSrv, err := repotest.NewOCIServer(t, srv.Root())
	require.NoError(t, err)
	contentCache := t.TempDir()

	ociChartName := "oci-depending-chart"
	c := createTestingMetadataForOCI(ociChartName, ociSrv.RegistryURL)
	_, err = chartutil.Save(c, ociSrv.Dir)
	require.NoError(t, err)
	ociSrv.Run(t, repotest.WithDependingChart(c))

	require.NoError(t, srv.LinkIndices())

	dir := func(p ...string) string {
		return filepath.Join(append([]string{srv.Root()}, p...)...)
	}

	chartname := "depup"
	ch := createTestingMetadata(chartname, srv.URL())
	md := ch.Metadata
	require.NoError(t, chartutil.SaveDir(ch, dir()))

	_, out, err := executeActionCommand(
		fmt.Sprintf("dependency update '%s' --repository-config %s --repository-cache %s --content-cache %s --plain-http", dir(chartname), dir("repositories.yaml"), dir(), contentCache),
	)
	if err != nil {
		t.Logf("Output: %s", out)
		t.Fatal(err)
	}

	// This is written directly to stdout, so we have to capture as is.
	assert.Contains(t, out, `update from the "test" chart repository`, "Repo did not get updated\n%s", out)

	// Make sure the actual file got downloaded.
	expect := dir(chartname, "charts/reqtest-0.1.0.tgz")
	_, err = os.Stat(expect)
	require.NoError(t, err)

	hash, err := provenance.DigestFile(expect)
	require.NoError(t, err)

	i, err := repo.LoadIndexFile(dir(helmpath.CacheIndexFile("test")))
	require.NoError(t, err)

	reqver := i.Entries["reqtest"][0]
	h := reqver.Digest
	assert.Equalf(t, h, hash, "Failed hash match: expected %s, got %s", hash, h)

	// Now change the dependencies and update. This verifies that on update,
	// old dependencies are cleansed and new dependencies are added.
	md.Dependencies = []*chart.Dependency{
		{Name: "reqtest", Version: "0.1.0", Repository: srv.URL()},
		{Name: "compressedchart", Version: "0.3.0", Repository: srv.URL()},
	}
	require.NoError(t, chartutil.SaveChartfile(dir(chartname, "Chart.yaml"), md))

	_, out, err = executeActionCommand(fmt.Sprintf("dependency update '%s' --repository-config %s --repository-cache %s --content-cache %s --plain-http", dir(chartname), dir("repositories.yaml"), dir(), contentCache))
	if err != nil {
		t.Logf("Output: %s", out)
		t.Fatal(err)
	}

	// In this second run, we should see compressedchart-0.3.0.tgz, and not
	// the 0.1.0 version.
	expect = dir(chartname, "charts/compressedchart-0.3.0.tgz")
	_, err = os.Stat(expect)
	require.NoErrorf(t, err, "Expected %q", expect)
	unexpected := dir(chartname, "charts/compressedchart-0.1.0.tgz")
	_, err = os.Stat(unexpected)
	require.Errorf(t, err, "Unexpected %q", unexpected)

	// test for OCI charts
	require.NoError(t, chartutil.SaveDir(c, dir()))
	cmd := fmt.Sprintf("dependency update '%s' --repository-config %s --repository-cache %s --registry-config %s/config.json --content-cache %s --plain-http",
		dir(ociChartName),
		dir("repositories.yaml"),
		dir(),
		dir(),
		contentCache)
	_, out, err = executeActionCommand(cmd)
	if err != nil {
		t.Logf("Output: %s", out)
		t.Fatal(err)
	}
	expect = dir(ociChartName, "charts/oci-dependent-chart-0.1.0.tgz")
	_, err = os.Stat(expect)
	require.NoError(t, err)
}

func TestDependencyUpdateCmd_DoNotDeleteOldChartsOnError(t *testing.T) {
	defer resetEnv()()
	ensure.HelmHome(t)

	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/testcharts/*.tgz"),
	)
	defer srv.Stop()
	t.Logf("Listening on directory %s", srv.Root())

	require.NoError(t, srv.LinkIndices())

	chartname := "depupdelete"

	dir := func(p ...string) string {
		return filepath.Join(append([]string{srv.Root()}, p...)...)
	}
	createTestingChart(t, dir(), chartname, srv.URL())

	_, output, err := executeActionCommand(fmt.Sprintf("dependency update %s --repository-config %s --repository-cache %s --plain-http", dir(chartname), dir("repositories.yaml"), dir()))
	if err != nil {
		t.Logf("Output: %s", output)
		t.Fatal(err)
	}

	// Chart repo is down
	srv.Stop()
	contentCache := t.TempDir()

	_, output, err = executeActionCommand(fmt.Sprintf("dependency update %s --repository-config %s --repository-cache %s --content-cache %s --plain-http", dir(chartname), dir("repositories.yaml"), dir(), contentCache))
	if err == nil {
		t.Logf("Output: %s", output)
		t.Fatal("Expected error, got nil")
	}

	// Make sure charts dir still has dependencies
	files, err := os.ReadDir(filepath.Join(dir(chartname), "charts"))
	require.NoError(t, err)
	dependencies := []string{"compressedchart-0.1.0.tgz", "reqtest-0.1.0.tgz"}

	require.Len(t, dependencies, len(files), "Expected %d chart dependencies, got %d", len(dependencies), len(files))
	for index, file := range files {
		require.Equal(t, file.Name(), dependencies[index], "Chart dependency %s not matching %s", dependencies[index], file.Name())
	}

	// Make sure tmpcharts-x is deleted
	tmpPath := filepath.Join(dir(chartname), fmt.Sprintf("tmpcharts-%d", os.Getpid()))
	_, err = os.Stat(tmpPath)
	require.ErrorIs(t, err, fs.ErrNotExist, "tmpcharts dir still exists")
}

func TestDependencyUpdateCmd_WithRepoThatWasNotAdded(t *testing.T) {
	srv := setupMockRepoServer(t)
	srvForUnmanagedRepo := setupMockRepoServer(t)
	defer srv.Stop()
	defer srvForUnmanagedRepo.Stop()

	dir := func(p ...string) string {
		return filepath.Join(append([]string{srv.Root()}, p...)...)
	}

	chartname := "depup"
	ch := createTestingMetadata(chartname, srv.URL())
	chartDependency := &chart.Dependency{
		Name:       "signtest",
		Version:    "0.1.0",
		Repository: srvForUnmanagedRepo.URL(),
	}
	ch.Metadata.Dependencies = append(ch.Metadata.Dependencies, chartDependency)

	require.NoError(t, chartutil.SaveDir(ch, dir()))

	contentCache := t.TempDir()

	_, out, err := executeActionCommand(
		fmt.Sprintf("dependency update '%s' --repository-config %s --repository-cache %s --content-cache %s", dir(chartname),
			dir("repositories.yaml"), dir(), contentCache),
	)
	if err != nil {
		t.Logf("Output: %s", out)
		t.Fatal(err)
	}

	// This is written directly to stdout, so we have to capture as is
	assert.Contains(t, out, `Getting updates for unmanaged Helm repositories...`, "No ‘unmanaged’ Helm repo used in test chartdependency or it doesn’t cause the creation "+
		"of an ‘ad hoc’ repo index cache file\n%s", out)
}

func setupMockRepoServer(t *testing.T) *repotest.Server {
	t.Helper()
	srv := repotest.NewTempServer(
		t,
		repotest.WithChartSourceGlob("testdata/testcharts/*.tgz"),
	)

	t.Logf("Listening on directory %s", srv.Root())

	require.NoError(t, srv.LinkIndices())

	return srv
}

// createTestingMetadata creates a basic chart that depends on reqtest-0.1.0
//
// The baseURL can be used to point to a particular repository server.
func createTestingMetadata(name, baseURL string) *chart.Chart {
	return &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2,
			Name:       name,
			Version:    "1.2.3",
			Dependencies: []*chart.Dependency{
				{Name: "reqtest", Version: "0.1.0", Repository: baseURL},
				{Name: "compressedchart", Version: "0.1.0", Repository: baseURL},
			},
		},
	}
}

func createTestingMetadataForOCI(name, registryURL string) *chart.Chart {
	return &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2,
			Name:       name,
			Version:    "1.2.3",
			Dependencies: []*chart.Dependency{
				{Name: "oci-dependent-chart", Version: "0.1.0", Repository: fmt.Sprintf("oci://%s/u/ocitestuser", registryURL)},
			},
		},
	}
}

// createTestingChart creates a basic chart that depends on reqtest-0.1.0
//
// The baseURL can be used to point to a particular repository server.
func createTestingChart(t *testing.T, dest, name, baseURL string) {
	t.Helper()
	cfile := createTestingMetadata(name, baseURL)
	require.NoError(t, chartutil.SaveDir(cfile, dest))
}

func TestDependencyCommands_NestedLocalDependencies(t *testing.T) {
	ensure.HelmHome(t)

	tests := []struct {
		name       string
		command    string
		registered bool
	}{
		{name: "update", command: "dependency update"},
		{name: "update with registered repository", command: "dependency update", registered: true},
		{name: "build without locks", command: "dependency build"},
		{name: "package with dependency update", command: "package --dependency-update"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := repotest.NewTempServer(t, repotest.WithChartSourceGlob("testdata/testcharts/reqtest-0.1.0.tgz"))
			defer srv.Stop()

			dir := t.TempDir()
			saveDependencyChart(t, dir, "root-chart", localChartDependency("left-chart"), localChartDependency("right-chart"))
			saveDependencyChart(t, dir, "left-chart", localChartDependency("leaf-chart"))
			saveDependencyChart(t, dir, "right-chart", localChartDependency("leaf-chart"))
			saveDependencyChart(t, dir, "leaf-chart", &chart.Dependency{
				Name: "reqtest", Version: ">=0.1.0", Repository: srv.URL(),
			})

			root := filepath.Join(dir, "root-chart")
			// Start with an empty cache. Only the leaf declares the repository.
			repoConfig := filepath.Join(dir, "repositories.yaml")
			if tt.registered {
				repoConfig = filepath.Join(srv.Root(), "repositories.yaml")
			}
			flags := fmt.Sprintf("--repository-config '%s' --repository-cache '%s' --content-cache '%s'",
				repoConfig, filepath.Join(dir, "repository-cache"), t.TempDir())
			run := func(subcommand string) (string, error) {
				t.Helper()
				_, out, err := executeActionCommand(fmt.Sprintf("%s '%s' %s", subcommand, root, flags))
				return out, err
			}
			packageCmd := fmt.Sprintf("package --destination '%s'", dir)

			checkLockedBuild := tt.command == "dependency update" && !tt.registered
			if checkLockedBuild {
				_, err := run("dependency update --skip-refresh")
				require.ErrorContains(t, err, "no cached repository")
			}

			cmd := tt.command
			if tt.command == "package --dependency-update" {
				cmd = packageCmd + " --dependency-update"
			}
			out, err := run(cmd)
			require.NoError(t, err, "%s", out)
			if tt.registered {
				require.Equal(t, 1, strings.Count(out, "Successfully got an update"), "%s", out)
			}
			if tt.command != "package --dependency-update" {
				require.Equal(t, 1, strings.Count(out, "Downloading reqtest"), "%s", out)
				_, err := run(packageCmd)
				require.NoError(t, err)
			}
			archivePath := filepath.Join(dir, "root-chart-0.1.0.tgz")
			assertNestedDependencyArchive(t, archivePath, "0.1.0")

			if !checkLockedBuild {
				return
			}

			locks := make(map[string][]byte)
			for _, name := range []string{"root-chart", "left-chart", "right-chart", "leaf-chart"} {
				lockPath := filepath.Join(dir, name, "Chart.lock")
				locks[lockPath], err = os.ReadFile(lockPath)
				require.NoError(t, err)
				require.NoError(t, os.RemoveAll(filepath.Join(dir, name, "charts")))
			}

			// A locked build must restore the nested charts even after the
			// repository publishes a newer version matching the source constraint.
			_, err = chartutil.Save(&chart.Chart{Metadata: &chart.Metadata{
				APIVersion: chart.APIVersionV2, Name: "reqtest", Version: "0.2.0",
			}}, srv.Root())
			require.NoError(t, err)
			require.NoError(t, srv.CreateIndex())
			require.NoError(t, os.RemoveAll(filepath.Join(dir, "repository-cache")))

			out, err = run("dependency build")
			require.NoError(t, err, "%s", out)
			require.Equal(t, 1, strings.Count(out, "Downloading reqtest"), "%s", out)
			for lockPath, original := range locks {
				got, err := os.ReadFile(lockPath)
				require.NoError(t, err)
				require.Equal(t, original, got, lockPath)
			}
			_, err = run(packageCmd)
			require.NoError(t, err)
			assertNestedDependencyArchive(t, archivePath, "0.1.0")

			// A lock produced before local traversal was supported might
			// reference a vendored child without a lock of its own.
			leafLock := filepath.Join(dir, "leaf-chart", "Chart.lock")
			require.NoError(t, os.Remove(leafLock))
			out, err = run("dependency build")
			require.NoError(t, err, "%s", out)
			require.NotContains(t, out, "Downloading reqtest")
			require.NoFileExists(t, leafLock)
			_, err = run(packageCmd)
			require.NoError(t, err)
			assertNestedDependencyArchive(t, archivePath, "0.1.0")

			require.NoError(t, os.RemoveAll(filepath.Join(dir, "leaf-chart", "charts")))
			_, err = run("dependency build")
			require.ErrorContains(t, err, "has no dependency lock and its vendored dependencies are incomplete")
			require.NoFileExists(t, leafLock)

			require.NoError(t, os.WriteFile(leafLock, locks[leafLock], 0o644))
			saveDependencyChart(t, dir, "leaf-chart", &chart.Dependency{
				Name: "reqtest", Version: "0.2.0", Repository: srv.URL(),
			})
			_, err = run("dependency build")
			require.ErrorContains(t, err, "processing dependencies for leaf-chart")
			require.ErrorContains(t, err, "Chart.lock) is out of sync")
		})
	}
}

func TestDependencyUpdateCmd_SharedSymlinkedChart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks requires additional Windows privileges")
	}
	dir := t.TempDir()
	charts := filepath.Join(dir, "charts")
	first := filepath.Join(dir, "first")
	second := filepath.Join(dir, "second")
	saveDependencyChart(t, dir, "root-chart",
		&chart.Dependency{Name: "left-chart", Version: "0.1.0", Repository: "file://../first/left-chart"},
		&chart.Dependency{Name: "right-chart", Version: "0.1.0", Repository: "file://../second/right-chart"})
	saveDependencyChart(t, first, "left-chart", localChartDependency("shared-chart"))
	saveDependencyChart(t, second, "right-chart", localChartDependency("shared-chart"))
	saveDependencyChart(t, charts, "shared-chart", localChartDependency("leaf-chart"))
	saveDependencyChart(t, charts, "leaf-chart")
	for _, parent := range []string{first, second} {
		require.NoError(t, os.Symlink(filepath.Join(charts, "shared-chart"), filepath.Join(parent, "shared-chart")))
	}

	rootPath := filepath.Join(dir, "root-chart")
	_, out, err := executeActionCommand(fmt.Sprintf("dependency update '%s' --repository-config '%s' --repository-cache '%s'",
		rootPath, filepath.Join(dir, "repositories.yaml"), dir))
	require.NoError(t, err, "%s", out)
	require.Equal(t, 3, strings.Count(out, "Saving 1 charts"), "%s", out)
	root, err := loader.LoadDir(rootPath)
	require.NoError(t, err)
	require.Len(t, root.Dependencies(), 2)
	for _, branch := range root.Dependencies() {
		require.Len(t, branch.Dependencies(), 1)
		shared := branch.Dependencies()[0]
		require.Equal(t, "shared-chart", shared.Name())
		require.Len(t, shared.Dependencies(), 1)
		require.Equal(t, "leaf-chart", shared.Dependencies()[0].Name())
	}
}

func TestDependencyUpdateCmd_CircularDependency(t *testing.T) {
	for _, useSymlink := range []bool{false, true} {
		t.Run(fmt.Sprintf("symlink=%t", useSymlink), func(t *testing.T) {
			dir := t.TempDir()
			saveDependencyChart(t, dir, "chart-a", localChartDependency("chart-b"))
			backEdge := localChartDependency("chart-a")
			if useSymlink {
				if runtime.GOOS == "windows" {
					t.Skip("creating symlinks requires additional Windows privileges")
				}
				require.NoError(t, os.Symlink(filepath.Join(dir, "chart-a"), filepath.Join(dir, "alias-a")))
				backEdge.Repository = "file://../alias-a"
			}
			saveDependencyChart(t, dir, "chart-b", backEdge)
			_, _, err := executeActionCommand(fmt.Sprintf("dependency update '%s' --repository-config '%s' --repository-cache '%s'",
				filepath.Join(dir, "chart-a"), filepath.Join(dir, "repositories.yaml"), dir))
			require.ErrorContains(t, err, "circular dependency detected")
			require.ErrorContains(t, err, "chart-a\n -> ")
			require.ErrorContains(t, err, "chart-b\n -> ")
			require.NoFileExists(t, filepath.Join(dir, "chart-a", "Chart.lock"))
			require.NoFileExists(t, filepath.Join(dir, "chart-b", "Chart.lock"))
		})
	}
}

func saveDependencyChart(t *testing.T, dir, name string, dependencies ...*chart.Dependency) {
	t.Helper()
	require.NoError(t, chartutil.SaveDir(&chart.Chart{Metadata: &chart.Metadata{
		APIVersion: chart.APIVersionV2, Name: name, Version: "0.1.0", Dependencies: dependencies,
	}}, dir))
}

func localChartDependency(name string) *chart.Dependency {
	return &chart.Dependency{Name: name, Version: "0.1.0", Repository: "file://../" + name}
}

func assertNestedDependencyArchive(t *testing.T, archivePath, remoteVersion string) {
	t.Helper()
	root, err := loader.LoadFile(archivePath)
	require.NoError(t, err)
	require.Len(t, root.Dependencies(), 2)
	for _, branch := range root.Dependencies() {
		require.Len(t, branch.Dependencies(), 1, branch.Name())
		leaf := branch.Dependencies()[0]
		require.Equal(t, "leaf-chart", leaf.Name())
		require.Len(t, leaf.Dependencies(), 1)
		require.Equal(t, "reqtest", leaf.Dependencies()[0].Name())
		require.Equal(t, remoteVersion, leaf.Dependencies()[0].Metadata.Version)
	}
}
