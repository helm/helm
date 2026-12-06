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

// nestedChart builds a chart archive nested `depth` levels deep, each level
// carrying a data file of extraBytes to consume decompression budget.
func nestedChart(t *testing.T, depth, extraBytes int, apiVersion string) []byte {
	t.Helper()
	var inner []byte
	for range depth {
		files := map[string][]byte{
			"c/Chart.yaml": []byte("apiVersion: " + apiVersion + "\nname: c\nversion: 0.1.0\n"),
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

// LoadArchive is the SDK entry point (used by consumers such as Flux). It
// extracts the outer archive itself and then hands the files to the
// version-specific loader, so it must pass its decompression budget along.
//
// The sizes here are chosen to discriminate one shared budget from two: the
// outer archive and the single subchart are each individually under the limit,
// but together they exceed it. If the budget resets when the files are handed
// to the versioned loader, this chart loads successfully and the cumulative
// cap is silently doubled.
func TestLoadArchive_BudgetSharedWithVersionedLoader(t *testing.T) {
	old := archive.MaxDecompressedChartSize
	archive.MaxDecompressedChartSize = 1 << 20 // 1 MiB
	t.Cleanup(func() { archive.MaxDecompressedChartSize = old })

	for _, apiVersion := range []string{"v2", "v3"} {
		t.Run(apiVersion, func(t *testing.T) {
			chartYAML := []byte("apiVersion: " + apiVersion + "\nname: c\nversion: 0.1.0\n")

			// 600 KiB inside the subchart, 600 KiB in the outer chart: each is
			// under the 1 MiB cap on its own, 1.2 MiB together.
			sub := tgz(t, map[string][]byte{
				"d/Chart.yaml": chartYAML,
				"d/data.txt":   bytes.Repeat([]byte("a"), 600*1024),
			})
			outer := tgz(t, map[string][]byte{
				"c/Chart.yaml":     chartYAML,
				"c/data.txt":       bytes.Repeat([]byte("a"), 600*1024),
				"c/charts/sub.tgz": sub,
			})

			_, err := LoadArchive(bytes.NewReader(outer))
			require.Error(t, err, "combined size exceeds the cap; budget must be shared")
			assert.Contains(t, err.Error(), "maximum decompressed size")
		})
	}
}

// The depth limit must also apply through the SDK entry point.
func TestLoadArchive_DepthLimitViaSDKEntryPoint(t *testing.T) {
	old := archive.MaxChartDependencyDepth
	archive.MaxChartDependencyDepth = 3
	t.Cleanup(func() { archive.MaxChartDependencyDepth = old })

	_, err := LoadArchive(bytes.NewReader(nestedChart(t, 10, 0, "v2")))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "depth exceeds")
}

// A normal shallow chart still loads through the SDK entry point.
func TestLoadArchive_HappyPath(t *testing.T) {
	c, err := LoadArchive(bytes.NewReader(nestedChart(t, 2, 1024, "v2")))
	require.NoError(t, err)
	require.NotNil(t, c)
}

// The tar entry limit must also be shared between LoadArchive's own pass over
// the outer archive and the versioned loader's pass over the subchart. Each is
// under the limit on its own (61 and 60 entries); together they exceed it.
func TestLoadArchive_TarEntryCountSharedWithVersionedLoader(t *testing.T) {
	old := archive.MaxChartTarEntryCount
	archive.MaxChartTarEntryCount = 100
	t.Cleanup(func() { archive.MaxChartTarEntryCount = old })

	for _, apiVersion := range []string{"v2", "v3"} {
		t.Run(apiVersion, func(t *testing.T) {
			chartYAML := []byte("apiVersion: " + apiVersion + "\nname: c\nversion: 0.1.0\n")

			sub := map[string][]byte{"d/Chart.yaml": chartYAML}
			outer := map[string][]byte{"c/Chart.yaml": chartYAML}
			for i := range 59 {
				sub[fmt.Sprintf("d/files/f%d", i)] = nil
				outer[fmt.Sprintf("c/files/f%d", i)] = nil
			}
			outer["c/charts/sub.tgz"] = tgz(t, sub)

			_, err := LoadArchive(bytes.NewReader(tgz(t, outer)))
			require.Error(t, err, "combined entry count exceeds the cap; count must be shared")
			assert.Contains(t, err.Error(), "more than 100 tar entries")
		})
	}
}
