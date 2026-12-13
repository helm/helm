/*
Copyright (c) for portions of walk_test.go are held by The Go Authors, 2009 and are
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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type Node struct {
	name          string
	entries       []*Node // nil if the entry is a file
	marks         int
	expectedMarks int
	symLinkedTo   string
}

var tree = &Node{
	"testdata",
	[]*Node{
		{"a", nil, 0, 1, ""},
		{"b", []*Node{}, 0, 1, ""},
		{"c", nil, 0, 2, ""},
		{"d", nil, 0, 0, "c"},
		{
			"e",
			[]*Node{
				{"x", nil, 0, 1, ""},
				{"y", []*Node{}, 0, 1, ""},
				{
					"z",
					[]*Node{
						{"u", nil, 0, 1, ""},
						{"v", nil, 0, 1, ""},
						{"w", nil, 0, 1, ""},
					},
					0,
					1,
					"",
				},
			},
			0,
			1,
			"",
		},
	},
	0,
	1,
	"",
}

func walkTree(n *Node, path string, f func(path string, n *Node)) {
	f(path, n)
	for _, e := range n.entries {
		walkTree(e, filepath.Join(path, e.name), f)
	}
}

func makeTree(t *testing.T) {
	t.Helper()
	walkTree(tree, tree.name, func(path string, n *Node) {
		if n.entries == nil {
			if n.symLinkedTo != "" {
				require.NoError(t, os.Symlink(n.symLinkedTo, path), "makeTree")
			} else {
				fd, err := os.Create(path)
				require.NoError(t, err, "makeTree")
				fd.Close()
			}
		} else {
			require.NoError(t, os.Mkdir(path, 0o770), "makeTree")
		}
	})
}

func checkMarks(t *testing.T, report bool) {
	t.Helper()
	walkTree(tree, tree.name, func(path string, n *Node) {
		if report {
			assert.Equal(t, n.expectedMarks, n.marks, "node %s", path)
		}
		n.marks = 0
	})
}

// Assumes that each node name is unique. Good enough for a test.
// If clearIncomingError is true, any incoming error is cleared before
// return. The errors are always accumulated, though.
func mark(info os.FileInfo, err error, errors *[]error, clearIncomingError bool) error {
	if err != nil {
		*errors = append(*errors, err)
		if clearIncomingError {
			return nil
		}
		return err
	}
	name := info.Name()
	walkTree(tree, tree.name, func(_ string, n *Node) {
		if n.name == name {
			n.marks++
		}
	})
	return nil
}

func TestWalk(t *testing.T) {
	makeTree(t)
	errors := make([]error, 0, 10)
	markFn := func(_ string, info os.FileInfo, err error) error {
		return mark(info, err, &errors, true)
	}
	// Expect no errors.
	require.NoError(t, Walk(tree.name, markFn))
	require.Empty(t, errors, "unexpected errors")
	checkMarks(t, true)

	// cleanup
	assert.NoError(t, os.RemoveAll(tree.name), "removeTree")
}

func TestWalkSymlinkCycle(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "templates")
	require.NoError(t, os.Mkdir(sub, 0o770))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Chart.yaml"), []byte("name: x\n"), 0o644))
	// templates/loop points back at the chart root.
	require.NoError(t, os.Symlink(dir, filepath.Join(sub, "loop")))

	count := 0
	err := Walk(dir, func(_ string, _ os.FileInfo, err error) error {
		count++
		return err
	})
	require.ErrorContains(t, err, "symlink cycle detected")
	// dir, Chart.yaml, templates; walkFn is not called for the loop.
	assert.Equal(t, 3, count, "walk should stop at the cycle, not recurse into it")
}

func TestWalkSymlinkCycleDeepChain(t *testing.T) {
	dir := t.TempDir()
	deep := filepath.Join(dir, "a", "b")
	require.NoError(t, os.MkdirAll(deep, 0o770))
	require.NoError(t, os.Symlink(dir, filepath.Join(deep, "loop")))

	count := 0
	err := Walk(dir, func(_ string, _ os.FileInfo, err error) error {
		count++
		return err
	})
	require.ErrorContains(t, err, "symlink cycle detected")
	// dir, a, b; walkFn is not called for the loop.
	assert.Equal(t, 3, count)
}

func TestWalkSymlinkUnequalDepths(t *testing.T) {
	// The same directory linked at different depths is not a cycle.
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	require.NoError(t, os.Mkdir(real, 0o770))
	require.NoError(t, os.WriteFile(filepath.Join(real, "a.yaml"), []byte("a: true\n"), 0o644))
	require.NoError(t, os.Symlink(real, filepath.Join(dir, "link1")))
	sub := filepath.Join(dir, "sub")
	require.NoError(t, os.Mkdir(sub, 0o770))
	require.NoError(t, os.Symlink(real, filepath.Join(sub, "link2")))

	var files []string
	err := Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			rel, relErr := filepath.Rel(dir, path)
			require.NoError(t, relErr)
			files = append(files, rel)
		}
		return err
	})
	require.NoError(t, err)
	assert.Equal(t, []string{
		filepath.Join("link1", "a.yaml"),
		filepath.Join("real", "a.yaml"),
		filepath.Join("sub", "link2", "a.yaml"),
	}, files)
}

func TestWalkSymlinkToSiblingDir(t *testing.T) {
	// The same directory linked from two places is not a cycle and
	// should still be walked under both names.
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	require.NoError(t, os.Mkdir(real, 0o770))
	require.NoError(t, os.WriteFile(filepath.Join(real, "a.yaml"), []byte("a: true\n"), 0o644))
	require.NoError(t, os.Symlink(real, filepath.Join(dir, "link1")))
	require.NoError(t, os.Symlink(real, filepath.Join(dir, "link2")))

	var files []string
	err := Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			rel, relErr := filepath.Rel(dir, path)
			require.NoError(t, relErr)
			files = append(files, rel)
		}
		return err
	})
	require.NoError(t, err)
	assert.Equal(t, []string{
		filepath.Join("link1", "a.yaml"),
		filepath.Join("link2", "a.yaml"),
		filepath.Join("real", "a.yaml"),
	}, files)
}
