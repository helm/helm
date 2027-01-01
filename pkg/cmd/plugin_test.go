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
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/action"
	release "helm.sh/helm/v4/pkg/release/v1"
)

func TestManuallyProcessArgs(t *testing.T) {
	input := []string{
		"--debug",
		"--foo", "bar",
		"--kubeconfig=/home/foo",
		"--kubeconfig", "/home/foo",
		"--kube-context=test1",
		"--kube-context", "test1",
		"--kube-as-user", "pikachu",
		"--kube-as-group", "teatime",
		"--kube-as-group", "admins",
		"-n=test2",
		"-n", "test2",
		"--namespace=test2",
		"--namespace", "test2",
		"--home=/tmp",
		"command",
	}

	expectKnown := []string{
		"--debug",
		"--kubeconfig=/home/foo",
		"--kubeconfig", "/home/foo",
		"--kube-context=test1",
		"--kube-context", "test1",
		"--kube-as-user", "pikachu",
		"--kube-as-group", "teatime",
		"--kube-as-group", "admins",
		"-n=test2",
		"-n", "test2",
		"--namespace=test2",
		"--namespace", "test2",
	}

	expectUnknown := []string{
		"--foo", "bar", "--home=/tmp", "command",
	}

	known, unknown := manuallyProcessArgs(input)

	for i, k := range known {
		assert.Equal(t, expectKnown[i], k, "expected known flag %d to be %q, got %q", i, expectKnown[i], k)
	}
	for i, k := range unknown {
		assert.Equal(t, expectUnknown[i], k, "expected unknown flag %d to be %q, got %q", i, expectUnknown[i], k)
	}
}

func TestLoadCLIPlugins(t *testing.T) {
	settings.PluginsDirectory = "testdata/helmhome/helm/plugins"
	settings.RepositoryConfig = "testdata/helmhome/helm/repositories.yaml"
	settings.RepositoryCache = "testdata/helmhome/helm/repository"

	var (
		out bytes.Buffer
		cmd cobra.Command
	)
	loadCLIPlugins(&cmd, &out)

	fullEnvOutput := strings.Join([]string{
		"HELM_PLUGIN_NAME=fullenv",
		"HELM_PLUGIN_DIR=testdata/helmhome/helm/plugins/fullenv",
		"HELM_PLUGINS=testdata/helmhome/helm/plugins",
		"HELM_REPOSITORY_CONFIG=testdata/helmhome/helm/repositories.yaml",
		"HELM_REPOSITORY_CACHE=testdata/helmhome/helm/repository",
		"HELM_BIN=" + os.Args[0],
	}, "\n") + "\n"

	// Test that the YAML file was correctly converted to a command.
	tests := []struct {
		use    string
		short  string
		long   string
		expect string
		args   []string
		code   int
	}{
		{"args", "echo args", "This echos args", "-a -b -c\n", []string{"-a", "-b", "-c"}, 0},
		{"downloader", "echo downloader", "This is a legacy plugin with downloaders", "downloader\n", []string{"-x"}, 0},
		{"echo", "echo stuff", "This echos stuff", "hello\n", []string{}, 0},
		{"exitwith", "exitwith code", "This exits with the specified exit code", "", []string{"2"}, 2},
		{"fullenv", "show env vars", "show all env vars", fullEnvOutput, []string{}, 0},
		{"shortenv", "env stuff", "show the env", "HELM_PLUGIN_NAME=shortenv\n", []string{}, 0},
		// "noversion": plugin is invalid, and should not be loaded
	}

	pluginCmds := cmd.Commands()

	require.Len(t, pluginCmds, len(tests), "Expected %d plugins, got %d", len(tests), len(pluginCmds))

	for i := range pluginCmds {
		out.Reset()
		tt := tests[i]
		pluginCmd := pluginCmds[i]
		t.Run(fmt.Sprintf("%s-%d", pluginCmd.Name(), i), func(t *testing.T) {
			out.Reset()
			assert.Equal(t, tt.use, pluginCmd.Use, "%d: Expected Use=%q, got %q", i, tt.use, pluginCmd.Use)
			assert.Equal(t, tt.short, pluginCmd.Short, "%d: Expected Use=%q, got %q", i, tt.short, pluginCmd.Short)
			assert.Equal(t, tt.long, pluginCmd.Long, "%d: Expected Use=%q, got %q", i, tt.long, pluginCmd.Long)

			// Currently, plugins assume a Linux subsystem. Skip the execution
			// tests until this is fixed
			if runtime.GOOS != "windows" {
				if err := pluginCmd.RunE(pluginCmd, tt.args); err != nil {
					if assert.Positive(t, tt.code, "Error running %s", tt.use) {
						var cerr CommandError
						require.ErrorAs(t, err, &cerr, "Expected %s to return pluginError", tt.use)
						assert.Equalf(t, tt.code, cerr.ExitCode, "Expected %s to return %d: got %d", tt.use, tt.code, cerr.ExitCode)
					}
				}
				assert.Equal(t, tt.expect, out.String(), "expected output for %q", tt.use)
			}
		})
	}
}

