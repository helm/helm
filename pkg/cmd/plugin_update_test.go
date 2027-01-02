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
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/internal/plugin"
	"helm.sh/helm/v4/internal/test/ensure"
	"helm.sh/helm/v4/pkg/cli"
)

// git runs a git command in dir, with a configuration that does not depend
// on the one of the user running the tests
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	args = append([]string{
		"-c", "user.name=helm",
		"-c", "user.email=helm@example.com",
		"-c", "commit.gpgsign=false",
		"-c", "init.defaultBranch=main",
	}, args...)
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
}

// commitPluginVersion writes the plugin.yaml of test-plugin in the git
// repository repo, at the given version, and commits it
func commitPluginVersion(t *testing.T, repo, version string) {
	t.Helper()
	pluginYAML := fmt.Sprintf(`name: test-plugin
version: %s
type: cli/v1
apiVersion: v1
runtime: subprocess
runtimeConfig:
  command: "echo Hello"
`, version)
	require.NoError(t, os.WriteFile(filepath.Join(repo, "plugin.yaml"), []byte(pluginYAML), 0o644))
	git(t, repo, "add", "plugin.yaml")
	git(t, repo, "commit", "-m", "version "+version)
}

// TestPluginUpdate checks that `helm plugin update` finds the plugin, and
// updates it where it is installed, whatever HELM_PLUGINS holds.
func TestPluginUpdate(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Unable to run test without git")
	}

	// Each one receives a fresh temp directory, and returns the value to give
	// to HELM_PLUGINS and the directory the plugin is installed into.
	tests := []struct {
		name  string
		setup func(t *testing.T, tmp string) (helmPluginsDir, pluginsDir string)
	}{
		{
			name: "custom helm plugins dir",
			setup: func(_ *testing.T, tmp string) (string, string) {
				dir := filepath.Join(tmp, "custom")
				return dir, dir
			},
		}, {
			name: "first of a list of helm plugins dirs",
			setup: func(_ *testing.T, tmp string) (string, string) {
				first := filepath.Join(tmp, "first")
				second := filepath.Join(tmp, "second")
				return first + string(filepath.ListSeparator) + second, first
			},
		}, {
			name: "second of a list of helm plugins dirs",
			setup: func(_ *testing.T, tmp string) (string, string) {
				first := filepath.Join(tmp, "first")
				second := filepath.Join(tmp, "second")
				return first + string(filepath.ListSeparator) + second, second
			},
		}, {
			// Once its symbolic links are resolved, the directory of a plugin
			// can hold a path list separator: it must not be taken for a list
			name: "helm plugins dir linked to a directory with a separator in its name",
			setup: func(t *testing.T, tmp string) (string, string) {
				t.Helper()
				dir := filepath.Join(tmp, "plugins"+string(filepath.ListSeparator)+"dir")
				link := filepath.Join(tmp, "link")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				require.NoError(t, os.Symlink(dir, link))
				return link, dir
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Registered first, so it runs once the environment is restored
			t.Cleanup(func() { settings = cli.New() })

			ensure.HelmHome(t)
			tmp := t.TempDir()
			helmPluginsDir, pluginsDir := tt.setup(t, tmp)
			t.Setenv("HELM_PLUGINS", helmPluginsDir)
			settings = cli.New()

			// The remote the plugin is installed from: a local git repository
			remote := filepath.Join(tmp, "remote", "test-plugin")
			require.NoError(t, os.MkdirAll(remote, 0o755))
			git(t, remote, "init")
			commitPluginVersion(t, remote, "1.0.0")

			// What a VCS install leaves in the plugins directory: a clone
			pluginDir := filepath.Join(pluginsDir, "test-plugin")
			require.NoError(t, os.MkdirAll(pluginsDir, 0o755))
			git(t, pluginsDir, "clone", remote, pluginDir)

			commitPluginVersion(t, remote, "1.1.0")

			_, out, err := executeActionCommand("plugin update test-plugin")
			require.NoError(t, err, out)
			assert.Contains(t, out, "Updated plugin: test-plugin")

			p, err := plugin.LoadDir(pluginDir)
			require.NoError(t, err)
			assert.Equal(t, "1.1.0", p.Metadata().Version)
		})
	}
}
