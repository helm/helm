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

package repo

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"sigs.k8s.io/yaml"

	"helm.sh/helm/v4/internal/fileutil"
)

// File represents the repositories.yaml file
type File struct {
	APIVersion   string    `json:"apiVersion"`
	Generated    time.Time `json:"generated"`
	Repositories []*Entry  `json:"repositories"`
}

// NewFile generates an empty repositories file.
//
// Generated and APIVersion are automatically set.
func NewFile() *File {
	return &File{
		APIVersion:   APIVersionV1,
		Generated:    time.Now(),
		Repositories: []*Entry{},
	}
}

// LoadFile takes a file at the given path and returns a File object
func LoadFile(path string) (*File, error) {
	r := new(File)
	b, err := os.ReadFile(path)
	if err != nil {
		return r, fmt.Errorf("couldn't load repositories file (%s): %w", path, err)
	}

	err = yaml.Unmarshal(b, r)
	return r, err
}

// Add adds one or more repo entries to a repo file.
func (r *File) Add(re ...*Entry) {
	r.Repositories = append(r.Repositories, re...)
}

// Update attempts to replace one or more repo entries in a repo file. If an
// entry with the same name doesn't exist in the repo file it will add it.
func (r *File) Update(re ...*Entry) {
	for _, target := range re {
		r.update(target)
	}
}

func (r *File) update(e *Entry) {
	for j, repo := range r.Repositories {
		if repo.Name == e.Name {
			r.Repositories[j] = e
			return
		}
	}
	r.Add(e)
}

// Has returns true if the given name is already a repository name.
func (r *File) Has(name string) bool {
	entry := r.Get(name)
	return entry != nil
}

// Get returns an entry with the given name if it exists, otherwise returns nil
func (r *File) Get(name string) *Entry {
	for _, entry := range r.Repositories {
		if entry.Name == name {
			return entry
		}
	}
	return nil
}

// Remove removes the entry from the list of repositories.
func (r *File) Remove(name string) bool {
	cp := []*Entry{}
	found := false
	for _, rf := range r.Repositories {
		if rf == nil {
			continue
		}
		if rf.Name == name {
			found = true
			continue
		}
		cp = append(cp, rf)
	}
	r.Repositories = cp
	return found
}

// WriteFile writes a repositories file to the given path atomically.
// The path is made absolute before writing so the temporary file is created in
// the destination directory (including for bare relative names). A destination
// that is a symlink is resolved and the shared target is updated, including when
// the final target is missing. perm is used only when creating a new file and is
// subject to the process umask, matching os.WriteFile; an existing destination
// keeps its mode.
func (r *File) WriteFile(path string, perm os.FileMode) error {
	data, err := yaml.Marshal(r)
	if err != nil {
		return err
	}

	writePath, err := resolveRepoFileWritePath(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(writePath), 0o755); err != nil {
		return err
	}

	if fi, err := os.Stat(writePath); err == nil {
		return fileutil.AtomicWriteFile(writePath, bytes.NewReader(data), fi.Mode().Perm())
	} else if !os.IsNotExist(err) {
		return err
	}

	// A new file is created with perm subject to the process umask, the way
	// os.WriteFile does; an existing destination keeps its mode above.
	return fileutil.AtomicWriteFileNew(writePath, bytes.NewReader(data), perm)
}

// maxRepoFileSymlinkHops bounds how many links resolveRepoFileWritePath
// follows, matching the limit Linux applies to path resolution.
const maxRepoFileSymlinkHops = 40

// repoFileAbsPath makes path absolute without cleaning it, so ".." components
// still resolve after the links in front of them have been followed.
//
// On Windows a path can be rooted without a volume ("\config\x"), which
// filepath.IsAbs reports as relative; it belongs to the current drive. A path
// with a volume that is still relative ("C:x") belongs to that drive's own
// current directory, which filepath.Abs resolves for "X:.".
func repoFileAbsPath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	if volume := filepath.VolumeName(path); volume != "" {
		base, err := repoFileDriveCWD(volume)
		if err != nil {
			return "", err
		}
		return base + string(filepath.Separator) + strings.TrimLeft(path[len(volume):], `\/`), nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if repoFileRooted(path) {
		return filepath.VolumeName(wd) + string(filepath.Separator) + strings.TrimLeft(path, `\/`), nil
	}
	return wd + string(filepath.Separator) + path, nil
}

// repoFileDriveCWD returns the current directory the OS keeps for a drive.
// Resolving "X:." goes through the same per-drive current directory that
// CreateFile uses for "X:name"; "." carries no "..", so nothing is cleaned
// away before the remaining components are walked.
func repoFileDriveCWD(volume string) (string, error) {
	return filepath.Abs(volume + ".")
}