func TestLoadCLIPluginsLegacyNameConflict(t *testing.T) {
	// testdata/legacy-conflict/echo is a legacy plugin with downloaders named like the cli/v1 "echo" plugin
	settings.PluginsDirectory = "testdata/legacy-conflict" + string(os.PathListSeparator) + "testdata/helmhome/helm/plugins"

	cmd := &cobra.Command{}
	loadCLIPlugins(cmd, &bytes.Buffer{})

	// The cli/v1 plugin keeps its name, and the plugins after the conflict still load
	require.Len(t, cmd.Commands(), 6)
	assert.Equal(t, "echo stuff", cmd.Commands()[2].Short)
}

func TestLoadCLIPluginsLegacyAliasConflict(t *testing.T) {
	previous := settings.PluginsDirectory
	t.Cleanup(func() { settings.PluginsDirectory = previous })
	settings.PluginsDirectory = t.TempDir()

	root := &cobra.Command{Use: "helm"}
	uninstall := newUninstallCmd(&action.Configuration{}, &bytes.Buffer{})
	root.AddCommand(uninstall)

	// A later plugin makes Cobra sort the commands again during registration.
	for _, name := range []string{"del", "delete", "un", "help", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd, "zzz"} {
		dir := filepath.Join(settings.PluginsDirectory, name)
		require.NoError(t, os.Mkdir(dir, 0o700))
		manifest := fmt.Sprintf(`name: %s
version: 0.1.0
command: echo
downloaders:
  - command: echo
    protocols: [%s]
`, name, name)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(manifest), 0o600))
	}

	loadCLIPlugins(root, &bytes.Buffer{})
	for _, alias := range uninstall.Aliases {
		cmd, _, err := root.Find([]string{alias})
		require.NoError(t, err)
		assert.Same(t, uninstall, cmd, "alias %s", alias)
	}
	cmd, _, err := root.Find([]string{"zzz"})
	require.NoError(t, err)
	assert.Equal(t, "zzz", cmd.Name())

	// Cobra registers these commands only when executing the root command.
	for _, tc := range []struct {
		command, arg, want string
	}{
		{"help", "uninstall", "helm uninstall RELEASE_NAME"},
		{cobra.ShellCompRequestCmd, "uni", "uninstall\tuninstall a release"},
		{cobra.ShellCompNoDescRequestCmd, "uni", "uninstall\n"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			var out bytes.Buffer
			root := &cobra.Command{Use: "helm"}
			root.SetOut(&out)
			root.SetErr(&out)
			root.AddCommand(newUninstallCmd(&action.Configuration{}, &out))
			loadCLIPlugins(root, &out)
			root.SetArgs([]string{tc.command, tc.arg})
			require.NoError(t, root.Execute())
			assert.Contains(t, out.String(), tc.want)
		})
	}
}

