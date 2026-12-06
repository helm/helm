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
	"strings"
	"testing"
	"time"
)

// tgz builds a gzipped tar archive from the given name->contents map.
func tgz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:    name,
			Mode:    0o600,
			Size:    int64(len(data)),
			ModTime: time.Unix(0, 0),
		}); err != nil {
			t.Fatalf("writing tar header for %s: %v", name, err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("writing tar body for %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("closing tar writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("closing gzip writer: %v", err)
	}
	return out.Bytes()
}

// nestedChart builds a chart archive nested `depth` levels deep. Each level
// optionally carries a data file of extraBytes to consume decompression budget.
func nestedChart(t *testing.T, depth, extraBytes int) []byte {
	t.Helper()
	var inner []byte
	for i := 0; i < depth; i++ {
		files := map[string][]byte{
			"c/Chart.yaml": []byte("apiVersion: v2\nname: c\nversion: 0.1.0\n"),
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
		"c/Chart.yaml": []byte("apiVersion: v2\nname: c\nversion: 0.1.0\n"),
	}
	for i := 0; i < n; i++ {
		leaf := tgz(t, map[string][]byte{
			"d/Chart.yaml": []byte(fmt.Sprintf("apiVersion: v2\nname: leaf%d\nversion: 0.1.0\n", i)),
			"d/data.txt":   bytes.Repeat([]byte("a"), extraBytes),
		})
		files[fmt.Sprintf("c/charts/sub%d.tgz", i)] = leaf
	}
	return tgz(t, files)
}

// A deeply nested chart must be rejected by the depth limit rather than
// recursing without bound.
func TestLoadArchive_DepthLimit(t *testing.T) {
	old := MaxChartDependencyDepth
	MaxChartDependencyDepth = 3
	t.Cleanup(func() { MaxChartDependencyDepth = old })

	_, err := LoadArchive(bytes.NewReader(nestedChart(t, 10, 0)))
	if err == nil {
		t.Fatal("expected an error for a chart nested past the depth limit")
	}
	if !strings.Contains(err.Error(), "depth exceeds") {
		t.Errorf("expected depth error, got: %v", err)
	}
}

// Nesting within the depth limit still loads correctly.
func TestLoadArchive_DepthWithinLimit(t *testing.T) {
	c, err := LoadArchive(bytes.NewReader(nestedChart(t, 3, 0)))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if c == nil {
		t.Fatal("expected a chart")
	}

	n := 1
	for cur := c; len(cur.Dependencies()) > 0; cur = cur.Dependencies()[0] {
		n++
	}
	if n != 3 {
		t.Errorf("expected 3 nested levels, got %d", n)
	}
}

// A wide fan-out (many sibling subcharts) must be bounded by the shared budget,
// even though each individual archive is under the per-archive limit.
func TestLoadArchive_WideBudget(t *testing.T) {
	old := MaxDecompressedChartSize
	MaxDecompressedChartSize = 1 << 20 // 1 MiB
	t.Cleanup(func() { MaxDecompressedChartSize = old })

	// 10 subcharts * ~300 KiB ~= 3 MiB decompressed > 1 MiB budget.
	_, err := LoadArchive(bytes.NewReader(wideChart(t, 10, 300*1024)))
	if err == nil {
		t.Fatal("expected an error for a wide chart exceeding the shared budget")
	}
	if !strings.Contains(err.Error(), "maximum decompressed size") {
		t.Errorf("expected budget error, got: %v", err)
	}
}

// Nested levels that each individually fit the limit must still be rejected once
// their cumulative decompressed size exceeds the shared budget. This is the core
// regression: budget must not reset per archive.
func TestLoadArchive_CrossLevelBudget(t *testing.T) {
	old := MaxDecompressedChartSize
	MaxDecompressedChartSize = 1 << 20 // 1 MiB
	t.Cleanup(func() { MaxDecompressedChartSize = old })

	// 10 levels * ~200 KiB ~= 2 MiB cumulative > 1 MiB budget; depth stays under
	// the (default) depth cap so this fails on budget, not depth.
	_, err := LoadArchive(bytes.NewReader(nestedChart(t, 10, 200*1024)))
	if err == nil {
		t.Fatal("expected an error once the cumulative budget is exceeded")
	}
	if !strings.Contains(err.Error(), "maximum decompressed size") {
		t.Errorf("expected budget error, got: %v", err)
	}
}

// A normal chart with a few small subcharts still loads.
func TestLoadArchive_HappyPathWithSubcharts(t *testing.T) {
	c, err := LoadArchive(bytes.NewReader(wideChart(t, 3, 1024)))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if got := len(c.Dependencies()); got != 3 {
		t.Errorf("expected 3 dependencies, got %d", got)
	}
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
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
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
	old := MaxDecompressedChartSize
	MaxDecompressedChartSize = 1 << 20 // 1 MiB
	t.Cleanup(func() { MaxDecompressedChartSize = old })

	// The directory (~600 KiB) and the subchart (~600 KiB) each fit the budget
	// alone; together they exceed it.
	_, err := LoadDir(writeDirChart(t, 600*1024, 600*1024))
	if err == nil {
		t.Fatal("expected an error once the directory and its subchart archive exceed the shared budget")
	}
	if !strings.Contains(err.Error(), "maximum decompressed size") {
		t.Errorf("expected budget error, got: %v", err)
	}
}

// The files of an unpacked chart directory are themselves charged against
// MaxDecompressedChartSize, even when each is under MaxDecompressedFileSize.
func TestLoadDir_DirectoryFilesChargedAgainstBudget(t *testing.T) {
	old := MaxDecompressedChartSize
	MaxDecompressedChartSize = 1 << 20 // 1 MiB
	t.Cleanup(func() { MaxDecompressedChartSize = old })

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Chart.yaml"), []byte("apiVersion: v2\nname: c\nversion: 0.1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("data%d.txt", i)), bytes.Repeat([]byte("a"), 400*1024), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	_, err := LoadDir(dir)
	if err == nil {
		t.Fatal("expected an error once the directory's files exceed the budget")
	}
	if !strings.Contains(err.Error(), "maximum decompressed size") {
		t.Errorf("expected budget error, got: %v", err)
	}
}

// A directory chart with a subchart archive that fits the shared budget still loads.
func TestLoadDir_HappyPathWithSubchartArchive(t *testing.T) {
	c, err := LoadDir(writeDirChart(t, 1024, 1024))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if n := len(c.Dependencies()); n != 1 {
		t.Errorf("expected 1 dependency, got %d", n)
	}
}

// entryArchive builds a gzipped tar archive holding a Chart.yaml, then dirs
// directory entries, then files zero-byte files.
func entryArchive(t *testing.T, dirs, files int) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	write := func(h *tar.Header, body []byte) {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatalf("writing tar header for %s: %v", h.Name, err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatalf("writing tar body for %s: %v", h.Name, err)
		}
	}
	chartYAML := []byte("apiVersion: v2\nname: c\nversion: 0.1.0\n")
	write(&tar.Header{Name: "c/Chart.yaml", Mode: 0o600, Size: int64(len(chartYAML))}, chartYAML)
	for i := 0; i < dirs; i++ {
		write(&tar.Header{Typeflag: tar.TypeDir, Name: fmt.Sprintf("c/sub%d/", i), Mode: 0o755}, nil)
	}
	for i := 0; i < files; i++ {
		write(&tar.Header{Typeflag: tar.TypeReg, Name: fmt.Sprintf("c/files/f%d", i), Mode: 0o600}, nil)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("closing tar writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("closing gzip writer: %v", err)
	}
	return out.Bytes()
}

func setTarEntryCount(t *testing.T, n int) {
	t.Helper()
	old := MaxChartTarEntryCount
	MaxChartTarEntryCount = n
	t.Cleanup(func() { MaxChartTarEntryCount = old })
}

// The tar entry count may reach the limit, and fails one entry past it.
// Directory entries are skipped but still count.
func TestLoadArchiveFiles_TarEntryCountLimit(t *testing.T) {
	for _, tc := range []struct {
		name        string
		limit       int // 0 keeps the default
		dirs, files int
		wantErr     bool
	}{
		{"many empty files under the default limit", 0, 0, 99, false},
		{"files at the limit", 100, 0, 99, false},
		{"files past the limit", 100, 0, 100, true},
		{"directories at the limit", 100, 99, 0, false},
		{"directories past the limit", 100, 100, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.limit != 0 {
				setTarEntryCount(t, tc.limit)
			}
			_, err := LoadArchiveFiles(bytes.NewReader(entryArchive(t, tc.dirs, tc.files)))
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("expected no error, got: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected an error past the tar entry limit")
			}
			if err.Error() != "chart contains more than 100 tar entries" {
				t.Errorf("expected tar entry error, got: %v", err)
			}
		})
	}
}

// The tar entry limit must accumulate across sibling subchart archives. Each
// archive here is under the limit on its own; a counter that reset per archive
// would let this chart load.
func TestLoadArchive_TarEntryCountAcrossSubcharts(t *testing.T) {
	setTarEntryCount(t, 100)

	files := map[string][]byte{
		"c/Chart.yaml": []byte("apiVersion: v2\nname: c\nversion: 0.1.0\n"),
	}
	for i := 0; i < 2; i++ {
		sub := map[string][]byte{
			"d/Chart.yaml": []byte(fmt.Sprintf("apiVersion: v2\nname: leaf%d\nversion: 0.1.0\n", i)),
		}
		for j := 0; j < 59; j++ {
			sub[fmt.Sprintf("d/files/f%d", j)] = nil
		}
		files[fmt.Sprintf("c/charts/sub%d.tgz", i)] = tgz(t, sub)
	}

	_, err := LoadArchive(bytes.NewReader(tgz(t, files)))
	if err == nil {
		t.Fatal("expected the combined tar entry count to exceed the limit")
	}
	if !strings.Contains(err.Error(), "more than 100 tar entries") {
		t.Errorf("expected tar entry error, got: %v", err)
	}
}
