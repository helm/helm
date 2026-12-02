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
	tempDir, pattern := filepath.Split(filename)
	if tempDir == "" {
		tempDir = "."
	}

	tempFile, err := os.CreateTemp(tempDir, pattern)
	if err != nil {
		return err
	}
	tempName := tempFile.Name()
	renamed := false
	defer func() {
		if !renamed {
			// Close before Remove so Windows does not fail to delete an open handle.
			_ = tempFile.Close()
			_ = os.Remove(tempName)
		}
	}()

	if _, err := io.Copy(tempFile, reader); err != nil {
		return err
	}

	if err := tempFile.Close(); err != nil {
		return err
	}

	if err := os.Chmod(tempName, mode); err != nil {
		return err
	}

	if err := fs.RenameWithFallback(tempName, filename); err != nil {
		return err
	}
	renamed = true
	return nil
}
