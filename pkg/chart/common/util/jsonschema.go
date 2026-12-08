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
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/Masterminds/semver/v3"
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
	return nil, externalRefError(urlStr)
}

// valuesSchemaURL is the URL the chart's own values schema is registered under.
// References inside a schema resolve relative to it, so the values schema of a
// dependency chart is referenced as "charts/<dependency>/values.schema.json".
const valuesSchemaURL = "file:///values.schema.json"

// dependencySchemaFile is the only file of a dependency chart that a values schema
// can reference.
const dependencySchemaFile = "values.schema.json"

// externalRefError reports a $ref target that Helm does not resolve.
func externalRefError(urlStr string) error {
	return fmt.Errorf("external schema $ref resolution is not supported: %s", urlStr)
}

// dependencySchemaLoader resolves $ref targets that point at the values schema
// shipped in a dependency chart, for example "charts/<dependency>/values.schema.json"
// or "charts/<dependency>/charts/<subdependency>/values.schema.json".
//
// The schemas are taken from the chart tree already held in memory: no file is read
// and no request is issued. Every other file:// target keeps failing closed, as do
// http(s):// targets, which are handled by deniedURLLoader.
type dependencySchemaLoader struct {
	chrt chart.Accessor
}

func (l dependencySchemaLoader) Load(urlStr string) (any, error) {
	schema, err := l.resolve(urlStr)
	if err != nil {
		return nil, err
	}
	return jsonschema.UnmarshalJSON(bytes.NewReader(schema))
}

// resolve returns the values schema of the dependency chart urlStr points at.
func (l dependencySchemaLoader) resolve(urlStr string) ([]byte, error) {
	u, err := url.Parse(urlStr)
	if err != nil || u.Scheme != "file" || u.Opaque != "" || u.Host != "" || u.RawQuery != "" {
		return nil, externalRefError(urlStr)
	}

	// Only "charts/<name>[/charts/<name>]*/values.schema.json" is served. The path is
	// matched against the chart tree and never against the file system, so segments
	// such as ".." cannot escape it.
	segments := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if len(segments) < 3 || len(segments)%2 == 0 || segments[len(segments)-1] != dependencySchemaFile {
		return nil, externalRefError(urlStr)
	}

	chrt := l.chrt
	name := ""
	for i := 0; i < len(segments)-1; i += 2 {
		if segments[i] != "charts" {
			return nil, externalRefError(urlStr)
		}
		name = segments[i+1]
		chrt = findDependency(chrt, name)
		if chrt == nil {
			return nil, fmt.Errorf("no dependency chart %q found in the chart", name)
		}
	}

	schema := chrt.Schema()
	if len(schema) == 0 {
		return nil, fmt.Errorf("dependency chart %q has no values schema", name)
	}
	return schema, nil
}

// dependencyRequirement is a dependency as declared in the chart metadata.
type dependencyRequirement struct {
	name    string
	alias   string
	version string
}

// findDependency returns the dependency of parent a $ref path segment refers to.
//
// A dependency is referenced by the name it is unpacked under inside the chart
// ("charts/<name>/values.schema.json"), which is the name declared in Chart.yaml,
// and, when it is aliased, by its alias as well. The chart of an aliased dependency
// is named after its alias once dependencies are processed, while helm lint does
// not process dependencies, so both spellings are matched through the requirements
// declared in the chart metadata.
func findDependency(parent chart.Accessor, name string) chart.Accessor {
	deps := parent.Dependencies()
	if len(deps) == 0 {
		return nil
	}

	for _, req := range declaredDependencies(parent) {
		if req.name != name && req.alias != name {
			continue
		}
		if dep := matchRequirement(deps, req); dep != nil {
			return dep
		}
	}

	// A chart present in charts/ without being declared in Chart.yaml.
	for _, dep := range deps {
		acc, err := chart.NewAccessor(dep)
		if err == nil && acc.Name() == name {
			return acc
		}
	}
	return nil
}