func TestLoadPluginsWithSpace(t *testing.T) {
	settings.PluginsDirectory = "testdata/helm home with space/helm/plugins"
	settings.RepositoryConfig = "testdata/helm home with space/helm/repositories.yaml"
	settings.RepositoryCache = "testdata/helm home with space/helm/repository"

	var (
		out bytes.Buffer
		cmd cobra.Command
	)
	loadCLIPlugins(&cmd, &out)

	envs := strings.Join([]string{
		"fullenv",
		"testdata/helm home with space/helm/plugins/fullenv",
		"testdata/helm home with space/helm/plugins",
		"testdata/helm home with space/helm/repositories.yaml",
		"testdata/helm home with space/helm/repository",
		os.Args[0],
	}, "\n")

	// Test that the YAML file was correctly converted to a command.
	tests := []struct {
		use    string
		short  string
		long   string
		expect string
		args   []string
		code   int
	}{
		{"fullenv", "show env vars", "show all env vars", envs + "\n", []string{}, 0},
	}

	plugins := cmd.Commands()

	require.Len(t, plugins, len(tests), "Expected %d plugins, got %d", len(tests), len(plugins))

	for i := range plugins {
		out.Reset()
		tt := tests[i]
		pp := plugins[i]
		assert.Equal(t, tt.use, pp.Use, "%d: Expected Use=%q, got %q", i, tt.use, pp.Use)
		assert.Equal(t, tt.short, pp.Short, "%d: Expected Use=%q, got %q", i, tt.short, pp.Short)
		assert.Equal(t, tt.long, pp.Long, "%d: Expected Use=%q, got %q", i, tt.long, pp.Long)

		// Currently, plugins assume a Linux subsystem. Skip the execution
		// tests until this is fixed
		if runtime.GOOS != "windows" {
			if err := pp.RunE(pp, tt.args); err != nil {
				if assert.Positive(t, tt.code, "Error running %s", tt.use) {
					var cerr CommandError
					require.ErrorAs(t, err, &cerr, "Expected %s to return pluginError", tt.use)
					assert.Equalf(t, tt.code, cerr.ExitCode, "Expected %s to return %d: got %d", tt.use, tt.code, cerr.ExitCode)
				}
			}
			assert.Equal(t, tt.expect, out.String(), "expected output for %s", tt.use)
		}
	}
}

type staticCompletionDetails struct {
	use       string
	validArgs []string
	flags     []string
	next      []staticCompletionDetails
}

func TestLoadCLIPluginsForCompletion(t *testing.T) {
	settings.PluginsDirectory = "testdata/helmhome/helm/plugins"

	var out bytes.Buffer

	cmd := &cobra.Command{
		Use: "completion",
	}
	loadCLIPlugins(cmd, &out)

	tests := []staticCompletionDetails{
		{"args", []string{}, []string{}, []staticCompletionDetails{}},
		{"downloader", []string{}, []string{}, []staticCompletionDetails{}},
		{"echo", []string{}, []string{}, []staticCompletionDetails{}},
		{"exitwith", []string{}, []string{}, []staticCompletionDetails{
			{"code", []string{}, []string{"a", "b"}, []staticCompletionDetails{}},
		}},
		{"fullenv", []string{}, []string{"q", "z"}, []staticCompletionDetails{
			{"empty", []string{}, []string{}, []staticCompletionDetails{}},
			{"full", []string{}, []string{}, []staticCompletionDetails{
				{"less", []string{}, []string{"a", "all"}, []staticCompletionDetails{}},
				{"more", []string{"one", "two"}, []string{"b", "ball"}, []staticCompletionDetails{}},
			}},
		}},
		{"shortenv", []string{}, []string{"global"}, []staticCompletionDetails{
			{"list", []string{}, []string{"a", "all", "log"}, []staticCompletionDetails{}},
			{"remove", []string{"all", "one"}, []string{}, []staticCompletionDetails{}},
		}},
	}
	checkCommand(t, cmd.Commands(), tests)
}

func checkCommand(t *testing.T, plugins []*cobra.Command, tests []staticCompletionDetails) {
	t.Helper()
	require.Len(t, plugins, len(tests), "Expected commands %v, got %v", tests, plugins)

	is := assert.New(t)
	for i := range plugins {
		pp := plugins[i]
		tt := tests[i]
		is.Equal(pp.Use, tt.use, "Expected Use=%q, got %q", tt.use, pp.Use)

		targs := tt.validArgs
		pargs := pp.ValidArgs
		is.ElementsMatch(targs, pargs)

		tflags := tt.flags
		var pflags []string
		pp.LocalFlags().VisitAll(func(flag *pflag.Flag) {
			pflags = append(pflags, flag.Name)
			if flag.Shorthand != "" && flag.Shorthand != flag.Name {
				pflags = append(pflags, flag.Shorthand)
			}
		})
		is.ElementsMatch(tflags, pflags)

		// Check the next level
		checkCommand(t, pp.Commands(), tt.next)
	}
}

