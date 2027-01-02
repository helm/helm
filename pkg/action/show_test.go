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

package action

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/registry"
)

func TestShow(t *testing.T) {
	config := actionConfigFixture(t)
	client := NewShow(ShowAll, config)
	modTime := time.Now()
	client.chart = &chart.Chart{
		Metadata: &chart.Metadata{Name: "alpine"},
		Files: []*common.File{
			{Name: "README.md", ModTime: modTime, Data: []byte("README\n")},
			{Name: "crds/ignoreme.txt", ModTime: modTime, Data: []byte("error")},
			{Name: "crds/foo.yaml", ModTime: modTime, Data: []byte("---\nfoo\n")},
			{Name: "crds/bar.json", ModTime: modTime, Data: []byte("---\nbar\n")},
			{Name: "crds/baz.yaml", ModTime: modTime, Data: []byte("baz\n")},
		},
		Raw: []*common.File{
			{Name: "values.yaml", ModTime: modTime, Data: []byte("VALUES\n")},
		},
		Values: map[string]any{},
	}

	output, err := client.Run("")
	require.NoError(t, err)

	expect := `name: alpine

---
VALUES

---
README

---
foo

---
bar

---
baz

`
	assert.Equal(t, expect, output, "Expected\n%q\nGot\n%q\n", expect, output)
}

func TestShowNoValues(t *testing.T) {
	config := actionConfigFixture(t)
	client := NewShow(ShowAll, config)
	client.chart = new(chart.Chart)

	// Regression tests for missing values. See issue #1024.
	client.OutputFormat = ShowValues
	output, err := client.Run("")
	require.NoError(t, err)

	assert.Empty(t, output, "expected empty values buffer, got %s", output)
}

func TestShowValuesByJsonPathFormat(t *testing.T) {
	config := actionConfigFixture(t)
	client := NewShow(ShowValues, config)
	client.JSONPathTemplate = "{$.nestedKey.simpleKey}"
	client.chart = buildChart(withSampleValues())
	output, err := client.Run("")
	require.NoError(t, err)
	expect := "simpleValue"
	assert.Equal(t, expect, output, "Expected\n%q\nGot\n%q\n", expect, output)
}

func TestShowValuesByJsonPathEvalError(t *testing.T) {
	values := map[string]any{
		"items": []any{"first"},
		"empty": "",
	}

	tests := []struct {
		name     string
		template string
		want     string
		wantErr  string
	}{
		{
			name:     "existing index",
			template: "{.items[0]}",
			want:     "first",
		},
		{
			name:     "empty value",
			template: "{.empty}",
			want:     "",
		},
		{
			name:     "missing key stays empty",
			template: "{.missing}",
			want:     "",
		},
		{
			name:     "out of bounds index fails",
			template: "{.items[1]}",
			wantErr:  "error executing jsonpath {.items[1]}:",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := actionConfigFixture(t)
			client := NewShow(ShowValues, config)
			client.JSONPathTemplate = tt.template
			client.chart = buildChart(withValues(values))

			output, err := client.Run("")
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Contains(t, err.Error(), "array index out of bounds")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, output)
		})
	}
}

func TestShowCRDs(t *testing.T) {
	config := actionConfigFixture(t)
	client := NewShow(ShowCRDs, config)
	modTime := time.Now()
	client.chart = &chart.Chart{
		Metadata: &chart.Metadata{Name: "alpine"},
		Files: []*common.File{
			{Name: "crds/ignoreme.txt", ModTime: modTime, Data: []byte("error")},
			{Name: "crds/foo.yaml", ModTime: modTime, Data: []byte("---\nfoo\n")},
			{Name: "crds/bar.json", ModTime: modTime, Data: []byte("---\nbar\n")},
			{Name: "crds/baz.yaml", ModTime: modTime, Data: []byte("baz\n")},
		},
	}

	output, err := client.Run("")
	require.NoError(t, err)

	expect := `---
foo

---
bar

---
baz

`
	assert.Equal(t, expect, output, "Expected\n%q\nGot\n%q\n", expect, output)
}

func TestShowNoReadme(t *testing.T) {
	config := actionConfigFixture(t)
	client := NewShow(ShowAll, config)
	modTime := time.Now()
	client.chart = &chart.Chart{
		Metadata: &chart.Metadata{Name: "alpine"},
		Files: []*common.File{
			{Name: "crds/ignoreme.txt", ModTime: modTime, Data: []byte("error")},
			{Name: "crds/foo.yaml", ModTime: modTime, Data: []byte("---\nfoo\n")},
			{Name: "crds/bar.json", ModTime: modTime, Data: []byte("---\nbar\n")},
		},
	}

	output, err := client.Run("")
	require.NoError(t, err)

	expect := `name: alpine

---
foo

---
bar

`
	assert.Equal(t, expect, output, "Expected\n%q\nGot\n%q\n", expect, output)
}

func TestShowSetRegistryClient(t *testing.T) {
	config := actionConfigFixture(t)
	client := NewShow(ShowAll, config)

	registryClient := &registry.Client{}
	client.SetRegistryClient(registryClient)
	assert.Equal(t, registryClient, client.registryClient)
}
