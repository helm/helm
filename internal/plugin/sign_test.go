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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/provenance"
)

func TestSignPlugin(t *testing.T) {
	// Create a test plugin directory
	tempDir := t.TempDir()
	pluginDir := filepath.Join(tempDir, "test-plugin")
	require.NoError(t, os.MkdirAll(pluginDir, 0o755))

	// Create a plugin.yaml file
	pluginYAML := `apiVersion: v1
name: test-plugin
type: cli/v1
runtime: subprocess
version: 1.0.0
runtimeConfig:
  platformCommand:
    - command: echo`
	require.NoError(t, os.WriteFile(filepath.Join(pluginDir, "plugin.yaml"), []byte(pluginYAML), 0o644))

	// Create a tarball
	tarballPath := filepath.Join(tempDir, "test-plugin.tgz")
	tarFile, err := os.Create(tarballPath)
	require.NoError(t, err)
	if err := CreatePluginTarball(pluginDir, "test-plugin", tarFile); err != nil {
		tarFile.Close()
		t.Fatal(err)
	}
	tarFile.Close()

	// Create a test key for signing
	keyring := "../../pkg/cmd/testdata/helm-test-key.secret"
	signer, err := provenance.NewFromKeyring(keyring, "helm-test")
	require.NoError(t, err)
	require.NoError(t, signer.DecryptKey(func(_ string) ([]byte, error) {
		return []byte(""), nil
	}))

	// Read the tarball data
	tarballData, err := os.ReadFile(tarballPath)
	require.NoError(t, err, "failed to read tarball")

	// Sign the plugin tarball
	sig, err := SignPlugin(tarballData, filepath.Base(tarballPath), signer)
	require.NoError(t, err, "failed to sign plugin")

	// Verify the signature contains the expected content
	assert.Contains(t, sig, "-----BEGIN PGP SIGNED MESSAGE-----", "signature does not contain PGP header")

	// Verify the tarball hash is in the signature
	expectedHash, err := provenance.DigestFile(tarballPath)
	require.NoError(t, err)
	// The signature should contain the tarball hash
	assert.Contains(t, sig, "sha256:"+expectedHash, "signature does not contain expected tarball hash: sha256:%s", expectedHash)
}

type failAfterWriter struct {
	limit   int
	written int
}

var errDiskFull = errors.New("no space left on device")

func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.written+len(p) > w.limit {
		n := w.limit - w.written
		w.written = w.limit
		return n, errDiskFull
	}
	w.written += len(p)
	return len(p), nil
}

func writePluginTestDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "test-plugin")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte("name: test-plugin\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bin", "run.sh"), []byte("#!/bin/sh\necho hi\n"), 0o755))
	return dir
}

func TestCreatePluginTarball(t *testing.T) {
	dir := writePluginTestDir(t)

	var buf bytes.Buffer
	require.NoError(t, CreatePluginTarball(dir, "test-plugin", &buf))

	zr, err := gzip.NewReader(&buf)
	require.NoError(t, err)
	tr := tar.NewReader(zr)
	var names []string
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err, "archive must be complete, including the tar footer and gzip trailer")
		names = append(names, hdr.Name)
	}
	assert.Contains(t, names, filepath.Join("test-plugin", "plugin.yaml"))
	assert.Contains(t, names, filepath.Join("test-plugin", "bin", "run.sh"))
}

// The gzip and tar writers buffer, so for a small plugin the first write to
// the destination happens when they are closed. That failure must be returned.
func TestCreatePluginTarballReturnsWriteErrors(t *testing.T) {
	dir := writePluginTestDir(t)

	var full bytes.Buffer
	require.NoError(t, CreatePluginTarball(dir, "test-plugin", &full))

	for _, limit := range []int{0, 10, full.Len() - 1} {
		err := CreatePluginTarball(dir, "test-plugin", &failAfterWriter{limit: limit})
		require.ErrorIs(t, err, errDiskFull, "limit %d", limit)
	}
}