func TestPluginDynamicCompletion(t *testing.T) {
	tests := []cmdTestCase{{
		name:   "completion for plugin",
		cmd:    "__complete args ''",
		golden: "output/plugin_args_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin with flag",
		cmd:    "__complete args --myflag ''",
		golden: "output/plugin_args_flag_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin with global flag",
		cmd:    "__complete args --namespace mynamespace ''",
		golden: "output/plugin_args_ns_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin with multiple args",
		cmd:    "__complete args --myflag --namespace mynamespace start",
		golden: "output/plugin_args_many_args_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin no directive",
		cmd:    "__complete echo -n mynamespace ''",
		golden: "output/plugin_echo_no_directive.txt",
		rels:   []*release.Release{},
	}}
	for _, test := range tests {
		settings.PluginsDirectory = "testdata/helmhome/helm/plugins"
		runTestCmd(t, []cmdTestCase{test})
	}
}

func TestLoadCLIPlugins_HelmNoPlugins(t *testing.T) {
	settings.PluginsDirectory = "testdata/helmhome/helm/plugins"
	settings.RepositoryConfig = "testdata/helmhome/helm/repository"

	t.Setenv("HELM_NO_PLUGINS", "1")

	out := bytes.NewBuffer(nil)
	cmd := &cobra.Command{}
	loadCLIPlugins(cmd, out)
	plugins := cmd.Commands()

	require.Empty(t, plugins, "Expected 0 plugins, got %d", len(plugins))
}

func TestPluginCmdsCompletion(t *testing.T) {
	tests := []cmdTestCase{{
		name:   "completion for plugin update",
		cmd:    "__complete plugin update ''",
		golden: "output/plugin_list_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin update, no filter",
		cmd:    "__complete plugin update full",
		golden: "output/plugin_list_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin update repetition",
		cmd:    "__complete plugin update args ''",
		golden: "output/plugin_repeat_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin uninstall",
		cmd:    "__complete plugin uninstall ''",
		golden: "output/plugin_list_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin uninstall, no filter",
		cmd:    "__complete plugin uninstall full",
		golden: "output/plugin_list_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin uninstall repetition",
		cmd:    "__complete plugin uninstall args ''",
		golden: "output/plugin_repeat_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin list",
		cmd:    "__complete plugin list ''",
		golden: "output/empty_nofile_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin install no args",
		cmd:    "__complete plugin install ''",
		golden: "output/empty_default_comp.txt",
		rels:   []*release.Release{},
	}, {
		name:   "completion for plugin install one arg",
		cmd:    "__complete plugin list /tmp ''",
		golden: "output/empty_nofile_comp.txt",
		rels:   []*release.Release{},
	}, {}}
	for _, test := range tests {
		settings.PluginsDirectory = "testdata/helmhome/helm/plugins"
		runTestCmd(t, []cmdTestCase{test})
	}
}

func TestPluginFileCompletion(t *testing.T) {
	checkFileCompletion(t, "plugin", false)
}

func TestPluginInstallFileCompletion(t *testing.T) {
	checkFileCompletion(t, "plugin install", true)
	checkFileCompletion(t, "plugin install mypath", false)
}

func TestPluginListFileCompletion(t *testing.T) {
	checkFileCompletion(t, "plugin list", false)
}

func TestPluginUninstallFileCompletion(t *testing.T) {
	checkFileCompletion(t, "plugin uninstall", false)
	checkFileCompletion(t, "plugin uninstall myplugin", false)
}

func TestPluginUpdateFileCompletion(t *testing.T) {
	checkFileCompletion(t, "plugin update", false)
	checkFileCompletion(t, "plugin update myplugin", false)
}