// declaredDependencies returns the dependencies declared in the chart metadata.
func declaredDependencies(parent chart.Accessor) []dependencyRequirement {
	entries, _ := parent.MetadataAsMap()["Dependencies"].([]any)
	reqs := make([]dependencyRequirement, 0, len(entries))
	for _, entry := range entries {
		md, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		name, _ := md["Name"].(string)
		if name == "" {
			continue
		}
		alias, _ := md["Alias"].(string)
		version, _ := md["Version"].(string)
		reqs = append(reqs, dependencyRequirement{name: name, alias: alias, version: version})
	}
	return reqs
}

// matchRequirement returns the dependency chart a declared requirement resolves to:
// a chart named after the alias or the declared name whose version satisfies the
// requirement.
func matchRequirement(deps []chart.Charter, req dependencyRequirement) chart.Accessor {
	for _, dep := range deps {
		acc, err := chart.NewAccessor(dep)
		if err != nil {
			continue
		}
		n := acc.Name()
		if n == "" || (n != req.name && n != req.alias) {
			continue
		}
		if !isCompatibleVersion(req.version, chartVersion(acc)) {
			continue
		}
		return acc
	}
	return nil
}

// chartVersion returns the version of a chart.
func chartVersion(chrt chart.Accessor) string {
	version, _ := chrt.MetadataAsMap()["Version"].(string)
	return version
}

// isCompatibleVersion reports whether version satisfies the semver range constraint.
func isCompatibleVersion(constraint, version string) bool {
	if constraint == "" || version == "" {
		return true
	}
	sv, err := semver.NewVersion(version)
	if err != nil {
		return false
	}
	c, err := semver.NewConstraint(constraint)
	if err != nil {
		return false
	}
	return c.Check(sv)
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
		err := validateAgainstSchema(values, chrt.Schema(), chrt)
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
func ValidateAgainstSingleSchema(values common.Values, schemaJSON []byte) error {
	return validateAgainstSchema(values, schemaJSON, nil)
}

// ValidateAgainstSingleSchemaWithDependencies checks that values does not violate the
// structure laid out in schemaJSON.
//
// On top of what ValidateAgainstSingleSchema resolves, $ref targets that point at the
// values schema shipped in a dependency chart of ch are resolved from memory, for
// example "charts/<dependency>/values.schema.json". Any other external reference is
// not resolved.
func ValidateAgainstSingleSchemaWithDependencies(values common.Values, schemaJSON []byte, ch chart.Charter) error {
	chrt, err := chart.NewAccessor(ch)
	if err != nil {
		return err
	}
	return validateAgainstSchema(values, schemaJSON, chrt)
}

// validateAgainstSchema checks values against schemaJSON. When chrt is not nil, the
// values schemas of its dependency charts are available to the schema.
func validateAgainstSchema(values common.Values, schemaJSON []byte, chrt chart.Accessor) (reterr error) {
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

	// Configure compiler with loaders for different URL schemes. External $ref
	// resolution (http/https) is intentionally denied: resolving schema documents
	// referenced by untrusted charts enabled SSRF and memory-exhaustion. The chart's
	// own schema is supplied in-memory via AddResource below, so denying these schemes
	// does not affect same-document ($ref "#/...") resolution. File $ref targets that
	// point at the values schema of a dependency chart are served from memory as
	// well; every other file $ref target is denied.
	var fileLoader jsonschema.URLLoader = deniedURLLoader{}
	if chrt != nil {
		fileLoader = dependencySchemaLoader{chrt: chrt}
	}
	loader := jsonschema.SchemeURLLoader{
		"file":  fileLoader,
		"http":  deniedURLLoader{},
		"https": deniedURLLoader{},
		"urn":   urnLoader{},
	}

	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(loader)
	err = compiler.AddResource(valuesSchemaURL, schema)
	if err != nil {
		return err
	}

	validator, err := compiler.Compile(valuesSchemaURL)
	if err != nil {
		return err
	}

	err = validator.Validate(values.AsMap())
	if err != nil {
		return JSONSchemaValidationError{err}
	}

	return nil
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
