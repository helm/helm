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

package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// emptyFiles writes n zero-byte regular files.
func emptyFiles(t *testing.T, w *tar.Writer, n int) {
	t.Helper()
	for i := range n {
		require.NoError(t, w.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg,
			Name:     fmt.Sprintf("dir/empty%d", i),
		}))
	}
}

// dirsAndFile writes n directory entries followed by one zero-byte file.
func dirsAndFile(t *testing.T, w *tar.Writer, n int) {
	t.Helper()
	for i := range n {
		require.NoError(t, w.WriteHeader(&tar.Header{
			Typeflag: tar.TypeDir,
			Name:     fmt.Sprintf("dir/sub%d/", i),
			Mode:     0o755,
		}))
	}
	emptyFiles(t, w, 1)
}

func TestLoadArchiveFiles(t *testing.T) {
	tcs := []struct {
		name         string
		limitEntries int
		generate     func(w *tar.Writer)
		check        func(t *testing.T, files []*BufferedFile, err error)
	}{
		{
			name:     "empty input should return no files",
			generate: func(_ *tar.Writer) {},
			check: func(t *testing.T, _ []*BufferedFile, err error) {
				t.Helper()
				require.EqualError(t, err, "no files in chart archive")
			},
		},
		{
			name: "should ignore files with XGlobalHeader type",
			generate: func(w *tar.Writer) {
				// simulate the presence of a `pax_global_header` file like you would get when
				// processing a GitHub release archive.
				require.NoError(t, w.WriteHeader(&tar.Header{
					Typeflag: tar.TypeXGlobalHeader,
					Name:     "pax_global_header",
				}))

				// we need to have at least one file, otherwise we'll get the "no files in chart archive" error
				require.NoError(t, w.WriteHeader(&tar.Header{
					Typeflag: tar.TypeReg,
					Name:     "dir/empty",
				}))
			},
			check: func(t *testing.T, files []*BufferedFile, err error) {
				t.Helper()
				require.NoErrorf(t, err, `got unwanted error for tar file with pax_global_header content`)
				require.Lenf(t, files, 1, `expected to get one file but got [%v]`, files)
			},
		},
		{
			name:     "many empty files under the default limit load",
			generate: func(w *tar.Writer) { emptyFiles(t, w, 100) },
			check: func(t *testing.T, files []*BufferedFile, err error) {
				t.Helper()
				require.NoError(t, err)
				require.Len(t, files, 100)
			},
		},
		{
			name:         "tar entry count at the limit loads",
			limitEntries: 100,
			generate:     func(w *tar.Writer) { emptyFiles(t, w, 100) },
			check: func(t *testing.T, files []*BufferedFile, err error) {
				t.Helper()
				require.NoError(t, err)
				require.Len(t, files, 100)
			},
		},
		{
			name:         "tar entry count past the limit is rejected",
			limitEntries: 100,
			generate:     func(w *tar.Writer) { emptyFiles(t, w, 101) },
			check: func(t *testing.T, _ []*BufferedFile, err error) {
				t.Helper()
				require.EqualError(t, err, "chart contains more than 100 tar entries")
			},
		},
		{
			name:         "skipped directory entries count, at the limit",
			limitEntries: 100,
			generate:     func(w *tar.Writer) { dirsAndFile(t, w, 99) },
			check: func(t *testing.T, files []*BufferedFile, err error) {
				t.Helper()
				require.NoError(t, err)
				require.Len(t, files, 1)
			},
		},
		{
			name:         "skipped directory entries count, past the limit",
			limitEntries: 100,
			generate:     func(w *tar.Writer) { dirsAndFile(t, w, 100) },
			check: func(t *testing.T, _ []*BufferedFile, err error) {
				t.Helper()
				require.EqualError(t, err, "chart contains more than 100 tar entries")
			},
		},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			if tc.limitEntries != 0 {
				setMaxTarEntryCount(t, tc.limitEntries)
			}
			buf := &bytes.Buffer{}
			gzw := gzip.NewWriter(buf)
			tw := tar.NewWriter(gzw)

			tc.generate(tw)

			_ = tw.Close()
			_ = gzw.Close()

			files, err := LoadArchiveFiles(buf)
			tc.check(t, files, err)
		})
	}
}

func setMaxTarEntryCount(t *testing.T, n int) {
	t.Helper()
	old := MaxChartTarEntryCount
	MaxChartTarEntryCount = n
	t.Cleanup(func() { MaxChartTarEntryCount = old })
}
