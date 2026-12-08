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

package util

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
)

func TestValidateAgainstSingleSchema(t *testing.T) {
	values, err := common.ReadValuesFile("./testdata/test-values.yaml")
	require.NoError(t, err, "Error reading YAML file")

	schema, err := os.ReadFile("./testdata/test-values.schema.json")
	require.NoError(t, err, "Error reading YAML file")
	assert.NoErrorf(t, ValidateAgainstSingleSchema(values, schema), "Error validating Values against Schema")
}

func TestValidateAgainstInvalidSingleSchema(t *testing.T) {
	values, err := common.ReadValuesFile("./testdata/test-values.yaml")
	require.NoError(t, err, "Error reading YAML file")

	schema, err := os.ReadFile("./testdata/test-values-invalid.schema.json")
	require.NoError(t, err, "Error reading YAML file")

	expectedErrString := `"file:///values.schema.json#" is not valid against metaschema: jsonschema validation failed with 'https://json-schema.org/draft/2020-12/schema#'
- at '': got number, want boolean or object`
	assert.EqualError(t, ValidateAgainstSingleSchema(values, schema), expectedErrString)
}

func TestValidateAgainstSingleSchemaNegative(t *testing.T) {
	values, err := common.ReadValuesFile("./testdata/test-values-negative.yaml")
	require.NoError(t, err, "Error reading YAML file")

	schema, err := os.ReadFile("./testdata/test-values.schema.json")
	require.NoError(t, err, "Error reading JSON file")

	expectedErrString := `- at '': missing property 'employmentInfo'
- at '/age': minimum: got -5, want 0
`
	assert.EqualError(t, ValidateAgainstSingleSchema(values, schema), expectedErrString)
}

const subchartSchema = `{
  "$schema": "http://json-schema.org/draft-07/schema#",
  "title": "Values",
  "type": "object",
  "properties": {
    "age": {
      "description": "Age",
      "minimum": 0,
      "type": "integer"
    }
  },
  "required": [
    "age"
  ]
}
`

const subchartSchema2020 = `{
	"$schema": "https://json-schema.org/draft/2020-12/schema",
	"title": "Values",
	"type": "object",
	"properties": {
		"data": {
			"type": "array",
			"contains": { "type": "string" },
			"unevaluatedItems": { "type": "number" }
		}
	},
	"required": ["data"]
}
`

func TestValidateAgainstSchema(t *testing.T) {
	subchartJSON := []byte(subchartSchema)
	subchart := &chart.Chart{
		Metadata: &chart.Metadata{
			Name: "subchart",
		},
		Schema: subchartJSON,
	}
	chrt := &chart.Chart{
		Metadata: &chart.Metadata{
			Name: "chrt",
		},
	}
	chrt.AddDependency(subchart)

	vals := map[string]any{
		"name": "John",
		"subchart": map[string]any{
			"age": 25,
		},
	}

	assert.NoErrorf(t, ValidateAgainstSchema(chrt, vals), "Error validating Values against Schema")
}

func TestValidateAgainstSchemaNegative(t *testing.T) {
	subchartJSON := []byte(subchartSchema)
	subchart := &chart.Chart{
		Metadata: &chart.Metadata{
			Name: "subchart",
		},
		Schema: subchartJSON,
	}
	chrt := &chart.Chart{
		Metadata: &chart.Metadata{
			Name: "chrt",
		},
	}
	chrt.AddDependency(subchart)

	vals := map[string]any{
		"name":     "John",
		"subchart": map[string]any{},
	}

	expectedErrString := `subchart:
- at '': missing property 'age'
`
	assert.EqualError(t, ValidateAgainstSchema(chrt, vals), expectedErrString)
}

func TestValidateAgainstSchema2020(t *testing.T) {
	subchartJSON := []byte(subchartSchema2020)
	subchart := &chart.Chart{
		Metadata: &chart.Metadata{
			Name: "subchart",
		},
		Schema: subchartJSON,
	}
	chrt := &chart.Chart{
		Metadata: &chart.Metadata{
			Name: "chrt",
		},
	}
	chrt.AddDependency(subchart)

	vals := map[string]any{
		"name": "John",
		"subchart": map[string]any{
			"data": []any{"hello", 12},
		},
	}

	assert.NoErrorf(t, ValidateAgainstSchema(chrt, vals), "Error validating Values against Schema")
}

