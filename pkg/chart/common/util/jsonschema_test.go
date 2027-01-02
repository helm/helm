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
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

// A remote http/https $ref is downloaded and its schema is applied to the values.
func TestValidateAgainstSingleSchema_RemoteRef(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"type": "object", "properties": {"name": {"type": "string"}}}`))
	}))
	defer server.Close()

	schema := fmt.Appendf(nil,
		`{"$schema":"https://json-schema.org/draft-07/schema#","$ref":"%s/remote.json"}`,
		server.URL,
	)

	tests := []struct {
		name    string
		values  common.Values
		wantErr string
	}{
		{name: "valid values", values: common.Values{"name": "helm"}},
		{name: "invalid values", values: common.Values{"name": 1}, wantErr: "got number, want string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateAgainstSingleSchema(tt.values, schema)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

// A remote http/https $ref fails when the download breaks a limit or the
// server sends a bad answer.
func TestValidateAgainstSingleSchema_RemoteRefErrors(t *testing.T) {
	const remoteSchema = `{"type": "object", "properties": {"name": {"type": "string"}}}`
	writeBody := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(body)) }
	}

	tests := []struct {
		name        string
		maxSize     uint64        // 0 keeps the default
		remoteOff   bool          // sets MaxRemoteSchemaSize to 0
		refsOff     bool          // sets MaxRemoteSchemaRefs to 0
		timeout     time.Duration // 0 keeps the default
		tls         bool
		schema      string // {url} is replaced with the server URL
		handler     http.HandlerFunc
		wantErr     string
		notWantErr  string
		wantFetches int32 // 0 skips the check
	}{
		{
			name:    "body larger than limit",
			maxSize: 16,
			handler: writeBody(remoteSchema),
			wantErr: "exceeds maximum allowed size of 16 bytes",
		},
		{
			name:    "refs together larger than limit",
			maxSize: uint64(len(remoteSchema)) + 10,
			schema:  `{"properties": {"a": {"$ref": "{url}/a.json"}, "b": {"$ref": "{url}/b.json"}}}`,
			handler: writeBody(remoteSchema),
			wantErr: "exceeds maximum allowed size of 10 bytes",
		},
		{
			name:        "no budget left for the next ref",
			maxSize:     uint64(len(remoteSchema)),
			schema:      `{"properties": {"a": {"$ref": "{url}/a.json"}, "b": {"$ref": "{url}/b.json"}}}`,
			handler:     writeBody(remoteSchema),
			wantErr:     fmt.Sprintf("exceed the total size limit of %d bytes", len(remoteSchema)),
			wantFetches: 1,
		},
		{
			name:    "endless chain of refs",
			maxSize: 4096,
			schema:  `{"$ref": "{url}/0"}`,
			handler: func(w http.ResponseWriter, r *http.Request) {
				n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
				fmt.Fprintf(w, `{"$ref": "/%d"}`, n+1)
			},
			wantErr:     "more than 64 remote $ref documents",
			wantFetches: 64,
		},
		{
			name:      "zero limit turns off remote refs",
			remoteOff: true,
			handler:   writeBody(remoteSchema),
			wantErr:   "external schema $ref resolution is not supported: http",
		},
		{
			name:    "zero document limit turns off remote refs",
			refsOff: true,
			handler: writeBody(remoteSchema),
			wantErr: "external schema $ref resolution is not supported: http",
		},
		{
			name:    "download takes too long",
			timeout: 200 * time.Millisecond,
			handler: func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-time.After(10 * time.Second):
				}
				w.Write([]byte(remoteSchema))
			},
			wantErr: "Client.Timeout exceeded",
		},
		{
			name: "non-200 status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},
			// The total time limit is on by default, but a 404 is not a timeout.
			wantErr:    "404 Not Found",
			notWantErr: "took longer than",
		},
		{
			name:    "remote schema refs a local file",
			handler: writeBody(`{"$ref": "file:///etc/hosts"}`),
			wantErr: "external schema $ref resolution is not supported: file:///etc/hosts",
		},
		{
			// The getter does not trust the test certificate. This proves https
			// goes to the getter and is not denied.
			name:       "https uses the getter",
			tls:        true,
			handler:    writeBody(remoteSchema),
			wantErr:    "certificate",
			notWantErr: "not supported",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			orig := MaxRemoteSchemaSize
			if tt.maxSize != 0 {
				MaxRemoteSchemaSize = tt.maxSize
			}
			if tt.remoteOff {
				MaxRemoteSchemaSize = 0
			}
			t.Cleanup(func() { MaxRemoteSchemaSize = orig })
			origRefs := MaxRemoteSchemaRefs
			if tt.refsOff {
				MaxRemoteSchemaRefs = 0
			}
			t.Cleanup(func() { MaxRemoteSchemaRefs = origRefs })
			if tt.timeout != 0 {
				origTimeout := RemoteSchemaTimeout
				RemoteSchemaTimeout = tt.timeout
				t.Cleanup(func() { RemoteSchemaTimeout = origTimeout })
			}

			var fetches atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fetches.Add(1)
				tt.handler(w, r)
			})
			server := httptest.NewServer(handler)
			if tt.tls {
				server.Close()
				server = httptest.NewTLSServer(handler)
			}
			defer server.Close()

			schema := tt.schema
			if schema == "" {
				schema = `{"$ref": "{url}/remote.json"}`
			}
			schema = strings.ReplaceAll(schema, "{url}", server.URL)

			err := ValidateAgainstSingleSchema(common.Values{"name": "helm"}, []byte(schema))
			require.ErrorContains(t, err, tt.wantErr)
			if tt.notWantErr != "" {
				assert.NotContains(t, err.Error(), tt.notWantErr)
			}
			if tt.remoteOff || tt.refsOff {
				assert.Zero(t, fetches.Load(), "remote server must not be contacted")
			}
			if tt.wantFetches != 0 {
				assert.Equal(t, tt.wantFetches, fetches.Load())
			}
		})
	}
}

// Repeated validations share one transport, so they reuse the same connection.
// Each run also gets its own size budget, so later runs do not fail.
func TestValidateAgainstSingleSchema_RemoteRefRepeated(t *testing.T) {
	const body = `{"type": "object"}`
	orig := MaxRemoteSchemaSize
	MaxRemoteSchemaSize = uint64(len(body)) + 1
	t.Cleanup(func() { MaxRemoteSchemaSize = orig })

	var newConns atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(body))
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	server.Start()
	defer server.Close()

	schema := fmt.Appendf(nil, `{"$ref": "%s/remote.json"}`, server.URL)
	for range 2 {
		require.NoError(t, ValidateAgainstSingleSchema(common.Values{}, schema))
	}
	assert.Equal(t, int32(1), newConns.Load())
}

// The total time limit covers all downloads of one schema file. Each answer
// takes 250ms and the limit is 400ms. The second download gets only the time
// that is left.
func TestValidateAgainstSingleSchema_RemoteRefTotalTimeout(t *testing.T) {
	orig := RemoteSchemaTotalTimeout
	RemoteSchemaTotalTimeout = 400 * time.Millisecond
	t.Cleanup(func() { RemoteSchemaTotalTimeout = orig })

	var fetches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		select {
		case <-r.Context().Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
		fmt.Fprintf(w, `{"$ref": "/%d"}`, n+1)
	}))
	defer server.Close()

	schema := fmt.Appendf(nil, `{"$ref": "%s/0"}`, server.URL)
	start := time.Now()
	err := ValidateAgainstSingleSchema(common.Values{}, schema)
	elapsed := time.Since(start)
	require.ErrorContains(t, err, "remote $ref downloads took longer than 400ms")
	// Only two downloads can start within 400ms, and the validation must not
	// stop before the limit.
	assert.LessOrEqual(t, fetches.Load(), int32(2))
	assert.GreaterOrEqual(t, elapsed, 400*time.Millisecond)
}

// A loader whose total time is used up fails without contacting the server.
func TestHTTPGetterLoader_DeadlinePassed(t *testing.T) {
	var fetches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		w.Write([]byte(`{"type": "object"}`))
	}))
	defer server.Close()

	l := &httpGetterLoader{
		limit: 100, remaining: 100, maxRefs: 1,
		total: time.Second, deadline: time.Now().Add(-time.Second),
	}
	_, err := l.Load(server.URL + "/x")
	require.ErrorContains(t, err, "took longer than 1s")
	assert.Zero(t, fetches.Load(), "remote server must not be contacted")
}

// Each time limit can be turned off with 0 or less. The total limit still
// applies when the per-download timeout is off.
func TestValidateAgainstSingleSchema_RemoteRefTimeoutsOff(t *testing.T) {
	// waitForClient answers only after the client gives up. The 10s cap turns a
	// broken time limit into a test failure instead of a hang.
	waitForClient := func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}
	tests := []struct {
		name    string
		timeout time.Duration
		total   time.Duration
		handler http.HandlerFunc
		wantErr string // empty means no error
	}{
		{
			name:    "no per-download timeout, total limit applies",
			timeout: 0,
			total:   300 * time.Millisecond,
			handler: waitForClient,
			wantErr: "remote $ref downloads took longer than 300ms",
		},
		{
			name:    "no time limits",
			timeout: 0,
			total:   0,
			handler: func(w http.ResponseWriter, _ *http.Request) {
				time.Sleep(100 * time.Millisecond)
				w.Write([]byte(`{"type": "object"}`))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origTimeout, origTotal := RemoteSchemaTimeout, RemoteSchemaTotalTimeout
			t.Cleanup(func() { RemoteSchemaTimeout, RemoteSchemaTotalTimeout = origTimeout, origTotal })
			RemoteSchemaTimeout, RemoteSchemaTotalTimeout = tt.timeout, tt.total

			server := httptest.NewServer(tt.handler)
			defer server.Close()

			schema := fmt.Appendf(nil, `{"$ref": "%s/remote.json"}`, server.URL)
			err := ValidateAgainstSingleSchema(common.Values{}, schema)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

// At most 16 idle connections stay open. With 20 hosts, the transport closes
// the extra ones after validation.
func TestValidateAgainstSingleSchema_RemoteRefIdleConnLimit(t *testing.T) {
	var closed atomic.Int32
	var props []string
	for i := range 20 {
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Write([]byte(`{"type": "string"}`))
		}))
		server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				closed.Add(1)
			}
		}
		server.Start()
		defer server.Close()
		props = append(props, fmt.Sprintf(`"p%d": {"$ref": "%s/remote.json"}`, i, server.URL))
	}

	schema := []byte(`{"properties": {` + strings.Join(props, ",") + `}}`)
	require.NoError(t, ValidateAgainstSingleSchema(common.Values{}, schema))
	assert.Eventually(t, func() bool { return closed.Load() >= 4 }, 2*time.Second, 10*time.Millisecond)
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

// Disabling remote references must still allow in-memory dependency schemas.
func TestValidateAgainstSchema_RemoteRefDeniedWithDependencies(t *testing.T) {
	orig := MaxRemoteSchemaSize
	MaxRemoteSchemaSize = 0
	t.Cleanup(func() { MaxRemoteSchemaSize = orig })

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

	chrt.Schema = []byte(`{"$ref":"charts/dep/values.schema.json"}`)
	require.NoError(t, ValidateAgainstSchema(chrt, map[string]any{"port": 80}))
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
