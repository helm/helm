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
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	extism "github.com/extism/go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tetratelabs/wazero"

	"helm.sh/helm/v4/internal/plugin/schema"
)

type pluginRaw struct {
	Metadata Metadata
	Dir      string
}

func buildLoadExtismPlugin(t *testing.T, dir string) pluginRaw {
	t.Helper()

	pluginFile := filepath.Join(dir, PluginFileName)

	metadataData, err := os.ReadFile(pluginFile)
	require.NoError(t, err)

	m, err := loadMetadata(metadataData)
	require.NoError(t, err)
	require.Equal(t, "extism/v1", m.Runtime, "expected plugin runtime to be extism/v1")

	cmd := exec.CommandContext(t.Context(), "make", "-C", dir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	require.NoError(t, cmd.Run(), "failed to build plugin in %q", dir)

	return pluginRaw{
		Metadata: *m,
		Dir:      dir,
	}
}

func TestRuntimeConfigExtismV1Validate(t *testing.T) {
	rc := RuntimeConfigExtismV1{}
	assert.NoError(t, rc.Validate(), "expected no error for empty RuntimeConfigExtismV1")
}

func TestRuntimeExtismV1InvokePlugin(t *testing.T) {
	r := RuntimeExtismV1{}

	pr := buildLoadExtismPlugin(t, "testdata/src/extismv1-test")
	require.Equal(t, "test/v1", pr.Metadata.Type)

	p, err := r.CreatePlugin(pr.Dir, &pr.Metadata)

	require.NoError(t, err, "expected no error creating plugin")
	assert.NotNil(t, p, "expected plugin to be created")

	output, err := p.Invoke(t.Context(), &Input{
		Message: schema.InputMessageTestV1{
			Name: "Phippy",
		},
	})
	require.NoError(t, err)

	msg := output.Message.(schema.OutputMessageTestV1)
	assert.Equal(t, "Hello, Phippy! (6)", msg.Greeting)
}

func TestRuntimeExtismV1InvokeContextCanceled(t *testing.T) {
	r := RuntimeExtismV1{
		CompilationCache: wazero.NewCompilationCache(),
	}

	pr := buildLoadExtismPlugin(t, "testdata/src/extismv1-test")
	rc := pr.Metadata.RuntimeConfig.(*RuntimeConfigExtismV1)
	rc.FileSystem.CreateTempDir = true

	// Warm the compilation cache so NewPlugin finishes before the Invoke timeout.
	pWarm, err := r.CreatePlugin(pr.Dir, &pr.Metadata)
	require.NoError(t, err, "expected no error creating warm-up plugin")
	_, err = pWarm.Invoke(t.Context(), &Input{
		Message: schema.InputMessageTestV1{Name: "Phippy"},
	})
	require.NoError(t, err)

	origClose := closeExtismPlugin
	t.Cleanup(func() { closeExtismPlugin = origClose })

	var (
		closeCalls  int
		closeCtxErr error
	)
	closeExtismPlugin = func(closeCtx context.Context, pe *extism.Plugin) error {
		closeCalls++
		closeCtxErr = closeCtx.Err()
		return origClose(closeCtx, pe)
	}

	rc.EntryFuncName = "helm_plugin_loop"
	p, err := r.CreatePlugin(pr.Dir, &pr.Metadata)
	require.NoError(t, err, "expected no error creating plugin")

	const timeout = time.Second
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()

	start := time.Now()
	output, err := p.Invoke(ctx, &Input{
		Message: schema.InputMessageTestV1{
			Name: "Phippy",
		},
	})
	require.ErrorContains(t, err, "plugin error:")
	require.ErrorContains(t, err, context.DeadlineExceeded.Error())
	assert.Less(t, time.Since(start), 3*timeout)
	assert.Nil(t, output)
	assert.Equal(t, 1, closeCalls, "expected plugin Close to run once on canceled Invoke")
	assert.NoError(t, closeCtxErr, "expected Close to receive a non-canceled context")

	t.Run("logs warning without masking Invoke result when Close fails", func(t *testing.T) {
		prevLogger := slog.Default()
		t.Cleanup(func() { slog.SetDefault(prevLogger) })
		var logBuf bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))

		closeErrCalls := 0
		closeExtismPlugin = func(closeCtx context.Context, pe *extism.Plugin) error {
			closeErrCalls++
			_ = origClose(closeCtx, pe)
			return errors.New("mock close error")
		}

		rc.EntryFuncName = "helm_plugin_main"
		pOK, err := r.CreatePlugin(pr.Dir, &pr.Metadata)
		require.NoError(t, err)

		out, err := pOK.Invoke(t.Context(), &Input{
			Message: schema.InputMessageTestV1{Name: "Phippy"},
		})
		require.NoError(t, err)
		msg := out.Message.(schema.OutputMessageTestV1)
		assert.Equal(t, "Hello, Phippy! (6)", msg.Greeting)
		assert.Equal(t, 1, closeErrCalls)
		assert.Contains(t, logBuf.String(), "failed to close extism plugin")
		assert.Contains(t, logBuf.String(), "mock close error")
	})
}

func TestBuildManifest(t *testing.T) {
	rc := &RuntimeConfigExtismV1{
		Memory: RuntimeConfigExtismV1Memory{
			MaxPages:             8,
			MaxHTTPResponseBytes: 81920,
			MaxVarBytes:          8192,
		},
		FileSystem: RuntimeConfigExtismV1FileSystem{
			CreateTempDir: true,
		},
		Config:       map[string]string{"CONFIG_KEY": "config_value"},
		AllowedHosts: []string{"example.com", "api.example.com"},
		Timeout:      5000,
	}

	expected := extism.Manifest{
		Wasm: []extism.Wasm{
			extism.WasmFile{
				Path: "/path/to/plugin/plugin.wasm",
				Name: "/path/to/plugin/plugin.wasm",
			},
		},
		Memory: &extism.ManifestMemory{
			MaxPages:             8,
			MaxHttpResponseBytes: 81920,
			MaxVarBytes:          8192,
		},
		Config:       map[string]string{"CONFIG_KEY": "config_value"},
		AllowedHosts: []string{"example.com", "api.example.com"},
		AllowedPaths: map[string]string{"/tmp/foo": "/tmp"},
		Timeout:      5000,
	}

	manifest, err := buildManifest("/path/to/plugin", "/tmp/foo", rc)
	require.NoError(t, err)
	assert.Equal(t, expected, manifest)
}

func TestBuildHostFunctions(t *testing.T) {
	fn := extism.NewHostFunctionWithStack("helm_test_fn", func(context.Context, *extism.CurrentPlugin, []uint64) {}, nil, nil)

	got, err := buildHostFunctions(map[string]extism.HostFunction{"helm_test_fn": fn}, &RuntimeConfigExtismV1{HostFunctions: []string{"helm_test_fn"}})
	require.NoError(t, err)
	// exactly the requested functions, without zero-value entries ahead of them
	require.Len(t, got, 1)
	assert.Equal(t, "helm_test_fn", got[0].Name)

	m := extism.Manifest{Wasm: []extism.Wasm{extism.WasmData{Data: []byte("\x00asm\x01\x00\x00\x00")}}}
	_, err = extism.NewPlugin(context.Background(), m, extism.PluginConfig{EnableWasi: true}, got)
	assert.NoError(t, err)
}

func TestBuildHostFunctionsNotFound(t *testing.T) {
	_, err := buildHostFunctions(map[string]extism.HostFunction{}, &RuntimeConfigExtismV1{HostFunctions: []string{"missing_fn"}})
	assert.ErrorContains(t, err, `plugin requested host function "missing_fn" not found`)
}