func TestValidateAgainstSchema2020Negative(t *testing.T) {
	subchartJSON := []byte(subchartSchema2020)
	subchart := &chart.Chart{
		Metadata: &chart.Metadata{
			Name: "subchart",
		},
		Schema: subchartJSON,
	}
	chrt := &chart.Chart{
		Metadata: &chart.Metadata{
			Name: "chrt",
		},
	}
	chrt.AddDependency(subchart)

	vals := map[string]any{
		"name": "John",
		"subchart": map[string]any{
			"data": []any{12},
		},
	}

	expectedErrString := `subchart:
- at '/data': no items match contains schema
  - at '/data/0': got number, want string
`
	assert.EqualError(t, ValidateAgainstSchema(chrt, vals), expectedErrString)
}

func TestHTTPURLLoader_Load(t *testing.T) {
	// Test successful JSON schema loading
	t.Run("successful load", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"type": "object", "properties": {"name": {"type": "string"}}}`))
		}))
		defer server.Close()

		loader := &HTTPURLLoader{}
		result, err := loader.Load(server.URL)
		require.NoError(t, err, "Expected no error, got")
		require.NotNil(t, result, "Expected result to be non-nil")
	})

	t.Run("HTTP error status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()

		loader := &HTTPURLLoader{}
		_, err := loader.Load(server.URL)
		require.Error(t, err, "Expected error for HTTP 404")
		assert.ErrorContains(t, err, "404", "Expected error message to contain '404'")
	})
}

// A remote http/https $ref must not be fetched: it fails closed and the remote
// server is never contacted (guards against SSRF and remote-fetch DoS).
func TestValidateAgainstSingleSchema_RemoteRefDenied(t *testing.T) {
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"type": "object"}`))
	}))
	defer server.Close()

	schema := fmt.Appendf(nil,
		`{"$schema":"https://json-schema.org/draft-07/schema#","$ref":"%s/evil.json"}`,
		server.URL,
	)

	err := ValidateAgainstSingleSchema(common.Values{"any": "value"}, schema)
	require.Error(t, err, "expected remote $ref resolution to be denied")
	require.ErrorContains(t, err, "external schema $ref resolution is not supported")
	assert.Equal(t, 0, hits, "remote server must not be contacted")
}

// A file:// $ref must not be resolved: it fails closed without reading local files
// (guards against arbitrary local file reads). The target need not exist, proving
// the denial happens before any read.
func TestValidateAgainstSingleSchema_FileRefDenied(t *testing.T) {
	schema := []byte(`{"$schema":"https://json-schema.org/draft-07/schema#","$ref":"file:///etc/hostname"}`)

	err := ValidateAgainstSingleSchema(common.Values{"any": "value"}, schema)
	require.Error(t, err, "expected file $ref resolution to be denied")
	require.ErrorContains(t, err, "external schema $ref resolution is not supported")
}

// Test that an unresolved URN $ref is soft-ignored and validation succeeds.
// it mimics the behavior of Helm 3.18.4
func TestValidateAgainstSingleSchema_UnresolvedURN_Ignored(t *testing.T) {
	schema := []byte(`{
        "$schema": "https://json-schema.org/draft-07/schema#",
        "$ref": "urn:example:helm:schemas:v1:helm-schema-validation-conditions:v1/helmSchemaValidation-true"
    }`)
	vals := map[string]any{"any": "value"}
	require.NoErrorf(t, ValidateAgainstSingleSchema(vals, schema), "expected no error when URN unresolved is ignored, got")
}

// Non-regression tests for https://github.com/helm/helm/issues/31202
// Ensure ValidateAgainstSchema does not panic when:
// - subchart key is missing
// - subchart value is nil
// - subchart value has an invalid type

func TestValidateAgainstSchema_MissingSubchartValues_NoPanic(t *testing.T) {
	subchartJSON := []byte(subchartSchema)
	subchart := &chart.Chart{
		Metadata: &chart.Metadata{Name: "subchart"},
		Schema:   subchartJSON,
	}
	chrt := &chart.Chart{
		Metadata: &chart.Metadata{Name: "chrt"},
	}
	chrt.AddDependency(subchart)

	// No "subchart" key present in values
	vals := map[string]any{
		"name": "John",
	}

	defer func() {
		require.Nilf(t, recover(), "ValidateAgainstSchema panicked (missing subchart values)")
	}()

	require.NoErrorf(t, ValidateAgainstSchema(chrt, vals), "expected no error when subchart values are missing, got")
}

