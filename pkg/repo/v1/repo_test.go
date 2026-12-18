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
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testRepositoriesFile = "testdata/repositories.yaml"

func TestFile(t *testing.T) {
	rf := NewFile()
	rf.Add(
		&Entry{
			Name: "stable",
			URL:  "https://example.com/stable/charts",
		},
		&Entry{
			Name: "incubator",
			URL:  "https://example.com/incubator",
		},
	)

	require.Len(t, rf.Repositories, 2, "Expected 2 repositories")

	assert.False(t, rf.Has("nosuchrepo"), "Found nonexistent repo")
	assert.True(t, rf.Has("incubator"), "incubator repo is missing")

	stable := rf.Repositories[0]
	assert.Equal(t, "stable", stable.Name, "stable is not named stable")
	assert.Equal(t, "https://example.com/stable/charts", stable.URL, "Wrong URL for stable")
}

func TestNewFile(t *testing.T) {
	expects := NewFile()
	expects.Add(
		&Entry{
			Name: "stable",
			URL:  "https://example.com/stable/charts",
		},
		&Entry{
			Name: "incubator",
			URL:  "https://example.com/incubator",
		},
	)

	file, err := LoadFile(testRepositoriesFile)
	require.NoErrorf(t, err, "%q could not be loaded", testRepositoriesFile)

	require.Lenf(t, file.Repositories, len(expects.Repositories), "Unexpected repo data: %#v", file.Repositories)

	for i, expect := range expects.Repositories {
		got := file.Repositories[i]
		assert.Equalf(t, expect.Name, got.Name, "Expected name %q, got %q", expect.Name, got.Name)
		assert.Equalf(t, expect.URL, got.URL, "Expected url %q, got %q", expect.URL, got.URL)
	}
}

func TestRepoFile_Get(t *testing.T) {
	repo := NewFile()
	repo.Add(
		&Entry{
			Name: "first",
			URL:  "https://example.com/first",
		},
		&Entry{
			Name: "second",
			URL:  "https://example.com/second",
		},
		&Entry{
			Name: "third",
			URL:  "https://example.com/third",
		},
		&Entry{
			Name: "fourth",
			URL:  "https://example.com/fourth",
		},
	)

	name := "second"

	entry := repo.Get(name)
	require.NotNilf(t, entry, "Expected repo entry %q to be found", name)

	assert.Equalf(t, "https://example.com/second", entry.URL, "Expected repo URL to be %q but got %q", "https://example.com/second", entry.URL)

	entry = repo.Get("nonexistent")
	assert.Nilf(t, entry, "Got unexpected entry %+v", entry)
}

func TestRemoveRepository(t *testing.T) {
	sampleRepository := NewFile()
	sampleRepository.Add(
		&Entry{
			Name: "stable",
			URL:  "https://example.com/stable/charts",
		},
		&Entry{
			Name: "incubator",
			URL:  "https://example.com/incubator",
		},
	)

	removeRepository := "stable"
	assert.Truef(t, sampleRepository.Remove(removeRepository), "expected repository %s not found", removeRepository)
	assert.Falsef(t, sampleRepository.Has(removeRepository), "repository %s not deleted", removeRepository)
}

func TestUpdateRepository(t *testing.T) {
	sampleRepository := NewFile()
	sampleRepository.Add(
		&Entry{
			Name: "stable",
			URL:  "https://example.com/stable/charts",
		},
		&Entry{
			Name: "incubator",
			URL:  "https://example.com/incubator",
		},
	)
	newRepoName := "sample"
	sampleRepository.Update(&Entry{
		Name: newRepoName,
		URL:  "https://example.com/sample",
	})

	assert.Truef(t, sampleRepository.Has(newRepoName), "expected repository %s not found", newRepoName)
	repoCount := len(sampleRepository.Repositories)

	sampleRepository.Update(&Entry{
		Name: newRepoName,
		URL:  "https://example.com/sample",
	})

	assert.Lenf(t, sampleRepository.Repositories, repoCount, "invalid number of repositories found %d, expected number of repositories %d", len(sampleRepository.Repositories), repoCount)
}

func TestWriteFile(t *testing.T) {
	sampleRepository := NewFile()
	sampleRepository.Add(
		&Entry{
			Name: "stable",
			URL:  "https://example.com/stable/charts",
		},
		&Entry{
			Name: "incubator",
			URL:  "https://example.com/incubator",
		},
	)

	file, err := os.CreateTemp(t.TempDir(), "helm-repo")
	require.NoErrorf(t, err, "failed to create test-file")
	defer os.Remove(file.Name())
	require.NoErrorf(t, sampleRepository.WriteFile(file.Name(), 0o600), "failed to write file")

	repos, err := LoadFile(file.Name())
	require.NoErrorf(t, err, "failed to load file")
	for _, repo := range sampleRepository.Repositories {
		assert.Truef(t, repos.Has(repo.Name), "expected repository %s not found", repo.Name)
	}
}

func TestWriteFileKeepsPreviousContentsOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a read-only directory does not prevent replacing a file on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the directory cannot reject a new file")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "repositories.yaml")

	old := NewFile()
	old.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	require.NoErrorf(t, old.WriteFile(path, 0o600), "failed to write the initial file")

	require.NoErrorf(t, os.Chmod(dir, 0o500), "failed to make %q read-only", dir)
	t.Cleanup(func() {
		require.NoErrorf(t, os.Chmod(dir, 0o700), "failed to restore permissions on %q", dir)
	})

	fresh := NewFile()
	fresh.Add(&Entry{Name: "incubator", URL: "https://example.com/incubator"})
	err := fresh.WriteFile(path, 0o600)
	require.Error(t, err, "expected the write to fail in a directory that rejects new files")

	repos, err := LoadFile(path)
	require.NoError(t, err, "the previous file must still load")
	assert.Truef(t, repos.Has("stable"), "expected the previous entry to survive, got %v", repos.Repositories)
	assert.Falsef(t, repos.Has("incubator"), "unexpected entry from the failed write: %v", repos.Repositories)
}

func TestWriteFileRelativeBareNameUsesDestinationDir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	badTmp := filepath.Join(t.TempDir(), "missing-tmpdir")
	t.Setenv("TMPDIR", badTmp)
	t.Setenv("TMP", badTmp)

	old := NewFile()
	old.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	require.NoError(t, old.WriteFile("repositories.yaml", 0o600), "creating a new file")

	fresh := NewFile()
	fresh.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	fresh.Add(&Entry{Name: "incubator", URL: "https://example.com/incubator"})
	require.NoError(t, fresh.WriteFile("repositories.yaml", 0o600), "replacing an existing file")

	repos, err := LoadFile(filepath.Join(dir, "repositories.yaml"))
	require.NoError(t, err)
	assert.True(t, repos.Has("incubator"))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.Equal(t, []string{"repositories.yaml"}, names)
}

func TestWriteFileCreatesThroughDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "shared-repositories.yaml")
	link := filepath.Join(dir, "repositories.yaml")
	require.NoError(t, os.Symlink(target, link))

	f := NewFile()
	f.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	require.NoError(t, f.WriteFile(link, 0o600))

	fi, err := os.Lstat(link)
	require.NoError(t, err)
	assert.NotEqual(t, os.FileMode(0), fi.Mode()&os.ModeSymlink, "destination symlink must be preserved")

	repos, err := LoadFile(target)
	require.NoError(t, err)
	assert.True(t, repos.Has("stable"))
}

func TestWriteFileCreatesThroughDanglingSymlinkChain(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared.yaml")
	middle := filepath.Join(dir, "middle.yaml")
	link := filepath.Join(dir, "repositories.yaml")
	require.NoError(t, os.Symlink("shared.yaml", middle))
	require.NoError(t, os.Symlink(middle, link))

	f := NewFile()
	f.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	require.NoError(t, f.WriteFile(link, 0o600))

	for _, l := range []string{link, middle} {
		fi, err := os.Lstat(l)
		require.NoError(t, err)
		assert.NotEqual(t, os.FileMode(0), fi.Mode()&os.ModeSymlink, "%s must stay a symlink", l)
	}

	repos, err := LoadFile(shared)
	require.NoError(t, err)
	assert.True(t, repos.Has("stable"))
}

func TestWriteFileSymlinkLoop(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.yaml")
	b := filepath.Join(dir, "b.yaml")
	require.NoError(t, os.Symlink(b, a))
	require.NoError(t, os.Symlink(a, b))

	f := NewFile()
	err := f.WriteFile(a, 0o600)
	require.Error(t, err)
	require.ErrorIsf(t, err, syscall.ELOOP, "a link loop must stay recognizable as ELOOP")

	for _, l := range []string{a, b} {
		fi, err := os.Lstat(l)
		require.NoError(t, err)
		assert.NotEqual(t, os.FileMode(0), fi.Mode()&os.ModeSymlink, "%s must stay a symlink", l)
	}
}

func TestWriteFileRejectsNonRegularDestination(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "repositories.d")
	require.NoError(t, os.Mkdir(target, 0o755))
	link := filepath.Join(dir, "repositories.yaml")
	require.NoError(t, os.Symlink(target, link))

	f := NewFile()
	for _, p := range []string{target, link} {
		err := f.WriteFile(p, 0o600)
		require.Error(t, err, p)
		assert.Contains(t, err.Error(), "not a regular file", p)
	}

	fi, err := os.Lstat(link)
	require.NoError(t, err)
	assert.NotEqual(t, os.FileMode(0), fi.Mode()&os.ModeSymlink, "link must stay a symlink")
	fi, err = os.Lstat(target)
	require.NoError(t, err)
	assert.True(t, fi.IsDir(), "directory must not be replaced")
}

func TestWriteFileRejectsPathThroughRegularFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "repositories.yaml")

	old := NewFile()
	old.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	require.NoError(t, old.WriteFile(path, 0o600))

	fresh := NewFile()
	fresh.Add(&Entry{Name: "incubator", URL: "https://example.com/incubator"})
	sep := string(filepath.Separator)
	for _, tc := range []struct {
		path  string
		errno error
	}{
		{path + sep, syscall.ENOTDIR},
		{path + sep + ".", syscall.ENOTDIR},
		{path + sep + ".." + sep + "repositories.yaml", syscall.ENOTDIR},
	} {
		err := fresh.WriteFile(tc.path, 0o600)
		require.Errorf(t, err, "LoadFile rejects %q, so it must not name a write target", tc.path)
		require.ErrorIsf(t, err, tc.errno, "%q must stay recognizable as %v", tc.path, tc.errno)
	}

	repos, err := LoadFile(path)
	require.NoError(t, err)
	assert.False(t, repos.Has("incubator"), "unexpected write through a regular file: %v", repos.Repositories)
}

func TestWriteFileRejectsUnresolvedParentComponent(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "repositories.yaml")
	shared := filepath.Join(dir, "shared.yaml")
	// The kernel cannot resolve ".." below a directory that does not exist, so
	// the link stays dangling and nothing may be created beside it.
	unresolved := "missing" + string(filepath.Separator) + ".." + string(filepath.Separator) + "shared.yaml"
	require.NoError(t, os.Symlink(unresolved, link))

	f := NewFile()
	f.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	err := f.WriteFile(link, 0o600)
	require.Error(t, err)
	require.ErrorIs(t, err, os.ErrNotExist, "an unresolved parent must stay recognizable as not-found")

	fi, err := os.Lstat(link)
	require.NoError(t, err)
	assert.NotEqual(t, os.FileMode(0), fi.Mode()&os.ModeSymlink, "destination symlink must be preserved")
	_, err = os.Lstat(shared)
	assert.True(t, os.IsNotExist(err), "a path LoadFile rejects must not create its cleaned form")
}

func TestWriteFileUpdatesSymlinkTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "shared-repositories.yaml")
	link := filepath.Join(dir, "repositories.yaml")

	old := NewFile()
	old.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	require.NoError(t, old.WriteFile(target, 0o640))
	// Set the mode explicitly: a new file is created with perm filtered by the
	// umask, so the assertion below must not depend on the caller's umask.
	require.NoError(t, os.Chmod(target, 0o640))
	require.NoError(t, os.Symlink(target, link))

	fresh := NewFile()
	fresh.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	fresh.Add(&Entry{Name: "incubator", URL: "https://example.com/incubator"})
	require.NoError(t, fresh.WriteFile(link, 0o600))

	fi, err := os.Lstat(link)
	require.NoError(t, err)
	assert.NotEqual(t, os.FileMode(0), fi.Mode()&os.ModeSymlink, "destination symlink must be preserved")

	repos, err := LoadFile(target)
	require.NoError(t, err)
	assert.True(t, repos.Has("stable"))
	assert.True(t, repos.Has("incubator"))

	info, err := os.Stat(target)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		assert.Equalf(t, os.FileMode(0o640), info.Mode().Perm(), "existing target mode must be preserved")
	}
}

func TestWriteFileResolvesPathTheKernelResolves(t *testing.T) {
	dir := t.TempDir()
	actual := filepath.Join(dir, "actual")
	require.NoError(t, os.MkdirAll(filepath.Join(actual, "sub"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(actual, "sub"), filepath.Join(dir, "alias")))

	old := NewFile()
	old.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})

	// A ".." behind a link component climbs out of the link's target, not out
	// of the directory holding the link, so this is actual/repositories.yaml.
	// The literal path is used because filepath.Join would clean the ".." away.
	viaParent := dir + "/alias/../repositories.yaml"
	require.NoError(t, old.WriteFile(viaParent, 0o600))

	fresh := NewFile()
	fresh.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	fresh.Add(&Entry{Name: "incubator", URL: "https://example.com/incubator"})
	require.NoError(t, fresh.WriteFile(viaParent, 0o600))

	repos, err := LoadFile(viaParent)
	require.NoError(t, err)
	assert.True(t, repos.Has("incubator"), "the file LoadFile reads must be the one written")

	_, err = os.Lstat(filepath.Join(dir, "repositories.yaml"))
	assert.True(t, os.IsNotExist(err), "nothing may be written beside the link")

	// A link payload that climbs out of its own directory is followed too.
	linkInSub := filepath.Join(actual, "sub", "repositories.yaml")
	require.NoError(t, os.Symlink(filepath.Join("..", "..", "shared.yaml"), linkInSub))
	require.NoError(t, fresh.WriteFile(linkInSub, 0o600))

	repos, err = LoadFile(filepath.Join(dir, "shared.yaml"))
	require.NoError(t, err)
	assert.True(t, repos.Has("incubator"), "the link payload must be resolved")

	fi, err := os.Lstat(linkInSub)
	require.NoError(t, err)
	assert.NotEqual(t, os.FileMode(0), fi.Mode()&os.ModeSymlink, "the link must be kept")
}

func TestWriteFilePreservesExistingPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not implement POSIX permission bits")
	}

	path := filepath.Join(t.TempDir(), "repositories.yaml")

	old := NewFile()
	old.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	require.NoError(t, old.WriteFile(path, 0o640))

	// The umask filters the perm used when creating the file, so set the mode
	// being preserved explicitly instead of assuming the write produced it.
	require.NoError(t, os.Chmod(path, 0o640))
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equalf(t, os.FileMode(0o640), info.Mode().Perm(), "fixture must start at 0o640")

	fresh := NewFile()
	fresh.Add(&Entry{Name: "stable", URL: "https://example.com/stable/charts"})
	fresh.Add(&Entry{Name: "incubator", URL: "https://example.com/incubator"})
	require.NoError(t, fresh.WriteFile(path, 0o600))

	info, err = os.Stat(path)
	require.NoError(t, err)
	assert.Equalf(t, os.FileMode(0o640), info.Mode().Perm(), "existing file mode must be preserved")
}

func TestSplitComponents(t *testing.T) {
	assert.Equal(t, []string{"config", "repositories.yaml"}, splitComponents("/config/repositories.yaml"))
	assert.Equal(t, []string{"..", "shared.yaml"}, splitComponents("../shared.yaml"))
	assert.Nil(t, splitComponents("/"))

	if runtime.GOOS == "windows" {
		// Windows accepts both separators, and a link payload written with
		// either one has to split the same way.
		assert.Equal(t, []string{"config", "repositories.yaml"}, splitComponents(`\config\repositories.yaml`))
		assert.Equal(t, []string{"..", "shared.yaml"}, splitComponents(`..\shared.yaml`))
		return
	}

	// Elsewhere a backslash is an ordinary character in a file name.
	assert.Equal(t, []string{`config\repositories.yaml`}, splitComponents(`/config\repositories.yaml`))
}

func TestRepoFileAbsPathDriveRelative(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drive-relative paths only exist on Windows")
	}

	// "X:name" resolves against the current directory the OS keeps for that
	// drive, which is the working directory when it is on the same drive.
	wd, err := os.Getwd()
	require.NoError(t, err)
	drive := filepath.VolumeName(wd)
	require.NotEmpty(t, drive)

	got, err := repoFileAbsPath(drive + "repositories.yaml")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(wd, "repositories.yaml"), got)

	got, err = repoFileAbsPath(drive + `sub\repositories.yaml`)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(wd, "sub", "repositories.yaml"), got)

	// It follows the working directory when that changes.
	sub := t.TempDir()
	t.Chdir(sub)
	got, err = repoFileAbsPath(filepath.VolumeName(sub) + ":repositories.yaml")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(sub, "repositories.yaml"), got)

	// A rooted path without a volume belongs to the working directory's drive.
	got, err = repoFileAbsPath(`\config\repositories.yaml`)
	require.NoError(t, err)
	assert.Equal(t, filepath.VolumeName(sub)+`\config\repositories.yaml`, got)
}

func TestRepoNotExists(t *testing.T) {
	_, err := LoadFile("/this/path/does/not/exist.yaml")
	require.Error(t, err, "expected err to be non-nil when path does not exist")
	assert.ErrorContains(t, err, "couldn't load repositories file", "expected prompt `couldn't load repositories file`")
}

func TestRemoveRepositoryInvalidEntries(t *testing.T) {
	sampleRepository := NewFile()
	sampleRepository.Add(
		&Entry{
			Name: "stable",
			URL:  "https://example.com/stable/charts",
		},
		&Entry{
			Name: "incubator",
			URL:  "https://example.com/incubator",
		},
		&Entry{},
		nil,
		&Entry{
			Name: "test",
			URL:  "https://example.com/test",
		},
	)

	removeRepository := "stable"
	assert.Truef(t, sampleRepository.Remove(removeRepository), "expected repository %s not found", removeRepository)
	assert.Falsef(t, sampleRepository.Has(removeRepository), "repository %s not deleted", removeRepository)
}
