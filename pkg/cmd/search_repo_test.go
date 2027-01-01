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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/helmpath"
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

func TestSearchRepoIndexErrors(t *testing.T) {
	defer resetEnv()()

	dir := t.TempDir()
	index, err := os.ReadFile("testdata/helmhome/helm/repository/testing-index.yaml")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, helmpath.CacheIndexFile("testing")), index, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, helmpath.CacheIndexFile("corrupt")), []byte("corrupt"), 0o644))

	repoFile := filepath.Join(dir, "repositories.yaml")
	rf := repo.NewFile()
	for _, name := range []string{"corrupt", "missing", "testing"} {
		rf.Add(&repo.Entry{Name: name, URL: "http://example.com/" + name})
	}
	require.NoError(t, rf.WriteFile(repoFile, 0o600))

	cmd := fmt.Sprintf("search repo alpine --repository-config %q --repository-cache %q", repoFile, dir)

	t.Run("corrupt and missing indexes are skipped", func(t *testing.T) {
		t.Setenv("HELM_MAX_INDEX_ENTRIES", "")

		_, out, err := executeActionCommand(cmd)
		require.NoError(t, err)
		assert.Contains(t, out, "testing/alpine")
	})

	t.Run("invalid index limit is returned", func(t *testing.T) {
		t.Setenv("HELM_MAX_INDEX_ENTRIES", "not-a-number")

		_, _, err := executeActionCommand(cmd)
		require.ErrorIs(t, err, repo.ErrInvalidIndexLimit)
	})
}

func TestSearchRepoOutputCompletion(t *testing.T) {
	outputFlagCompletionTest(t, "search repo")
}

func TestSearchRepoFileCompletion(t *testing.T) {
	checkFileCompletion(t, "search repo", true) // File completion may be useful when inputting a keyword
}