func TestValidateAgainstSchema_SubchartNil_NoPanic(t *testing.T) {
	subchartJSON := []byte(subchartSchema)
	subchart := &chart.Chart{
		Metadata: &chart.Metadata{Name: "subchart"},
		Schema:   subchartJSON,
	}
	chrt := &chart.Chart{
		Metadata: &chart.Metadata{Name: "chrt"},
	}
	chrt.AddDependency(subchart)

	// "subchart" key present but nil
	vals := map[string]any{
		"name":     "John",
		"subchart": nil,
	}

	defer func() {
		require.Nilf(t, recover(), "ValidateAgainstSchema panicked (nil subchart values)")
	}()

	require.NoErrorf(t, ValidateAgainstSchema(chrt, vals), "expected no error when subchart values are nil, got")
}

func TestValidateAgainstSchema_InvalidSubchartValuesType_NoPanic(t *testing.T) {
	subchartJSON := []byte(subchartSchema)
	subchart := &chart.Chart{
		Metadata: &chart.Metadata{Name: "subchart"},
		Schema:   subchartJSON,
	}
	chrt := &chart.Chart{
		Metadata: &chart.Metadata{Name: "chrt"},
	}
	chrt.AddDependency(subchart)

	// "subchart" is the wrong type (string instead of map)
	vals := map[string]any{
		"name":     "John",
		"subchart": "oops",
	}

	defer func() {
		require.Nilf(t, recover(), "ValidateAgainstSchema panicked (invalid subchart values type)")
	}()

	// We expect a non-nil error (invalid type), but crucially no panic.
	require.Error(t, ValidateAgainstSchema(chrt, vals), "expected an error when subchart values have invalid type, got nil")
}

// A values schema can reference the values schema shipped in a dependency chart.
// The dependency schema is served from memory: no file is read and no request is
// issued. See https://github.com/helm/helm/issues/33025

const dependencySchemaRef = `{
  "$schema": "https://json-schema.org/draft-07/schema#",
  "title": "Dependency values",
  "type": "object",
  "definitions": {
    "port": {
      "type": "integer",
      "minimum": 1,
      "maximum": 65535
    }
  },
  "properties": {
    "port": { "$ref": "#/definitions/port" }
  },
  "required": ["port"]
}`

func newChartWithSchema(name string, schema []byte) *chart.Chart {
	return &chart.Chart{
		Metadata: &chart.Metadata{Name: name, Version: "1.0.0"},
		Schema:   schema,
	}
}

