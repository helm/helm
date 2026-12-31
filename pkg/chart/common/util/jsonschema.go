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
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"helm.sh/helm/v4/internal/version"

	chart "helm.sh/helm/v4/pkg/chart"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/getter"
)

// HTTPURLLoader implements a loader for HTTP/HTTPS URLs
//
// Deprecated: Unused and will be removed in a future version. In particular:
// - The client doesn't use Helm's standardized getter
// - the loader does not restrict download sizes.
type HTTPURLLoader http.Client

func (l *HTTPURLLoader) Load(urlStr string) (any, error) {
	client := (*http.Client)(l)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, urlStr, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP request for %s: %w", urlStr, err)
	}
	req.Header.Set("User-Agent", version.GetUserAgent())

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("HTTP request failed for %s: %w", urlStr, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP request to %s returned status %d (%s)", urlStr, resp.StatusCode, http.StatusText(resp.StatusCode))
	}

	return jsonschema.UnmarshalJSON(resp.Body)
}

// deniedURLLoader rejects file $ref targets, and remote ones when remote $ref
// is turned off.
type deniedURLLoader struct{}

func (deniedURLLoader) Load(urlStr string) (any, error) {
	return nil, fmt.Errorf("external schema $ref resolution is not supported: %s", urlStr)
}

// MaxRemoteSchemaSize is the most bytes remote $ref downloads may use per
// schema file. It counts response bodies, not headers. 0 turns off remote $ref.
var MaxRemoteSchemaSize uint64 = 10 * 1024 * 1024 // 10 MiB

// MaxRemoteSchemaRefs is the most remote $ref documents per schema file.
// 0 or less turns off remote $ref.
var MaxRemoteSchemaRefs = 64

// RemoteSchemaTimeout is the timeout for each remote $ref download. 0 or less
// means no timeout.
var RemoteSchemaTimeout = 60 * time.Second

// RemoteSchemaTotalTimeout is how long all remote $ref downloads for one schema
// file may take. 0 or less means no limit.
var RemoteSchemaTotalTimeout = RemoteSchemaTimeout * time.Duration(MaxRemoteSchemaRefs)

// remoteSchemaTransport is shared so connections are reused. At most 16 idle
// connections stay open, each for up to 30s. The empty TLS config keeps it on
// HTTP/1.1, where the idle limit applies. Like the getter's own transport, it
// does not ask for gzip, so the size limit counts the bytes downloaded. Response
// headers are limited to 64 KiB.
var remoteSchemaTransport = &http.Transport{
	Proxy:                  http.ProxyFromEnvironment,
	TLSClientConfig:        &tls.Config{},
	DisableCompression:     true,
	MaxIdleConns:           16,
	IdleConnTimeout:        30 * time.Second,
	MaxResponseHeaderBytes: 64 << 10,
}

// httpGetterLoader downloads remote $ref targets for one schema file within
// the limits above.
type httpGetterLoader struct {
	limit     uint64
	remaining uint64
	maxRefs   int
	fetches   int
	timeout   time.Duration // per download, 0 or less means none
	total     time.Duration // for all downloads, 0 or less means none
	deadline  time.Time     // start time plus total
}

func (l *httpGetterLoader) Load(urlStr string) (any, error) {
	if l.fetches >= l.maxRefs {
		return nil, fmt.Errorf("schema has more than %d remote $ref documents", l.maxRefs)
	}
	l.fetches++
	if l.remaining == 0 {
		return nil, fmt.Errorf("remote $ref documents exceed the total size limit of %d bytes", l.limit)
	}
	// A download never gets more time than the total time that is left.
	timeout := l.timeout
	if l.total > 0 {
		timeLeft := time.Until(l.deadline)
		if timeLeft <= 0 {
			return nil, fmt.Errorf("remote $ref downloads took longer than %s", l.total)
		}
		if timeout <= 0 || timeLeft < timeout {
			timeout = timeLeft
		}
	}
	buf, err := (&getter.HTTPGetter{}).Get(urlStr,
		getter.WithMaxResponseBodySize(l.remaining),
		getter.WithTimeout(timeout),
		getter.WithTransport(remoteSchemaTransport),
	)
	if err != nil {
		if l.total > 0 && time.Now().After(l.deadline) {
			return nil, fmt.Errorf("remote $ref downloads took longer than %s: %w", l.total, err)
		}
		return nil, err
	}
	l.remaining -= uint64(buf.Len())
	return jsonschema.UnmarshalJSON(buf)
}

// ValidateAgainstSchema checks that values does not violate the structure laid out in schema
func ValidateAgainstSchema(ch chart.Charter, values map[string]any) error {
	chrt, err := chart.NewAccessor(ch)
	if err != nil {
		return err
	}
	var sb strings.Builder
	if chrt.Schema() != nil {
		slog.Debug("chart name", "chart-name", chrt.Name())
		err := ValidateAgainstSingleSchemaWithFiles(values, chrt.Schema(), chartSchemaFiles(chrt.Files()))
		if err != nil {
			fmt.Fprintf(&sb, "%s:\n", chrt.Name())
			sb.WriteString(err.Error())
		}
	}
	slog.Debug("number of dependencies in the chart", "chart", chrt.Name(), "dependencies", len(chrt.Dependencies()))
	// For each dependency, recursively call this function with the coalesced values
	for _, subchart := range chrt.Dependencies() {
		sub, err := chart.NewAccessor(subchart)
		if err != nil {
			return err
		}

		raw, exists := values[sub.Name()]
		if !exists || raw == nil {
			// No values provided for this subchart; nothing to validate
			continue
		}

		subchartValues, ok := raw.(map[string]any)
		if !ok {
			fmt.Fprintf(&sb, "%s:\ninvalid type for values: expected object (map), got %T\n",
				sub.Name(), raw)
			continue
		}

		if err := ValidateAgainstSchema(subchart, subchartValues); err != nil {
			sb.WriteString(err.Error())
		}
	}

	if sb.Len() > 0 {
		return errors.New(sb.String())
	}

	return nil
}

// SchemaFileReader returns the content of a file in a chart, named relative to the chart root.
// It returns an error wrapping fs.ErrNotExist when the chart has no such file.
type SchemaFileReader func(name string) ([]byte, error)

// ValidateAgainstSingleSchema checks that values does not violate the structure laid out in this schema
func ValidateAgainstSingleSchema(values common.Values, schemaJSON []byte) error {
	return ValidateAgainstSingleSchemaWithFiles(values, schemaJSON, nil)
}

// ValidateAgainstSingleSchemaWithFiles is like ValidateAgainstSingleSchema, and also resolves
// relative $ref targets in the schema from the chart's own files. A target the chart does not
// have is loaded as it is by ValidateAgainstSingleSchema. files may be nil.
func ValidateAgainstSingleSchemaWithFiles(values common.Values, schemaJSON []byte, files SchemaFileReader) (reterr error) {
	defer func() {
		if r := recover(); r != nil {
			reterr = fmt.Errorf("unable to validate schema: %s", r)
		}
	}()

	// This unmarshal function leverages UseNumber() for number precision. The parser
	// used for values does this as well.
	schema, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
	if err != nil {
		return err
	}
	slog.Debug("unmarshalled JSON schema", "schema", schemaJSON)

	// Configure compiler with loaders for different URL schemes. File $ref
	// targets are denied so charts can't read local files. The chart's own schema
	// is added in memory below, so "#/..." refs still work.
	var remote jsonschema.URLLoader = deniedURLLoader{}
	if limit := MaxRemoteSchemaSize; limit > 0 && MaxRemoteSchemaRefs > 0 {
		total := RemoteSchemaTotalTimeout
		remote = &httpGetterLoader{
			limit:     limit,
			remaining: limit,
			maxRefs:   MaxRemoteSchemaRefs,
			timeout:   RemoteSchemaTimeout,
			total:     total,
			deadline:  time.Now().Add(total),
		}
	}
	loader := jsonschema.SchemeURLLoader{
		"file":  chartFileLoader{files: files},
		"http":  remote,
		"https": remote,
		"urn":   urnLoader{},
	}

	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(loader)
	err = compiler.AddResource("file:///values.schema.json", schema)
	if err != nil {
		return err
	}

	validator, err := compiler.Compile("file:///values.schema.json")
	if err != nil {
		return err
	}

	err = validator.Validate(values.AsMap())
	if err != nil {
		return JSONSchemaValidationError{err}
	}

	return nil
}

// chartFileLoader loads file: references from the chart's own files only. It never reads the
// local file system, so a reference to a file the chart doesn't have is denied like any other
// external reference. The schema is added as file:///values.schema.json, so a reference such as
// schema/library.json arrives here as file:///schema/library.json, the path inside the chart.
type chartFileLoader struct {
	files SchemaFileReader
}

func (l chartFileLoader) Load(urlStr string) (any, error) {
	if l.files != nil {
		if u, err := url.Parse(urlStr); err == nil {
			data, err := l.files(strings.TrimPrefix(u.Path, "/"))
			if err == nil {
				return jsonschema.UnmarshalJSON(bytes.NewReader(data))
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
	}
	return deniedURLLoader{}.Load(urlStr)
}

// chartSchemaFiles reads from the files loaded with a chart, so it also works for packaged charts.
func chartSchemaFiles(files []*common.File) SchemaFileReader {
	return func(name string) ([]byte, error) {
		for _, f := range files {
			if f.Name == name {
				return f.Data, nil
			}
		}
		return nil, fs.ErrNotExist
	}
}

// DirSchemaFiles reads from a chart directory on disk. Names and symlinks cannot leave the directory.
func DirSchemaFiles(dir string) SchemaFileReader {
	return func(name string) ([]byte, error) {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return root.ReadFile(name)
	}
}

// URNResolverFunc allows SDK to plug a URN resolver. It must return a
// schema document compatible with the validator (e.g., result of
// jsonschema.UnmarshalJSON).
type URNResolverFunc func(urn string) (any, error)

// URNResolver is the default resolver used by the URN loader. By default it
// returns a clear error.
var URNResolver URNResolverFunc = func(urn string) (any, error) {
	return nil, fmt.Errorf("URN not resolved: %s", urn)
}

// urnLoader implements resolution for the urn: scheme by delegating to
// URNResolver. If unresolved, it logs a warning and returns a permissive
// boolean-true schema to avoid hard failures (back-compat behavior).
type urnLoader struct{}

// warnedURNs ensures we log the unresolved-URN warning only once per URN.
var warnedURNs sync.Map

func (l urnLoader) Load(urlStr string) (any, error) {
	if doc, err := URNResolver(urlStr); err == nil && doc != nil {
		return doc, nil
	}
	if _, loaded := warnedURNs.LoadOrStore(urlStr, struct{}{}); !loaded {
		slog.Warn("unresolved URN reference ignored; using permissive schema", "urn", urlStr)
	}
	return jsonschema.UnmarshalJSON(strings.NewReader("true"))
}

// Note, JSONSchemaValidationError is used to wrap the error from the underlying
// validation package so that Helm has a clean interface and the validation package
// could be replaced without changing the Helm SDK API.

// JSONSchemaValidationError is the error returned when there is a schema validation
// error.
type JSONSchemaValidationError struct {
	embeddedErr error
}

// Error prints the error message
func (e JSONSchemaValidationError) Error() string {
	errStr := e.embeddedErr.Error()

	// This string prefixes all of our error details. Further up the stack of helm error message
	// building more detail is provided to users. This is removed.
	errStr = strings.TrimPrefix(errStr, "jsonschema validation failed with 'file:///values.schema.json#'\n")

	// The extra new line is needed for when there are sub-charts.
	return errStr + "\n"
}
