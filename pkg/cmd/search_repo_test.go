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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/cli/output"
	"helm.sh/helm/v4/pkg/cmd/search"
	"helm.sh/helm/v4/pkg/repo/v1"
)

func TestSearchRepositoriesCmd(t *testing.T) {
	repoFile := "testdata/helmhome/helm/repositories.yaml"
	repoCache := "testdata/helmhome/helm/repository"

	tests := []cmdTestCase{{
		name:   "search for 'alpine', expect one match with latest stable version",
		cmd:    "search repo alpine",
		golden: "output/search-multiple-stable-release.txt",
	}, {
		name:   "search for 'alpine', expect one match with newest development version",
		cmd:    "search repo alpine --devel",
		golden: "output/search-multiple-devel-release.txt",
	}, {
		name:   "search for 'alpine' with versions, expect three matches",
		cmd:    "search repo alpine --versions",
		golden: "output/search-multiple-versions.txt",
	}, {
		name:   "search for 'alpine' with version constraint, expect one match with version 0.1.0",
		cmd:    "search repo alpine --version '>= 0.1, < 0.2'",
		golden: "output/search-constraint.txt",
	}, {
		name:   "search for 'alpine' with version constraint, expect one match with version 0.1.0",
		cmd:    "search repo alpine --versions --version '>= 0.1, < 0.2'",
		golden: "output/search-versions-constraint.txt",
	}, {
		name:   "search for 'alpine' with version constraint, expect one match with version 0.2.0",
		cmd:    "search repo alpine --version '>= 0.1'",
		golden: "output/search-constraint-single.txt",
	}, {
		name:   "search for 'alpine' with version constraint and --versions, expect two matches",
		cmd:    "search repo alpine --versions --version '>= 0.1'",
		golden: "output/search-multiple-versions-constraints.txt",
	}, {
		name:   "search for 'syzygy', expect no matches",
		cmd:    "search repo syzygy",
		golden: "output/search-not-found.txt",
	}, {
		name:      "search for 'syzygy' with --fail-on-no-result, expect failure for no results",
		cmd:       "search repo syzygy --fail-on-no-result",
		golden:    "output/search-not-found-error.txt",
		wantError: true,
	}, {
		name:      "search for 'syzygy' with json output and --fail-on-no-result, expect failure for no results",
		cmd:       "search repo syzygy --output json --fail-on-no-result",
		golden:    "output/search-not-found-error.txt",
		wantError: true,
	}, {
		name:      "search for 'syzygy' with yaml output --fail-on-no-result, expect failure for no results",
		cmd:       "search repo syzygy --output yaml --fail-on-no-result",
		golden:    "output/search-not-found-error.txt",
		wantError: true,
	}, {
		name:   "search for 'alp[a-z]+', expect two matches",
		cmd:    "search repo alp[a-z]+ --regexp",
		golden: "output/search-regex.txt",
	}, {
		name:      "search for 'alp[', expect failure to compile regexp",
		cmd:       "search repo alp[ --regexp",
		wantError: true,
	}, {
		name:   "search for 'maria', expect valid json output",
		cmd:    "search repo maria --output json",
		golden: "output/search-output-json.txt",
	}, {
		name:   "search for 'alpine', expect valid yaml output",
		cmd:    "search repo alpine --output yaml",
		golden: "output/search-output-yaml.txt",
	}}

	settings.Debug = true
	defer func() { settings.Debug = false }()

	for i := range tests {
		tests[i].cmd += " --repository-config " + repoFile
		tests[i].cmd += " --repository-cache " + repoCache
	}
	runTestCmd(t, tests)
}

func TestSearchRepoOutputCompletion(t *testing.T) {
	outputFlagCompletionTest(t, "search repo")
}

func TestSearchRepoFileCompletion(t *testing.T) {
	checkFileCompletion(t, "search repo", true) // File completion may be useful when inputting a keyword
}

func TestSearchRepoPicksLatestMatchingStableVersion(t *testing.T) {
	dir := t.TempDir()
	repoFile := filepath.Join(dir, "repositories.yaml")
	cacheDir := filepath.Join(dir, "repository")
	require.NoError(t, os.MkdirAll(cacheDir, 0o755))

	repositories := `apiVersion: v1
generated: 2026-01-01T00:00:00Z
repositories:
- name: testing
  url: https://example.com/charts
`
	require.NoError(t, os.WriteFile(repoFile, []byte(repositories), 0o644))

	index := `apiVersion: v1
entries:
  demo:
    - name: demo
      version: 2.0.0
      apiVersion: v2
      description: Current modern chart
      keywords:
        - widget
      urls:
        - https://example.com/charts/demo-2.0.0.tgz
    - name: demo
      version: 1.0.0
      apiVersion: v2
      description: Legacy widget chart
      urls:
        - https://example.com/charts/demo-1.0.0.tgz
generated: "2026-01-01T00:00:00Z"
`
	require.NoError(t, os.WriteFile(filepath.Join(cacheDir, "testing-index.yaml"), []byte(index), 0o644))

	var out bytes.Buffer
	o := &searchRepoOptions{
		repoFile:     repoFile,
		repoCacheDir: cacheDir,
		maxColWidth:  50,
		outputFormat: output.Table,
	}
	require.NoError(t, o.run(&out, []string{"widget"}))
	assert.Contains(t, out.String(), "2.0.0")
	assert.NotContains(t, out.String(), "1.0.0")
}

func TestApplyConstraintPicksHighestMatchingVersion(t *testing.T) {
	tests := []struct {
		name     string
		opts     searchRepoOptions
		versions []string
		want     []string
	}{
		{
			name:     "highest version outside the constraint",
			opts:     searchRepoOptions{version: "^1.0.0"},
			versions: []string{"2.0.0", "1.0.0", "1.5.0"},
			want:     []string{"1.5.0"},
		},
		{
			name:     "highest version is a pre-release",
			versions: []string{"2.0.0-alpha.1", "1.0.0", "1.5.0"},
			want:     []string{"1.5.0"},
		},
		{
			name:     "highest version is a pre-release with devel",
			opts:     searchRepoOptions{devel: true},
			versions: []string{"1.0.0", "2.0.0-alpha.1", "1.5.0"},
			want:     []string{"2.0.0-alpha.1"},
		},
		{
			name:     "no version matches",
			opts:     searchRepoOptions{version: "^3.0.0"},
			versions: []string{"2.0.0", "1.0.0"},
		},
		{
			name:     "all matching versions keep their order",
			opts:     searchRepoOptions{version: "^1.0.0", versions: true},
			versions: []string{"2.0.0", "1.0.0", "1.5.0"},
			want:     []string{"1.0.0", "1.5.0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var res []*search.Result
			for _, v := range tt.versions {
				res = append(res, &search.Result{
					Name:  "testing/demo",
					Chart: &repo.ChartVersion{Metadata: &chart.Metadata{Name: "demo", Version: v}},
				})
			}

			tt.opts.setupSearchedVersion()
			got, err := tt.opts.applyConstraint(res)
			require.NoError(t, err)

			var versions []string
			for _, r := range got {
				versions = append(versions, r.Chart.Version)
			}
			assert.Equal(t, tt.want, versions)
		})
	}
}