// repoFileRooted reports whether path starts at the root of the current drive
// without naming the drive. Only Windows can express that.
func repoFileRooted(path string) bool {
	if filepath.Separator != '\\' {
		return false
	}
	return strings.HasPrefix(path, `\`) || strings.HasPrefix(path, "/")
}

// requireRepoFileDir reports the ENOTDIR the kernel would return when cur is
// not a directory, which is the case for every path component that has to be
// traversed rather than replaced.
func requireRepoFileDir(cur, abs string) error {
	fi, err := os.Lstat(cur)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return &os.PathError{Op: "resolve", Path: abs, Err: syscall.ENOTDIR}
	}
	return nil
}

// resolveRepoFileWritePath returns an absolute write path, following symlinks
// the way the kernel does for LoadFile. When the path ends in a missing
// target, every link in front of it is followed to that target so it can be
// created while all links are kept. A final target that exists but is not a
// regular file is an error, and so is a path the kernel could not read: a
// non-final component that is not a directory, or a parent component below a
// component that does not exist. Both would otherwise be cleaned into a
// different path than the one LoadFile rejects.
//
// Components are resolved one at a time rather than cleaning the path first:
// for "alias/../repositories.yaml" with alias -> actual/sub, the kernel reads
// the parent of the link's target (actual/repositories.yaml), while a lexical
// clean lands beside alias and would write a file LoadFile never reads.
func resolveRepoFileWritePath(path string) (string, error) {
	abs, err := repoFileAbsPath(path)
	if err != nil {
		return "", err
	}

	volume, pending := splitRepoFilePath(abs)
	cur := volume + string(filepath.Separator)
	hops := 0

	for len(pending) > 0 {
		comp := pending[0]
		pending = pending[1:]

		switch comp {
		case "", ".":
			// A trailing separator or a "." component only names a directory,
			// so the path the kernel accepts here must be one.
			if err := requireRepoFileDir(cur, abs); err != nil {
				return "", err
			}
			continue
		case "..":
			if err := requireRepoFileDir(cur, abs); err != nil {
				return "", err
			}
			// cur holds no unresolved links, so its parent is the real one.
			if parent := filepath.Dir(cur); parent != cur {
				cur = parent
			}
			continue
		}

		next := filepath.Join(cur, comp)
		fi, err := os.Lstat(next)
		if err != nil {
			if os.IsNotExist(err) {
				// Nothing under a missing directory can be a link. Remaining
				// parent or current-directory components would be resolved by
				// the kernel against that missing directory, so they are
				// rejected instead of being cleaned into another path.
				for _, rest := range pending {
					if rest == "" || rest == "." || rest == ".." {
						return "", &os.PathError{Op: "resolve", Path: abs, Err: syscall.ENOENT}
					}
				}
				return filepath.Join(append([]string{next}, pending...)...), nil
			}
			return "", err
		}

		if fi.Mode()&os.ModeSymlink == 0 {
			// A non-final component that is not a directory makes the path
			// unreadable for LoadFile, so it must not select a write target.
			if len(pending) > 0 && !fi.IsDir() {
				return "", &os.PathError{Op: "resolve", Path: abs, Err: syscall.ENOTDIR}
			}
			cur = next
			continue
		}

		hops++
		if hops > maxRepoFileSymlinkHops {
			return "", &os.PathError{Op: "resolve", Path: abs, Err: syscall.ELOOP}
		}
		link, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(link) {
			var linkPending []string
			volume, linkPending = splitRepoFilePath(link)
			pending = append(linkPending, pending...)
			cur = volume + string(filepath.Separator)
			continue
		}
		pending = append(splitComponents(link), pending...)
	}

	fi, err := os.Lstat(cur)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("repository destination %q is not a regular file (mode %s)", cur, fi.Mode())
	}
	return cur, nil
}

// splitRepoFilePath splits an absolute path into its volume and the components
// below it.
func splitRepoFilePath(path string) (string, []string) {
	volume := filepath.VolumeName(path)
	return volume, splitComponents(strings.TrimPrefix(path, volume))
}

// splitComponents splits a path fragment into its components, dropping the
// leading separator of an absolute path. Windows accepts both "/" and "\\" as
// separators, so a link payload written with either one has to split: split on
// only the platform separator and "alias/../repositories.yaml" stays a single
// component, which resolves against the wrong directory.
func splitComponents(path string) []string {
	path = strings.TrimPrefix(filepath.ToSlash(path), "/")
	if path == "" {
		return nil
	}
	return strings.Split(path, "/")
}
