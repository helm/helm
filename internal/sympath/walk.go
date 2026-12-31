/*
Copyright (c) for portions of walk.go are held by The Go Authors, 2009 and are
provided under the BSD license.

https://github.com/golang/go/blob/master/LICENSE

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

package sympath

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
)

// Walk walks the file tree rooted at root, calling walkFn for each file or directory
// in the tree, including root. All errors that arise visiting files and directories
// are filtered by walkFn. The files are walked in lexical order, which makes the
// output deterministic but means that for very large directories Walk can be
// inefficient. Walk follows symbolic links.
func Walk(root string, walkFn filepath.WalkFunc) error {
	info, err := os.Lstat(root)
	if err != nil {
		err = walkFn(root, nil, err)
	} else {
		err = symwalk(root, info, walkFn, nil)
	}
	if errors.Is(err, filepath.SkipDir) {
		return nil
	}
	return err
}

// readDirNames reads the directory named by dirname and returns
// a sorted list of directory entries.
func readDirNames(dirname string) ([]string, error) {
	f, err := os.Open(dirname)
	if err != nil {
		return nil, err
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}

// symwalk recursively descends path, calling walkFn. ancestors holds the
// resolved paths of the directories currently being walked, so that a
// symlink pointing back into one of them can be reported instead of
// recursing until the path grows too long to open.
func symwalk(path string, info os.FileInfo, walkFn filepath.WalkFunc, ancestors []string) error {
	resolved := ""
	// Recursively walk symlinked directories.
	if IsSymlink(info) {
		var err error
		resolved, err = filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("error evaluating symlink %s: %w", path, err)
		}
		// This log message is to highlight a symlink that is being used within a chart, symlinks can be used for nefarious reasons.
		slog.Info("found symbolic link in path. Contents of linked file included and used", "path", path, "resolved", resolved)
		if info, err = os.Lstat(resolved); err != nil {
			return err
		}
	}

	if info.IsDir() {
		// Resolve the directory so that the same directory reached
		// through different symlink names compares equal. A directory
		// that is already an ancestor means the walk would loop.
		// Symlinked dirs were already resolved above.
		if resolved == "" {
			var err error
			resolved, err = filepath.EvalSymlinks(path)
			if err != nil {
				// Don't silently fall back to an unresolved path:
				// cycle detection would quietly stop working.
				return walkFn(path, info, err)
			}
		}
		for _, ancestor := range ancestors {
			if resolved == ancestor {
				return fmt.Errorf("symlink cycle detected: %s resolves to %s, which is already being walked", path, resolved)
			}
		}
		// Siblings share the backing array and overwrite the same
		// slot in turn. That is fine while the walk is sequential;
		// copy before parallelising.
		ancestors = append(ancestors, resolved)
	}

	if err := walkFn(path, info, nil); err != nil {
		return err
	}

	if !info.IsDir() {
		return nil
	}

	names, err := readDirNames(path)
	if err != nil {
		return walkFn(path, info, err)
	}

	for _, name := range names {
		filename := filepath.Join(path, name)
		fileInfo, err := os.Lstat(filename)
		if err != nil {
			if err := walkFn(filename, fileInfo, err); err != nil && !errors.Is(err, filepath.SkipDir) {
				return err
			}
		} else {
			err = symwalk(filename, fileInfo, walkFn, ancestors)
			if err != nil {
				if (!fileInfo.IsDir() && !IsSymlink(fileInfo)) || !errors.Is(err, filepath.SkipDir) {
					return err
				}
			}
		}
	}
	return nil
}

// IsSymlink is used to determine if the fileinfo is a symbolic link.
func IsSymlink(fi os.FileInfo) bool {
	return fi.Mode()&os.ModeSymlink != 0
}
