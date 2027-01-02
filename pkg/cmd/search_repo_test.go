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
	"testing"

	"github.com/stretchr/testify/require"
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

func TestSearchRepoCreatedTimestamp(t *testing.T) {
	const base = "search repo alpine --versions --repository-config testdata/helmhome/helm/repositories.yaml --repository-cache testdata/helmhome/helm/repository"
	for _, format := range []string{"table", "json", "yaml"} {
		t.Run(format, func(t *testing.T) {
			_, out, err := executeActionCommand(base + " --output " + format + " --with-created-timestamp")
			require.NoError(t, err)
			require.Contains(t, out, "2018-07-09T11:34:37.797864902Z")
			require.Contains(t, out, "2018-06-27T10:00:18.230700509Z")
		})
	}
}

func TestSearchRepoOutputCompletion(t *testing.T) {
	outputFlagCompletionTest(t, "search repo")
}

func TestSearchRepoFileCompletion(t *testing.T) {
	checkFileCompletion(t, "search repo", true) // File completion may be useful when inputting a keyword
}
