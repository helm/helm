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

package loader

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/chart/loader/archive"
)

// tgz builds a gzipped tar archive from the given name->contents map.
func tgz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name:    name,
			Mode:    0o600,
			Size:    int64(len(data)),
			ModTime: time.Unix(0, 0),
		}))
		_, err := tw.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return out.Bytes()
}

// nestedChart builds a chart archive nested `depth` levels deep. Each level
// optionally carries a data file of extraBytes to consume decompression budget.
func nestedChart(t *testing.T, depth, extraBytes int) []byte {
	t.Helper()
	var inner []byte
	for range depth {
		files := map[string][]byte{
			"c/Chart.yaml": []byte("apiVersion: v3\nname: c\nversion: 0.1.0\n"),
		}
		if extraBytes > 0 {
			files["c/data.txt"] = bytes.Repeat([]byte("a"), extraBytes)
		}
		if inner != nil {
			files["c/charts/sub.tgz"] = inner
		}
		inner = tgz(t, files)
	}
	return inner
}

// wideChart builds a chart with `n` sibling subchart archives, each carrying a
// data file of extraBytes.
func wideChart(t *testing.T, n, extraBytes int) []byte {
	t.Helper()
	files := map[string][]byte{
		"c/Chart.yaml": []byte("apiVersion: v3\nname: c\nversion: 0.1.0\n"),
	}
	for i := range n {
		leaf := tgz(t, map[string][]byte{
			"d/Chart.yaml": fmt.Appendf(nil, "apiVersion: v3\nname: leaf%d\nversion: 0.1.0\n", i),
			"d/data.txt":   bytes.Repeat([]byte("a"), extraBytes),
		})
		files[fmt.Sprintf("c/charts/sub%d.tgz", i)] = leaf
	}
	return tgz(t, files)
}

// A deeply nested chart must be rejected by the depth limit rather than
// recursing without bound.
func TestLoadArchive_DepthLimit(t *testing.T) {
	old := archive.MaxChartDependencyDepth
	archive.MaxChartDependencyDepth = 3
	t.Cleanup(func() { archive.MaxChartDependencyDepth = old })

	_, err := LoadArchive(bytes.NewReader(nestedChart(t, 10, 0)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "depth exceeds")
}

// Nesting within the depth limit still loads correctly.
func TestLoadArchive_DepthWithinLimit(t *testing.T) {
	c, err := LoadArchive(bytes.NewReader(nestedChart(t, 3, 0)))
	require.NoError(t, err)
	require.NotNil(t, c)

	n := 1
	for cur := c; len(cur.Dependencies()) > 0; cur = cur.Dependencies()[0] {
		n++
	}
	assert.Equal(t, 3, n)
}

// A wide fan-out (many sibling subcharts) must be bounded by the shared budget,
// even though each individual archive is under the per-archive limit.
func TestLoadArchive_WideBudget(t *testing.T) {
	old := archive.MaxDecompressedChartSize
	archive.MaxDecompressedChartSize = 1 << 20 // 1 MiB
	t.Cleanup(func() { archive.MaxDecompressedChartSize = old })

	// 10 subcharts * ~300 KiB ≈ 3 MiB decompressed > 1 MiB budget.
	_, err := LoadArchive(bytes.NewReader(wideChart(t, 10, 300*1024)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "maximum decompressed size")
}

// Nested levels that each individually fit the limit must still be rejected once
// their cumulative decompressed size exceeds the shared budget. This is the core
// regression: budget must not reset per archive.
func TestLoadArchive_CrossLevelBudget(t *testing.T) {
	old := archive.MaxDecompressedChartSize
	archive.MaxDecompressedChartSize = 1 << 20 // 1 MiB
	t.Cleanup(func() { archive.MaxDecompressedChartSize = old })

	// 10 levels * ~200 KiB ≈ 2 MiB cumulative > 1 MiB budget; depth stays under
	// the (default) depth cap so this fails on budget, not depth.
	_, err := LoadArchive(bytes.NewReader(nestedChart(t, 10, 200*1024)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "maximum decompressed size")
}

// A normal chart with a few small subcharts still loads.
func TestLoadArchive_HappyPathWithSubcharts(t *testing.T) {
	c, err := LoadArchive(bytes.NewReader(wideChart(t, 3, 1024)))
	require.NoError(t, err)
	assert.Len(t, c.Dependencies(), 3)
}

// writeDirChart writes an unpacked chart to a temporary directory: a Chart.yaml,
// a data file of dataBytes, and a single subchart archive under charts/ whose
// decompressed payload is subBytes.
func writeDirChart(t *testing.T, dataBytes, subBytes int) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		p := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, data, 0o644))
	}
	write("Chart.yaml", []byte("apiVersion: v2\nname: c\nversion: 0.1.0\n"))
	write("data.txt", bytes.Repeat([]byte("a"), dataBytes))
	write("charts/sub.tgz", tgz(t, map[string][]byte{
		"d/Chart.yaml": []byte("apiVersion: v2\nname: d\nversion: 0.1.0\n"),
		"d/data.txt":   bytes.Repeat([]byte("a"), subBytes),
	}))
	return dir
}

// The budget LoadDir charges for files read from disk must carry over to the
// subchart archives it then decompresses, rather than a fresh budget starting
// at the charts/ boundary.
func TestLoadDir_SharedBudgetWithSubchartArchives(t *testing.T) {
	old := archive.MaxDecompressedChartSize
	archive.MaxDecompressedChartSize = 1 << 20 // 1 MiB
	t.Cleanup(func() { archive.MaxDecompressedChartSize = old })

	// The directory (~600 KiB) and the subchart (~600 KiB) each fit the budget
	// alone; together they exceed it.
	_, err := LoadDir(writeDirChart(t, 600*1024, 600*1024))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "maximum decompressed size")
}

// A directory chart with a subchart archive that fits the shared budget still loads.
func TestLoadDir_HappyPathWithSubchartArchive(t *testing.T) {
	c, err := LoadDir(writeDirChart(t, 1024, 1024))
	require.NoError(t, err)
	assert.Len(t, c.Dependencies(), 1)
}

// The tar entry limit must accumulate across sibling subchart archives. Each
// archive here is under the limit on its own; a counter that reset per archive
// would let this chart load.
func TestLoadArchive_TarEntryCountAcrossSubcharts(t *testing.T) {
	old := archive.MaxChartTarEntryCount
	archive.MaxChartTarEntryCount = 100
	t.Cleanup(func() { archive.MaxChartTarEntryCount = old })

	files := map[string][]byte{
		"c/Chart.yaml": []byte("apiVersion: v3\nname: c\nversion: 0.1.0\n"),
	}
	for i := range 2 {
		sub := map[string][]byte{
			"d/Chart.yaml": fmt.Appendf(nil, "apiVersion: v3\nname: leaf%d\nversion: 0.1.0\n", i),
		}
		for j := range 59 {
			sub[fmt.Sprintf("d/files/f%d", j)] = nil
		}
		files[fmt.Sprintf("c/charts/sub%d.tgz", i)] = tgz(t, sub)
	}

	_, err := LoadArchive(bytes.NewReader(tgz(t, files)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "more than 100 tar entries")
}
