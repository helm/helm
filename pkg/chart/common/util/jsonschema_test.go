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
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

const refSchema = `{
	"$schema": "http://json-schema.org/draft-07/schema#",
	"type": "object",
	"properties": { "replicaCount": { "$ref": "schema/library.json#/definitions/replicas" } }
}`

const refLibrary = `{
	"$schema": "http://json-schema.org/draft-07/schema#",
	"definitions": { "replicas": { "type": "integer", "minimum": 1 } }
}`

func chartWithRef(name string, files ...*common.File) *chart.Chart {
	return &chart.Chart{
		Metadata: &chart.Metadata{Name: name},
		Schema:   []byte(refSchema),
		Files:    files,
	}
}

func TestValidateAgainstSchema_RelativeRefFromChartFiles(t *testing.T) {
	chrt := chartWithRef("chrt", &common.File{Name: "schema/library.json", Data: []byte(refLibrary)})

	require.NoError(t, ValidateAgainstSchema(chrt, map[string]any{"replicaCount": 2}))

	err := ValidateAgainstSchema(chrt, map[string]any{"replicaCount": 0})
	require.Error(t, err, "the referenced schema has to be applied, not skipped")
	assert.Contains(t, err.Error(), "minimum")
}

func TestValidateAgainstSchema_RelativeRefInsideReferencedFile(t *testing.T) {
	schema := `{"type": "object", "properties": {"a": {"$ref": "schema/outer.json"}}}`
	outer := `{"$ref": "../shared/inner.json"}`
	inner := `{"type": "string"}`
	chrt := &chart.Chart{
		Metadata: &chart.Metadata{Name: "chrt"},
		Schema:   []byte(schema),
		Files: []*common.File{
			{Name: "schema/outer.json", Data: []byte(outer)},
			{Name: "shared/inner.json", Data: []byte(inner)},
		},
	}

	require.NoError(t, ValidateAgainstSchema(chrt, map[string]any{"a": "text"}))
	require.Error(t, ValidateAgainstSchema(chrt, map[string]any{"a": 5}))
}

func TestValidateAgainstSchema_SubchartResolvesFromItsOwnFiles(t *testing.T) {
	sub := chartWithRef("sub", &common.File{Name: "schema/library.json", Data: []byte(refLibrary)})
	parent := &chart.Chart{Metadata: &chart.Metadata{Name: "parent"}}
	parent.AddDependency(sub)

	require.NoError(t, ValidateAgainstSchema(parent, map[string]any{"sub": map[string]any{"replicaCount": 3}}))
	require.Error(t, ValidateAgainstSchema(parent, map[string]any{"sub": map[string]any{"replicaCount": 0}}))
}

func TestValidateAgainstSchema_RelativeRefToMissingFileIsAnError(t *testing.T) {
	chrt := chartWithRef("chrt")

	err := ValidateAgainstSchema(chrt, map[string]any{"replicaCount": 2})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "schema/library.json")
}

func TestValidateAgainstSchema_RefCannotReachOutsideTheChart(t *testing.T) {
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(outside+"/secret.json", []byte(`{"type": "integer"}`), 0o600))
	chrt := &chart.Chart{
		Metadata: &chart.Metadata{Name: "chrt"},
		Schema:   []byte(`{"type": "object", "properties": {"a": {"$ref": "../../../../../../../secret.json"}}}`),
	}

	require.Error(t, ValidateAgainstSchema(chrt, map[string]any{"a": 1}), "a relative path stays inside the chart")
}

func TestValidateAgainstSingleSchemaWithFiles_FileRefOnDiskIsDenied(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(dir+"/lib.json", []byte(refLibrary), 0o600))
	schema := `{"type": "object", "properties": {"replicaCount": {"$ref": "file://` + filepath.ToSlash(dir) + `/lib.json#/definitions/replicas"}}}`

	err := ValidateAgainstSingleSchemaWithFiles(common.Values{"replicaCount": 2}, []byte(schema), chartSchemaFiles(nil))
	require.ErrorContains(t, err, "external schema $ref resolution is not supported")
}

func TestDirSchemaFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(dir+"/schema", 0o755))
	require.NoError(t, os.WriteFile(dir+"/schema/library.json", []byte(refLibrary), 0o600))
	read := DirSchemaFiles(dir)

	data, err := read("schema/library.json")
	require.NoError(t, err)
	assert.JSONEq(t, refLibrary, string(data))

	_, err = read("schema/none.json")
	require.ErrorIs(t, err, fs.ErrNotExist)

	require.NoError(t, ValidateAgainstSingleSchemaWithFiles(common.Values{"replicaCount": 4}, []byte(refSchema), read))
	require.Error(t, ValidateAgainstSingleSchemaWithFiles(common.Values{"replicaCount": 0}, []byte(refSchema), read))
}

func TestDirSchemaFiles_SymlinkCannotLeaveTheChart(t *testing.T) {
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(outside+"/secret.json", []byte(refLibrary), 0o600))
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(dir+"/schema", 0o755))
	if err := os.Symlink(outside+"/secret.json", dir+"/schema/library.json"); err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}

	_, err := DirSchemaFiles(dir)("schema/library.json")
	require.Error(t, err)
	require.Error(t, ValidateAgainstSingleSchemaWithFiles(common.Values{"replicaCount": 4}, []byte(refSchema), DirSchemaFiles(dir)))
}
