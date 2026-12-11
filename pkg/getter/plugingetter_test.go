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

package getter

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/internal/plugin"
	"helm.sh/helm/v4/internal/plugin/schema"

	"helm.sh/helm/v4/pkg/cli"
)

func TestCollectPlugins(t *testing.T) {
	env := cli.New()
	env.PluginsDirectory = pluginDir

	p, err := collectGetterPlugins(env)
	require.NoError(t, err)

	assert.Len(t, p, 2, "Expected 2 plugins, got %d: %v", len(p), p)

	_, err = p.ByScheme("test2")
	require.NoError(t, err)

	_, err = p.ByScheme("test")
	require.NoError(t, err)

	_, err = p.ByScheme("nosuchthing")
	require.Error(t, err, "did not expect protocol handler for nosuchthing")
}

func TestConvertOptions(t *testing.T) {
	opts := convertOptions(mergeOptions(
		[]Option{
			WithURL("example://foo"),
			WithAcceptHeader("Accept-Header"),
			WithBasicAuth("username", "password"),
			WithPassCredentialsAll(true),
			WithUserAgent("User-agent"),
			WithInsecureSkipVerifyTLS(true),
			WithTLSClientConfig("certFile.pem", "keyFile.pem", "caFile.pem"),
			WithPlainHTTP(true),
			WithTimeout(10),
			WithTagName("1.2.3"),
			WithUntar(),
		},
		[]Option{
			WithTimeout(20),
		},
	))

	expected := schema.GetterOptionsV1{
		URL:                   "example://foo",
		CertFile:              "certFile.pem",
		KeyFile:               "keyFile.pem",
		CAFile:                "caFile.pem",
		UNTar:                 true,
		Timeout:               20,
		InsecureSkipVerifyTLS: true,
		PlainHTTP:             true,
		AcceptHeader:          "Accept-Header",
		Username:              "username",
		Password:              "password",
		PassCredentialsAll:    true,
		UserAgent:             "User-agent",
		Version:               "1.2.3",
	}
	assert.Equal(t, expected, opts)
}

type testPlugin struct {
	t   *testing.T
	dir string
}

func (t *testPlugin) Dir() string {
	return t.dir
}

func (t *testPlugin) Metadata() plugin.Metadata {
	return plugin.Metadata{
		Name:       "fake-plugin",
		Type:       "cli/v1",
		APIVersion: "v1",
		Runtime:    "subprocess",
		Config:     &schema.ConfigCLIV1{},
		RuntimeConfig: &plugin.RuntimeConfigSubprocess{
			PlatformCommand: []plugin.PlatformCommand{
				{
					Command: "echo fake-plugin",
				},
			},
		},
	}
}

func (t *testPlugin) Invoke(_ context.Context, _ *plugin.Input) (*plugin.Output, error) {
	// Simulate a plugin invocation
	output := &plugin.Output{
		Message: schema.OutputMessageGetterV1{
			Data: []byte("fake-plugin output"),
		},
	}
	return output, nil
}

var _ plugin.Plugin = (*testPlugin)(nil)

func TestGetterPlugin(t *testing.T) {
	gp := getterPlugin{
		options: []Option{},
		plg:     &testPlugin{t: t, dir: "fake/dir"},
	}

	buf, err := gp.Get("test://example.com", WithTimeout(5*time.Second))
	require.NoError(t, err)

	assert.Equal(t, "fake-plugin output", buf.String())
}

func TestCollectGetterPluginsPassesEnv(t *testing.T) {
	env := cli.New()
	env.PluginsDirectory = pluginDir
	env.Debug = true

	providers, err := collectGetterPlugins(env)
	require.NoError(t, err)
	require.NotEmpty(t, providers, "expected at least one plugin provider")

	getter, err := providers.ByScheme("test")
	require.NoError(t, err)

	gp, ok := getter.(*getterPlugin)
	require.True(t, ok, "expected getter to be a *getterPlugin")

	require.NotEmpty(t, gp.env, "expected env to be set on getterPlugin")
	envMap := plugin.ParseEnv(gp.env)

	assert.Contains(t, envMap, "HELM_DEBUG", "expected HELM_DEBUG in env")
	assert.Equal(t, "true", envMap["HELM_DEBUG"], "expected HELM_DEBUG to be true")
	assert.Contains(t, envMap, "HELM_PLUGINS", "expected HELM_PLUGINS in env")
	assert.Equal(t, pluginDir, envMap["HELM_PLUGINS"], "expected HELM_PLUGINS to match pluginsDirectory")
}

// ctxPlugin records the context its Invoke was called with.
type ctxPlugin struct {
	testPlugin
	ctx context.Context
}

