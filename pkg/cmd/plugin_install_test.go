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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/internal/test/ensure"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/helmpath"
)

// listedPluginNames returns the content of the NAME column of a
// `helm plugin list` output
func listedPluginNames(t *testing.T, out string) []string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.NotEmpty(t, lines)
	require.True(t, strings.HasPrefix(lines[0], "NAME"), "unexpected plugin list output: %q", out)

	names := []string{}
	for _, line := range lines[1:] {
		if fields := strings.Fields(line); len(fields) > 0 {
			names = append(names, fields[0])
		}
	}
	return names
}

// TestPluginInstallThenList checks that a plugin installed by `helm plugin
// install` is found by `helm plugin list`, whatever HELM_PLUGINS holds.
func TestPluginInstallThenList(t *testing.T) {
	pluginsTestdata, err := filepath.Abs("../../internal/plugin/testdata/plugdir/good")
	require.NoError(t, err)

	srv := httptest.NewServer(http.FileServer(http.Dir(pluginsTestdata)))
	defer srv.Close()

	sources := []struct {
		name       string
		source     string
		pluginName string
	}{
		{
			name:       "local directory",
			source:     filepath.Join(pluginsTestdata, "echo-v1"),
			pluginName: "echo-v1",
		}, {
			name:       "local archive",
			source:     filepath.Join(pluginsTestdata, "archive-1.2.3.tar.gz"),
			pluginName: "archive",
		}, {
			name:       "http archive",
			source:     srv.URL + "/archive-1.2.3.tar.gz",
			pluginName: "archive",
		},
	}

	// Each one receives a fresh temp directory, and returns the value to give
	// to HELM_PLUGINS (empty meaning unset) and the directory the plugin is
	// expected to be installed into (empty meaning the default one).
	pluginsDirs := []struct {
		name  string
		setup func(tmp string) (helmPluginsDir, expectDir string)
	}{
		{
			name: "default helm plugins dir",
			setup: func(_ string) (string, string) {
				return "", ""
			},
		}, {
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
				return first + string(filepath.ListSeparator) + second, first
			},
		},
	}

	for _, pd := range pluginsDirs {
		for _, src := range sources {
			t.Run(pd.name+"/"+src.name, func(t *testing.T) {
				// Registered first, so it runs once the environment is restored
				t.Cleanup(func() { settings = cli.New() })

				ensure.HelmHome(t)
				helmPluginsDir, expectDir := pd.setup(t.TempDir())
				t.Setenv("HELM_PLUGINS", helmPluginsDir)
				if helmPluginsDir == "" {
					require.NoError(t, os.Unsetenv("HELM_PLUGINS"))
					expectDir = helmpath.DataPath("plugins")
				}
				settings = cli.New()

				_, out, err := executeActionCommand(fmt.Sprintf("plugin install --verify=false '%s'", src.source))
				require.NoError(t, err, out)
				assert.Contains(t, out, "Installed plugin: "+src.pluginName)

				_, err = os.Stat(filepath.Join(expectDir, src.pluginName, "plugin.yaml"))
				require.NoError(t, err, "plugin not installed in %s", expectDir)

				_, out, err = executeActionCommand("plugin list")
				require.NoError(t, err, out)
				assert.Equal(t, []string{src.pluginName}, listedPluginNames(t, out))
			})
		}
	}
}

// TestPluginInstallAlreadyInstalledInAnotherDirectory checks that `helm
// plugin install` refuses a plugin which already exists in a directory of the
// HELM_PLUGINS list, even when it is not the one it would be installed into.
func TestPluginInstallAlreadyInstalledInAnotherDirectory(t *testing.T) {
	pluginsTestdata, err := filepath.Abs("../../internal/plugin/testdata/plugdir/good")
	require.NoError(t, err)
	source := filepath.Join(pluginsTestdata, "echo-v1")

	// Registered first, so it runs once the environment is restored
	t.Cleanup(func() { settings = cli.New() })

	ensure.HelmHome(t)
	tmp := t.TempDir()
	first := filepath.Join(tmp, "first")
	second := filepath.Join(tmp, "second")

	// Install the plugin while the second directory is the only one
	t.Setenv("HELM_PLUGINS", second)
	settings = cli.New()
	_, out, err := executeActionCommand(fmt.Sprintf("plugin install '%s'", source))
	require.NoError(t, err, out)
	require.FileExists(t, filepath.Join(second, "echo-v1", "plugin.yaml"))

	// Then again, with a list which would send it into the first one
	t.Setenv("HELM_PLUGINS", first+string(filepath.ListSeparator)+second)
	settings = cli.New()
	_, _, err = executeActionCommand(fmt.Sprintf("plugin install '%s'", source))
	require.ErrorContains(t, err, "plugin already exists in "+second)
	assert.NoDirExists(t, filepath.Join(first, "echo-v1"))

	_, out, err = executeActionCommand("plugin list")
	require.NoError(t, err, out)
	assert.Equal(t, []string{"echo-v1"}, listedPluginNames(t, out))
}