func TestValidateAgainstSchema_DependencySchemaRef(t *testing.T) {
	tests := []struct {
		name    string
		schema  string
		vals    map[string]any
		wantErr string
	}{
		{
			name:   "whole dependency schema",
			schema: `{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"shared":{"$ref":"charts/dep/values.schema.json"}}}`,
			vals:   map[string]any{"shared": map[string]any{"port": 8080}},
		},
		{
			name:    "whole dependency schema violated",
			schema:  `{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"shared":{"$ref":"charts/dep/values.schema.json"}}}`,
			vals:    map[string]any{"shared": map[string]any{"port": 0}},
			wantErr: "at '/shared/port': minimum: got 0, want 1",
		},
		{
			name:   "definition of dependency schema",
			schema: `{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"port":{"$ref":"charts/dep/values.schema.json#/definitions/port"}}}`,
			vals:   map[string]any{"port": 8080},
		},
		{
			name:    "definition of dependency schema violated",
			schema:  `{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"port":{"$ref":"charts/dep/values.schema.json#/definitions/port"}}}`,
			vals:    map[string]any{"port": "8080"},
			wantErr: "at '/port': got string, want integer",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chrt := newChartWithSchema("chrt", []byte(tt.schema))
			chrt.AddDependency(newChartWithSchema("dep", []byte(dependencySchemaRef)))

			err := ValidateAgainstSchema(chrt, tt.vals)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestValidateAgainstSchema_DependencySchemaRefAliased(t *testing.T) {
	// Once dependencies are processed, the name of an aliased dependency is replaced
	// by its alias in memory, while the dependency stays unpacked under its declared
	// name. helm lint does not process dependencies. Both spellings resolve either
	// way.
	tests := []struct {
		name         string
		dependencies []*chart.Dependency
		inMemory     []string
		refs         []string
	}{
		{
			name:         "dependencies processed",
			dependencies: []*chart.Dependency{{Name: "mylib", Alias: "database", Version: "1.0.0"}},
			inMemory:     []string{"database"},
			refs:         []string{"charts/mylib/values.schema.json", "charts/database/values.schema.json"},
		},
		{
			name:         "dependencies not processed",
			dependencies: []*chart.Dependency{{Name: "mylib", Alias: "database", Version: "1.0.0"}},
			inMemory:     []string{"mylib"},
			refs:         []string{"charts/mylib/values.schema.json", "charts/database/values.schema.json"},
		},
		{
			name: "aliased twice, dependencies processed",
			dependencies: []*chart.Dependency{
				{Name: "mylib", Alias: "db1", Version: "1.0.0"},
				{Name: "mylib", Alias: "db2", Version: "1.0.0"},
			},
			inMemory: []string{"db1", "db2"},
			refs:     []string{"charts/mylib/values.schema.json", "charts/db1/values.schema.json", "charts/db2/values.schema.json"},
		},
		{
			name: "aliased twice, dependencies not processed",
			dependencies: []*chart.Dependency{
				{Name: "mylib", Alias: "db1", Version: "1.0.0"},
				{Name: "mylib", Alias: "db2", Version: "1.0.0"},
			},
			inMemory: []string{"mylib"},
			refs:     []string{"charts/mylib/values.schema.json", "charts/db1/values.schema.json", "charts/db2/values.schema.json"},
		},
	}

	for _, tt := range tests {
		for _, ref := range tt.refs {
			t.Run(tt.name+"/"+ref, func(t *testing.T) {
				chrt := newChartWithSchema("chrt", []byte(fmt.Sprintf(
					`{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"shared":{"$ref":%q}}}`, ref)))
				chrt.Metadata.Dependencies = tt.dependencies
				for _, n := range tt.inMemory {
					chrt.AddDependency(newChartWithSchema(n, []byte(dependencySchemaRef)))
				}

				require.NoError(t, ValidateAgainstSchema(chrt, map[string]any{"shared": map[string]any{"port": 8080}}))

				err := ValidateAgainstSchema(chrt, map[string]any{"shared": map[string]any{"port": 0}})
				require.Error(t, err)
				assert.ErrorContains(t, err, "at '/shared/port': minimum: got 0, want 1")
			})
		}
	}
}

func TestValidateAgainstSchema_DependencySchemaRefAliasedVersions(t *testing.T) {
	// A chart can depend on two versions of the same chart under different aliases.
	// helm lint does not process dependencies, so both charts are named after the
	// chart they are unpacked from: the alias picks the version.
	chrt := newChartWithSchema("chrt", nil)
	chrt.Metadata.Dependencies = []*chart.Dependency{
		{Name: "mylib", Alias: "db1", Version: "1.0.0"},
		{Name: "mylib", Alias: "db2", Version: "2.0.0"},
	}
	dep1 := newChartWithSchema("mylib", []byte(`{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"port":{"type":"integer","minimum":1}}}`))
	dep2 := newChartWithSchema("mylib", []byte(`{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"port":{"type":"integer","minimum":100}}}`))
	dep2.Metadata.Version = "2.0.0"
	chrt.AddDependency(dep1, dep2)

	tests := []struct {
		ref     string
		port    int
		wantErr string
	}{
		{ref: "charts/db1/values.schema.json", port: 1},
		{ref: "charts/db1/values.schema.json", port: 0, wantErr: "at '/shared/port': minimum: got 0, want 1"},
		{ref: "charts/db2/values.schema.json", port: 100},
		{ref: "charts/db2/values.schema.json", port: 99, wantErr: "at '/shared/port': minimum: got 99, want 100"},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s/port=%d", tt.ref, tt.port), func(t *testing.T) {
			chrt.Schema = []byte(fmt.Sprintf(
				`{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"shared":{"$ref":%q}}}`, tt.ref))

			err := ValidateAgainstSchema(chrt, map[string]any{"shared": map[string]any{"port": tt.port}})
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestValidateAgainstSchema_NestedDependencySchemaRef(t *testing.T) {
	dep := newChartWithSchema("dep", nil)
	dep.AddDependency(newChartWithSchema("subdep", []byte(dependencySchemaRef)))

	chrt := newChartWithSchema("chrt", []byte(`{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"shared":{"$ref":"charts/dep/charts/subdep/values.schema.json"}}}`))
	chrt.AddDependency(dep)

	require.NoError(t, ValidateAgainstSchema(chrt, map[string]any{"shared": map[string]any{"port": 8080}}))

	err := ValidateAgainstSchema(chrt, map[string]any{"shared": map[string]any{"port": 0}})
	require.Error(t, err)
	assert.ErrorContains(t, err, "at '/shared/port': minimum: got 0, want 1")
}

func TestValidateAgainstSchema_SubchartDependencySchemaRef(t *testing.T) {
	dep := newChartWithSchema("dep", []byte(`{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"port":{"$ref":"charts/subdep/values.schema.json#/definitions/port"}}}`))
	dep.AddDependency(newChartWithSchema("subdep", []byte(dependencySchemaRef)))

	chrt := newChartWithSchema("chrt", nil)
	chrt.AddDependency(dep)

	require.NoError(t, ValidateAgainstSchema(chrt, map[string]any{"dep": map[string]any{"port": 8080}}))

	err := ValidateAgainstSchema(chrt, map[string]any{"dep": map[string]any{"port": 0}})
	require.Error(t, err)
	assert.ErrorContains(t, err, "at '/port': minimum: got 0, want 1")
}

func TestValidateAgainstSchema_DependencySchemaRefDenied(t *testing.T) {
	tests := []struct {
		name    string
		ref     string
		wantErr string
	}{
		{
			name:    "chart that is not a dependency",
			ref:     "charts/missing/values.schema.json",
			wantErr: `no dependency chart "missing" found in the chart`,
		},
		{
			name:    "dependency without a schema",
			ref:     "charts/noschema/values.schema.json",
			wantErr: `dependency chart "noschema" has no values schema`,
		},
		{
			name:    "another file of a dependency",
			ref:     "charts/dep/other.json",
			wantErr: "external schema $ref resolution is not supported",
		},
		{
			name:    "path traversal out of the chart",
			ref:     "charts/../../etc/passwd",
			wantErr: "external schema $ref resolution is not supported",
		},
		{
			name:    "path traversal through a dependency",
			ref:     "charts/dep/../../../etc/passwd",
			wantErr: "external schema $ref resolution is not supported",
		},
		{
			name:    "absolute file path",
			ref:     "file:///etc/hostname",
			wantErr: "external schema $ref resolution is not supported",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chrt := newChartWithSchema("chrt", []byte(fmt.Sprintf(
				`{"$schema":"https://json-schema.org/draft-07/schema#","$ref":%q}`, tt.ref)))
			chrt.AddDependency(newChartWithSchema("dep", []byte(dependencySchemaRef)))
			chrt.AddDependency(newChartWithSchema("noschema", nil))

			err := ValidateAgainstSchema(chrt, map[string]any{"any": "value"})
			require.Error(t, err)
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

// A remote $ref is still denied when the chart has dependencies: the server is never
// contacted.
func TestValidateAgainstSchema_RemoteRefDeniedWithDependencies(t *testing.T) {
	var hits int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"type": "object"}`))
	}))
	defer server.Close()

	chrt := newChartWithSchema("chrt", fmt.Appendf(nil,
		`{"$schema":"https://json-schema.org/draft-07/schema#","$ref":"%s/evil.json"}`, server.URL))
	chrt.AddDependency(newChartWithSchema("dep", []byte(dependencySchemaRef)))

	err := ValidateAgainstSchema(chrt, map[string]any{"any": "value"})
	require.Error(t, err)
	require.ErrorContains(t, err, "external schema $ref resolution is not supported")
	assert.Equal(t, 0, hits, "remote server must not be contacted")
}

func TestValidateAgainstSingleSchemaWithDependencies(t *testing.T) {
	chrt := newChartWithSchema("chrt", nil)
	chrt.AddDependency(newChartWithSchema("dep", []byte(dependencySchemaRef)))

	schema := []byte(`{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"shared":{"$ref":"charts/dep/values.schema.json"}}}`)
	vals := common.Values{"shared": map[string]any{"port": 8080}}

	require.NoError(t, ValidateAgainstSingleSchemaWithDependencies(vals, schema, chrt))

	// Without the chart there is nothing to resolve the reference against.
	require.ErrorContains(t, ValidateAgainstSingleSchema(vals, schema),
		"external schema $ref resolution is not supported")
}
