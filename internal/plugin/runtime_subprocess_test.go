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

package plugin

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"helm.sh/helm/v4/internal/plugin/schema"
)

func mockSubprocessCLIPluginErrorExit(t *testing.T, pluginName string, exitCode uint8) *SubprocessPluginRuntime {
	t.Helper()

	rc := RuntimeConfigSubprocess{
		PlatformCommand: []PlatformCommand{
			{Command: "sh", Args: []string{"-c", fmt.Sprintf("echo \"mock plugin $@\"; exit %d", exitCode)}},
		},
	}

	pluginDir := t.TempDir()

	md := Metadata{
		Name:       pluginName,
		Version:    "0.1.2",
		Type:       "cli/v1",
		APIVersion: "v1",
		Runtime:    "subprocess",
		Config: &schema.ConfigCLIV1{
			Usage:       "Mock plugin",
			ShortHelp:   "Mock plugin",
			LongHelp:    "Mock plugin for testing",
			IgnoreFlags: false,
		},
		RuntimeConfig: &rc,
	}

	data, err := yaml.Marshal(md)
	require.NoError(t, err)
	os.WriteFile(filepath.Join(pluginDir, "plugin.yaml"), data, 0o644)

	return &SubprocessPluginRuntime{
		metadata:      md,
		pluginDir:     pluginDir,
		RuntimeConfig: rc,
	}
}

func TestSubprocessPluginRuntime(t *testing.T) {
	p := mockSubprocessCLIPluginErrorExit(t, "foo", 56)

	output, err := p.Invoke(t.Context(), &Input{
		Message: schema.InputMessageCLIV1{
			ExtraArgs: []string{"arg1", "arg2"},
			// Env:       []string{"FOO=bar"},
		},
	})

	require.Error(t, err)
	ieerr := &InvokeExecError{}
	require.ErrorAs(t, err, &ieerr, "expected InvokeExecError")
	assert.Equal(t, 56, ieerr.ExitCode)

	assert.Nil(t, output)
}

func mockSubprocessPostrendererPluginErrorExit(t *testing.T, pluginName string) *SubprocessPluginRuntime {
	t.Helper()

	rc := RuntimeConfigSubprocess{
		PlatformCommand: []PlatformCommand{
			{Command: "sh", Args: []string{"-c", "cat > /dev/null; echo 'renderer refused the manifests' >&2; exit 1"}},
		},
	}

	pluginDir := t.TempDir()

	md := Metadata{
		Name:          pluginName,
		Version:       "0.1.2",
		Type:          "postrenderer/v1",
		APIVersion:    "v1",
		Runtime:       "subprocess",
		Config:        &schema.ConfigPostRendererV1{},
		RuntimeConfig: &rc,
	}

	data, err := yaml.Marshal(md)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(pluginDir, "plugin.yaml"), data, 0o644))

	return &SubprocessPluginRuntime{
		metadata:      md,
		pluginDir:     pluginDir,
		RuntimeConfig: rc,
	}
}

func TestSubprocessPostrendererReportsStderr(t *testing.T) {
	p := mockSubprocessPostrendererPluginErrorExit(t, "errpr")

	_, err := p.Invoke(t.Context(), &Input{
		Message: schema.InputMessagePostRendererV1{
			Manifests: bytes.NewBufferString("kind: ConfigMap\n"),
		},
	})

	require.Error(t, err)
	var ieerr *InvokeExecError
	require.ErrorAs(t, err, &ieerr, "expected InvokeExecError")
	require.Contains(t, err.Error(), "renderer refused the manifests",
		"the plugin stderr must reach the returned error")
}

func TestWithPluginStderr(t *testing.T) {
	base := errors.New("exit status 1")

	tests := []struct {
		name    string
		stderr  string
		wantErr func(t *testing.T, got error)
	}{
		{
			name:   "empty stderr leaves the error alone",
			stderr: "",
			wantErr: func(t *testing.T, got error) {
				t.Helper()
				require.Equal(t, "exit status 1", got.Error(), "no trailing separator when stderr is empty")
			},
		},
		{
			name:   "whitespace only stderr leaves the error alone",
			stderr: " \n\t\n",
			wantErr: func(t *testing.T, got error) {
				t.Helper()
				require.Equal(t, "exit status 1", got.Error())
			},
		},
		{
			name:   "stderr is appended and trimmed",
			stderr: "renderer refused\nthe manifests\n",
			wantErr: func(t *testing.T, got error) {
				t.Helper()
				require.Equal(t, "exit status 1: renderer refused\nthe manifests", got.Error())
			},
		},
		{
			name:   "long stderr keeps its tail",
			stderr: strings.Repeat("y", pluginStderrLimit*3),
			wantErr: func(t *testing.T, got error) {
				t.Helper()
				require.True(t, strings.HasPrefix(got.Error(), "exit status 1: ..."), got.Error())
				require.LessOrEqual(t, len(got.Error()), len("exit status 1: ")+pluginStderrLimit+3, "the message must stay bounded")
			},
		},
		{
			// A 3-byte rune is what puts the cut inside one: with a 2-byte rune and
			// an even limit every candidate offset is a rune start, so the case would
			// pass with or without the boundary adjustment.
			name:   "truncation does not split a rune",
			stderr: strings.Repeat("世", pluginStderrLimit),
			wantErr: func(t *testing.T, got error) {
				t.Helper()
				require.True(t, utf8.ValidString(got.Error()), "truncated stderr must stay valid UTF-8")
				require.True(t, strings.HasSuffix(got.Error(), "世"), got.Error())
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.wantErr(t, withPluginStderr(base, bytes.NewBufferString(tt.stderr)))
		})
	}
}