func (p *ctxPlugin) Invoke(ctx context.Context, input *plugin.Input) (*plugin.Output, error) {
	p.ctx = ctx
	return p.testPlugin.Invoke(ctx, input)
}

func TestGetterPluginContext(t *testing.T) {
	t.Run("context from WithContext is passed to the plugin", func(t *testing.T) {
		plg := &ctxPlugin{t: t, dir: "fake/dir"}
		gp := getterPlugin{plg: plg}

		ctx, cancel := context.WithCancel(t.Context())
		_, err := gp.Get("test://example.com", WithContext(ctx))
		require.NoError(t, err)

		require.NotNil(t, plg.ctx)
		cancel()
		assert.ErrorIs(t, plg.ctx.Err(), context.Canceled)
	})

	t.Run("without WithContext the plugin gets a background context", func(t *testing.T) {
		plg := &ctxPlugin{t: t, dir: "fake/dir"}
		gp := getterPlugin{plg: plg}

		_, err := gp.Get("test://example.com")
		require.NoError(t, err)

		require.NotNil(t, plg.ctx)
		assert.Nil(t, plg.ctx.Done())
	})
}

func TestGetterPluginAppliesOptionsOnce(t *testing.T) {
	var calls int
	count := func(*getterOptions) { calls++ }

	gp := getterPlugin{plg: &testPlugin{t: t, dir: "fake/dir"}, options: []Option{count}}
	_, err := gp.Get("test://example.com", count)
	require.NoError(t, err)

	// One getter option and one per-call option, each applied once.
	assert.Equal(t, 2, calls)
}

// loopWasm is a Wasm module whose entry function never returns:
//
//	(module (func (export "helm_plugin_main") (result i32) (loop (br 0)) (i32.const 0)))
var loopWasm = []byte{
	0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, // magic, version 1
	0x01, 0x05, 0x01, 0x60, 0x00, 0x01, 0x7f, // type: () -> i32
	0x03, 0x02, 0x01, 0x00, // func 0 has type 0
	0x07, 0x14, 0x01, 0x10, // export "helm_plugin_main" func 0
	'h', 'e', 'l', 'm', '_', 'p', 'l', 'u', 'g', 'i', 'n', '_', 'm', 'a', 'i', 'n', 0x00, 0x00,
	0x0a, 0x0b, 0x01, 0x09, 0x00, 0x03, 0x40, 0x0c, 0x00, 0x0b, 0x41, 0x00, 0x0b, // loop; br 0; end; i32.const 0
}

func TestGetterPluginStopsWhenContextEnds(t *testing.T) {
	tests := []struct {
		name  string
		files map[string][]byte
	}{
		{
			// The script is not exec'd into sleep, so killing the plugin
			// leaves a child process that keeps stdout open. Its stderr
			// goes to /dev/null so that it does not hold the test output.
			name: "subprocess plugin with a child process",
			files: map[string][]byte{
				"plugin.yaml": []byte(`apiVersion: v1
type: getter/v1
name: hang
version: 0.1.0
runtime: subprocess
config:
  protocols: ["hang"]
runtimeConfig:
  protocolCommands:
    - platformCommand:
        - command: hang.sh
      protocols: ["hang"]
`),
				"hang.sh": []byte("#!/bin/sh\nsleep 20 2>/dev/null\necho done\n"),
			},
		},
		{
			name: "wasm plugin",
			files: map[string][]byte{
				"plugin.yaml": []byte(`apiVersion: v1
type: getter/v1
name: hang
version: 0.1.0
runtime: extism/v1
config:
  protocols: ["hang"]
`),
				"plugin.wasm": loopWasm,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, ok := tt.files["hang.sh"]; ok && runtime.GOOS == "windows" {
				t.Skip("needs /bin/sh")
			}

			pluginsDir := t.TempDir()
			dir := filepath.Join(pluginsDir, "hang")
			require.NoError(t, os.Mkdir(dir, 0o755))
			for name, data := range tt.files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0o755))
			}

			providers, err := collectGetterPlugins(&cli.EnvSettings{PluginsDirectory: pluginsDir})
			require.NoError(t, err)
			g, err := providers.ByScheme("hang")
			require.NoError(t, err)

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()

			done := make(chan error, 1)
			go func() {
				_, err := g.Get("hang://example.com", WithContext(ctx))
				done <- err
			}()

			// The plugin never finishes on its own (the subprocess one only
			// after 20 seconds), so a result before that means it was stopped.
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.DeadlineExceeded)
			case <-time.After(15 * time.Second):
				t.Fatal("plugin was not stopped when the context ended")
			}
		})
	}
}
