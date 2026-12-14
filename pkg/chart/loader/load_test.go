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
	"io"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	c3 "helm.sh/helm/v4/internal/chart/v3"
	"helm.sh/helm/v4/pkg/chart"
	c2 "helm.sh/helm/v4/pkg/chart/v2"
)

// createChartArchive is a helper function to create a gzipped tar archive in memory
func createChartArchive(t *testing.T, chartName, apiVersion string, extraFiles map[string][]byte, createChartYaml bool) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)

	files := make(map[string][]byte)
	maps.Copy(files, extraFiles)

	if createChartYaml {
		chartYAMLContent := fmt.Sprintf(`apiVersion: %s
name: %s
version: 0.1.0
description: A test chart
`, apiVersion, chartName)
		files["Chart.yaml"] = []byte(chartYAMLContent)
	}

	for name, data := range files {
		header := &tar.Header{
			Name:    filepath.Join(chartName, name),
			Mode:    0o644,
			Size:    int64(len(data)),
			ModTime: time.Now(),
		}
		require.NoErrorf(t, tw.WriteHeader(header), "Failed to write tar header for %s", name)
		_, err := tw.Write(data)
		require.NoErrorf(t, err, "Failed to write tar data for %s", name)
	}

	require.NoErrorf(t, tw.Close(), "Failed to close tar writer")
	require.NoErrorf(t, gw.Close(), "Failed to close gzip writer")
	return &buf
}

func TestLoadDuplicateValues(t *testing.T) {
	for _, version := range []string{c2.APIVersionV1, c2.APIVersionV2, c3.APIVersionV3} {
		for _, subchart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/subchart=%t", version, subchart), func(t *testing.T) {
				files := map[string][]byte{
					"Chart.yaml": fmt.Appendf(nil, "apiVersion: %s\nname: parent\nversion: 0.1.0\n", version),
				}
				prefix := ""
				if subchart {
					prefix = "charts/child/"
					files[prefix+"Chart.yaml"] = fmt.Appendf(nil, "apiVersion: %s\nname: child\nversion: 0.1.0\n", version)
				}
				files[prefix+"values.yaml"] = []byte("replicas: 1\nreplicas: 3\n")
				for _, source := range []string{"directory", "archive"} {
					t.Run(source, func(t *testing.T) {
						var loaded chart.Charter
						var err error
						if source == "directory" {
							dir := t.TempDir()
							for name, data := range files {
								path := filepath.Join(dir, name)
								require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
								require.NoError(t, os.WriteFile(path, data, 0o644))
							}
							loaded, err = Load(dir)
						} else {
							loaded, err = LoadArchive(createChartArchive(t, "parent", version, files, false))
						}
						if version == c3.APIVersionV3 {
							require.ErrorContains(t, err, "cannot load values.yaml")
							assert.ErrorContains(t, err, "already defined")
							return
						}
						require.NoError(t, err)
						accessor, err := chart.NewAccessor(loaded)
						require.NoError(t, err)
						if subchart {
							deps := accessor.Dependencies()
							require.Len(t, deps, 1)
							accessor, err = chart.NewAccessor(deps[0])
							require.NoError(t, err)
						}
						assert.Equal(t, map[string]any{"replicas": float64(3)}, accessor.Values())
					})
				}
			})
		}
	}
}

func TestLoadArchive(t *testing.T) {
	testCases := []struct {
		name            string
		chartName       string
		apiVersion      string
		extraFiles      map[string][]byte
		inputReader     io.Reader
		expectedChart   chart.Charter
		expectedError   string
		createChartYaml bool
	}{
		{
			name:       "valid v2 chart archive",
			chartName:  "mychart-v2",
			apiVersion: c2.APIVersionV2,
			extraFiles: map[string][]byte{"templates/config.yaml": []byte("key: value")},
			expectedChart: &c2.Chart{
				Metadata: &c2.Metadata{APIVersion: c2.APIVersionV2, Name: "mychart-v2", Version: "0.1.0", Description: "A test chart"},
			},
			createChartYaml: true,
		},
		{
			name:       "valid v3 chart archive",
			chartName:  "mychart-v3",
			apiVersion: c3.APIVersionV3,
			extraFiles: map[string][]byte{"templates/config.yaml": []byte("key: value")},
			expectedChart: &c3.Chart{
				Metadata: &c3.Metadata{APIVersion: c3.APIVersionV3, Name: "mychart-v3", Version: "0.1.0", Description: "A test chart"},
			},
			createChartYaml: true,
		},
		{
			name:          "invalid gzip header",
			inputReader:   bytes.NewBufferString("not a gzip file"),
			expectedError: "stream does not appear to be a valid chart file (details: gzip: invalid header)",
		},
		{
			name:            "archive without Chart.yaml",
			chartName:       "no-chart-yaml",
			apiVersion:      c2.APIVersionV2, // This will be ignored as Chart.yaml is missing
			extraFiles:      map[string][]byte{"values.yaml": []byte("foo: bar")},
			expectedError:   "unable to detect chart version, no Chart.yaml found",
			createChartYaml: false,
		},
		{
			name:            "archive with malformed Chart.yaml",
			chartName:       "malformed-chart-yaml",
			apiVersion:      c2.APIVersionV2,
			extraFiles:      map[string][]byte{"Chart.yaml": []byte("apiVersion: v2\nname: mychart\nversion: 0.1.0\ndescription: A test chart\ninvalid: :")},
			expectedError:   "cannot load Chart.yaml: error converting YAML to JSON: yaml: line 5: mapping values are not allowed in this context",
			createChartYaml: false,
		},
		{
			name:            "unsupported API version",
			chartName:       "unsupported-api",
			apiVersion:      "v99",
			expectedError:   "unsupported chart version",
			createChartYaml: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var reader io.Reader
			if tc.inputReader != nil {
				reader = tc.inputReader
			} else {
				reader = createChartArchive(t, tc.chartName, tc.apiVersion, tc.extraFiles, tc.createChartYaml)
			}

			loadedChart, err := LoadArchive(reader)

			if tc.expectedError != "" {
				require.Errorf(t, err, "Expected error containing %q, but got no error", tc.expectedError)
				assert.ErrorContains(t, err, tc.expectedError)
			} else {
				require.NoError(t, err)

				lac, err := chart.NewAccessor(loadedChart)
				require.NoError(t, err)

				eac, err := chart.NewAccessor(tc.expectedChart)
				require.NoError(t, err)
				assert.Equalf(t, lac.Name(), eac.Name(), "Expected chart name %q, got %q", eac.Name(), lac.Name())

				var loadedAPIVersion string
				switch lc := loadedChart.(type) {
				case *c2.Chart:
					loadedAPIVersion = lc.Metadata.APIVersion
				case *c3.Chart:
					loadedAPIVersion = lc.Metadata.APIVersion
				}
				assert.Equalf(t, loadedAPIVersion, tc.apiVersion, "Expected API version %q, got %q", tc.apiVersion, loadedAPIVersion)
			}
		})
	}
}
