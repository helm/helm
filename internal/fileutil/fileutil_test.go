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

package fileutil

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAtomicWriteFile tests the happy path of AtomicWriteFile function.
// It verifies that the function correctly writes content to a file with the specified mode.
func TestAtomicWriteFile(t *testing.T) {
	dir := t.TempDir()

	testpath := filepath.Join(dir, "test")
	stringContent := "Test content"
	reader := bytes.NewReader([]byte(stringContent))
	mode := os.FileMode(0o644)

	require.NoError(t, AtomicWriteFile(testpath, reader, mode))

	got, err := os.ReadFile(testpath)
	require.NoError(t, err)

	require.Equal(t, stringContent, string(got))

	gotinfo, err := os.Stat(testpath)
	require.NoError(t, err)

	require.Equal(t, mode, gotinfo.Mode())
}

// TestAtomicWriteFile_CreateTempError tests the error path when os.CreateTemp fails
func TestAtomicWriteFile_CreateTempError(t *testing.T) {
	invalidPath := "/invalid/path/that/does/not/exist/testfile"

	reader := bytes.NewReader([]byte("test content"))
	mode := os.FileMode(0o644)

	assert.Error(t, AtomicWriteFile(invalidPath, reader, mode), "Expected error when CreateTemp fails")
}

// TestAtomicWriteFile_EmptyContent tests with empty content
func TestAtomicWriteFile_EmptyContent(t *testing.T) {
	dir := t.TempDir()
	testpath := filepath.Join(dir, "empty_helm")

	reader := bytes.NewReader([]byte(""))
	mode := os.FileMode(0o644)

	require.NoError(t, AtomicWriteFile(testpath, reader, mode), "AtomicWriteFile error with empty content")

	got, err := os.ReadFile(testpath)
	require.NoError(t, err)

	require.Empty(t, got)
}

// TestAtomicWriteFile_LargeContent tests with large content
func TestAtomicWriteFile_LargeContent(t *testing.T) {
	dir := t.TempDir()
	testpath := filepath.Join(dir, "large_test")

	// Create a large content string
	largeContent := strings.Repeat("HELM", 1024*1024)
	reader := bytes.NewReader([]byte(largeContent))
	mode := os.FileMode(0o644)

	require.NoError(t, AtomicWriteFile(testpath, reader, mode), "AtomicWriteFile error with large content")

	got, err := os.ReadFile(testpath)
	require.NoError(t, err)

	require.Equal(t, largeContent, string(got))
}

// TestPlatformAtomicWriteFile_OverwritesExisting verifies that the platform
// helper replaces existing files instead of silently skipping them.
func TestPlatformAtomicWriteFile_OverwritesExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "overwrite_test")

	first := bytes.NewReader([]byte("first"))
	require.NoError(t, PlatformAtomicWriteFile(path, first, 0o644), "first write failed")

	second := bytes.NewReader([]byte("second"))
	require.NoError(t, PlatformAtomicWriteFile(path, second, 0o644), "second write failed")

	contents, err := os.ReadFile(path)
	require.NoError(t, err, "failed reading result")

	require.Equal(t, "second", string(contents))
}

// TestAtomicWriteFileNew verifies that a new file is created with the given
// mode subject to the process umask, the way os.WriteFile does.
func TestAtomicWriteFileNew(t *testing.T) {
	dir := t.TempDir()
	testpath := filepath.Join(dir, "new")

	require.NoError(t, AtomicWriteFileNew(testpath, bytes.NewReader([]byte("content")), 0o644))

	got, err := os.ReadFile(testpath)
	require.NoError(t, err)
	require.Equal(t, "content", string(got))

	if runtime.GOOS != "windows" {
		info, err := os.Stat(testpath)
		require.NoError(t, err)
		// The umask can only clear bits from the requested mode.
		assert.Equal(t, os.FileMode(0), info.Mode().Perm()&^0o644)
	}

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the temporary file must be gone")
}

// TestAtomicWriteFileNew_FailedWriteLeavesNoTemp verifies that a failed write
// removes the temporary file and leaves the destination untouched.
func TestAtomicWriteFileNew_FailedWriteLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	testpath := filepath.Join(dir, "new")

	err := AtomicWriteFileNew(testpath, errReader{}, 0o600)
	require.Error(t, err)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "a failed write must not leave files behind")
}

// TestAtomicWriteFile_FailedWriteLeavesNoTemp verifies the same cleanup for
// the chmod'ing writer.
func TestAtomicWriteFile_FailedWriteLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	testpath := filepath.Join(dir, "existing")
	require.NoError(t, os.WriteFile(testpath, []byte("previous"), 0o600))

	err := AtomicWriteFile(testpath, errReader{}, 0o600)
	require.Error(t, err)

	got, err := os.ReadFile(testpath)
	require.NoError(t, err)
	assert.Equal(t, "previous", string(got))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "a failed write must not leave files behind")
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }
