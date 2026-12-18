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
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"helm.sh/helm/v4/internal/version"

	chart "helm.sh/helm/v4/pkg/chart"
	"helm.sh/helm/v4/pkg/chart/common"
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

// deniedURLLoader rejects external schema $ref resolution. Resolving http/https
// $ref targets from untrusted charts enabled server-side request forgery (SSRF) and
// memory-exhaustion denial of service, and file $ref targets enabled arbitrary local
// file reads. External resolution is therefore not supported.
type deniedURLLoader struct{}

func (deniedURLLoader) Load(urlStr string) (any, error) {
	return nil, fmt.Errorf("external schema $ref resolution is not supported: %s", urlStr)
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
		err := ValidateAgainstSingleSchema(values, chrt.Schema())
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

// ValidateAgainstSingleSchema checks that values does not violate the structure laid out in this schema
func ValidateAgainstSingleSchema(values common.Values, schemaJSON []byte) (reterr error) {
	defer func() {
		if r := recover(); r != nil {
			reterr = fmt.Errorf("unable to validate schema: %s", r)
		}
	}()

	validator, err := compileSchema(schemaJSON)
	if err != nil {
		return err
	}

	err = validator.Validate(values.AsMap())
	if err != nil {
		return JSONSchemaValidationError{err}
	}

	return nil
}

// compiledSchemaCache holds schemas compiled by compileSchema, keyed by the
// SHA-256 of the schema document. Compiling a schema is expensive while
// validating values against a compiled schema is cheap, and a compiled
// schema is safe for concurrent use, so the compiled form is shared.
// Only self-contained schemas are cached: a schema referencing external
// resources is resolved by loaders at compile time, so its content can
// change while the root document stays identical.
var compiledSchemaCache sync.Map // map[[32]byte]*jsonschema.Schema

// compileSchema compiles schemaJSON into a validator, reusing the cached
// compilation when the same self-contained schema document was seen before.
func compileSchema(schemaJSON []byte) (*jsonschema.Schema, error) {
	// This unmarshal function leverages UseNumber() for number precision. The parser
	// used for values does this as well.
	schema, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
	if err != nil {
		return nil, err
	}
	slog.Debug("unmarshalled JSON schema", "schema", schemaJSON)

	// External references are resolved by loaders at compile time, so a
	// compiled schema cached on the root bytes alone would keep validating
	// against stale external content (e.g. a URN that only later resolves).
	// Such schemas are compiled fresh.
	cacheable := !hasExternalRef(schema)
	var key [32]byte
	if cacheable {
		key = sha256.Sum256(schemaJSON)
		if cached, ok := compiledSchemaCache.Load(key); ok {
			return cached.(*jsonschema.Schema), nil
		}
	}

	// Configure compiler with loaders for different URL schemes. External $ref
	// resolution (file/http/https) is intentionally denied: resolving schema documents
	// referenced by untrusted charts enabled SSRF, memory-exhaustion, and arbitrary
	// local file reads. The chart's own schema is supplied in-memory via AddResource
	// below, so denying these schemes does not affect same-document ($ref "#/...")
	// resolution.
	loader := jsonschema.SchemeURLLoader{
		"file":  deniedURLLoader{},
		"http":  deniedURLLoader{},
		"https": deniedURLLoader{},
		"urn":   urnLoader{},
	}

	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(loader)
	if err := compiler.AddResource("file:///values.schema.json", schema); err != nil {
		return nil, err
	}

	compiled, err := compiler.Compile("file:///values.schema.json")
	if err != nil {
		return nil, err
	}
	if cacheable {
		compiledSchemaCache.Store(key, compiled)
	}
	return compiled, nil
}

// hasExternalRef reports whether the schema document references any resource
// outside itself through $ref or $dynamicRef. A reference is external unless
// it is a local fragment or points back at the root document, which is
// registered with the compiler as file:///values.schema.json.
func hasExternalRef(schema any) bool {
	switch doc := schema.(type) {
	case map[string]any:
		for key, value := range doc {
			if key == "$ref" || key == "$dynamicRef" {
				if ref, ok := value.(string); ok && isExternalRef(ref) {
					return true
				}
			}
			if hasExternalRef(value) {
				return true
			}
		}
	case []any:
		for _, value := range doc {
			if hasExternalRef(value) {
				return true
			}
		}
	}
	return false
}

// isExternalRef reports whether ref resolves to a resource other than the
// document that contains it.
func isExternalRef(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "#") {
		return false
	}
	if ref == "file:///values.schema.json" || strings.HasPrefix(ref, "file:///values.schema.json#") {
		return false
	}
	return true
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
