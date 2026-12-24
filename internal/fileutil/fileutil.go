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
	"io"
	"os"
	"path/filepath"

	"helm.sh/helm/v4/internal/third_party/dep/fs"
)

// AtomicWriteFile atomically (as atomic as os.Rename allows) writes a file to a
// disk.
func AtomicWriteFile(filename string, reader io.Reader, mode os.FileMode) error {
	return atomicWriteFile(filename, reader, mode, true)
}

// AtomicWriteFileNew atomically writes a file that does not exist yet. Unlike
// AtomicWriteFile it applies mode at creation time, so the process umask
// filters it the way os.WriteFile does, instead of chmod'ing afterwards.
func AtomicWriteFileNew(filename string, reader io.Reader, mode os.FileMode) error {
	return atomicWriteFile(filename, reader, mode, false)
}

func atomicWriteFile(filename string, reader io.Reader, mode os.FileMode, chmod bool) error {
	tempFile, err := createAtomicTempFile(filename, mode, chmod)
	if err != nil {
		return err
	}
	tempName := tempFile.Name()

	if _, err := io.Copy(tempFile, reader); err != nil {
		tempFile.Close() // return value is ignored as we are already on error path
		os.Remove(tempName)
		return err
	}

	if err := tempFile.Close(); err != nil {
		os.Remove(tempName)
		return err
	}

	if chmod {
		if err := os.Chmod(tempName, mode); err != nil {
			os.Remove(tempName)
			return err
		}
	}

	if err := fs.RenameWithFallback(tempName, filename); err != nil {
		os.Remove(tempName)
		return err
	}
	return nil
}

// createAtomicTempFile creates the temporary file beside filename. When chmod
// is false the file is created with mode and never chmod'ed, so the umask
// applies at creation time; the 0600 name reservation from os.CreateTemp is
// released first because the final name must stay unpredictable.
func createAtomicTempFile(filename string, mode os.FileMode, chmod bool) (*os.File, error) {
	tempFile, err := os.CreateTemp(filepath.Split(filename))
	if err != nil {
		return nil, err
	}
	if chmod {
		return tempFile, nil
	}
	tempName := tempFile.Name()
	tempFile.Close()
	if err := os.Remove(tempName); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(tempName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return nil, err
	}
	return f, nil
}
