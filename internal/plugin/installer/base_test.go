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

package installer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/helmpath"
)

// setPluginsDir points HELM_PLUGINS to dir, or makes sure it is unset when
// dir is empty, so that the default cases do not depend on the environment
// the tests run in
func setPluginsDir(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HELM_PLUGINS", dir)
	if dir == "" {
		require.NoError(t, os.Unsetenv("HELM_PLUGINS"))
	}
}

// pluginsDirList builds a HELM_PLUGINS value holding a list of directories,
// joined with the OS path list separator
func pluginsDirList(dirs ...string) string {
	return strings.Join(dirs, string(filepath.ListSeparator))
}

// pluginsDirSetups are the HELM_PLUGINS values the installers are expected to
// save their tarball under. Each one receives a fresh temp directory, and
// returns the value to give to HELM_PLUGINS and the directory the tarball
// kept for provenance checks is expected to be saved into.
var pluginsDirSetups = []struct {
	name  string
	setup func(tmp string) (helmPluginsDir, expectDir string)
}{
	{
		name: "custom helm plugins dir",
		setup: func(tmp string) (string, string) {
			dir := filepath.Join(tmp, "custom")
			return dir, dir
		},
	}, {
		name: "list of helm plugins dirs",
		setup: func(tmp string) (string, string) {
			first := filepath.Join(tmp, "first")
			second := filepath.Join(tmp, "second")
			return pluginsDirList(first, second), first
		},
	},
}

func TestPath(t *testing.T) {
	customPluginsDir := "/foo/bar"
	otherPluginsDir := "/foo/baz"

	tests := []struct {
		name           string
		source         string
		helmPluginsDir string
		expectPath     string
	}{
		{
			name:           "empty source default helm plugins dir",
			source:         "",
			helmPluginsDir: "",
			expectPath:     "",
		}, {
			name:           "default helm plugins dir",
			source:         "https://github.com/adamreese/helm-env",
			helmPluginsDir: "",
			expectPath:     helmpath.DataPath("plugins", "helm-env"),
		}, {
			name:           "empty source custom helm plugins dir",
			source:         "",
			helmPluginsDir: customPluginsDir,
			expectPath:     "",
		}, {
			name:           "custom helm plugins dir",
			source:         "https://github.com/adamreese/helm-env",
			helmPluginsDir: customPluginsDir,
			expectPath:     filepath.Join(customPluginsDir, "helm-env"),
		}, {
			name:           "list of helm plugins dirs",
			source:         "https://github.com/adamreese/helm-env",
			helmPluginsDir: pluginsDirList(customPluginsDir, otherPluginsDir),
			expectPath:     filepath.Join(customPluginsDir, "helm-env"),
		}, {
			name:           "list of helm plugins dirs with leading separator",
			source:         "https://github.com/adamreese/helm-env",
			helmPluginsDir: pluginsDirList("", customPluginsDir, otherPluginsDir),
			expectPath:     filepath.Join(customPluginsDir, "helm-env"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setPluginsDir(t, tt.helmPluginsDir)
			installer := newBase(tt.source)
			path := installer.Path()
			assert.Equal(t, tt.expectPath, path)
		})
	}
}
