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

package repo

import (
	"encoding"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"

	chart "helm.sh/helm/v4/pkg/chart/v2"
)

const formatPolicyURL = "https://github.com/helm/community/blob/main/hips/hip-0004.md"

type wireField struct {
	shape              string
	options            []string
	omitsZero          bool
	viaEmbeddedPointer bool
}

func (f wireField) descriptorShape() string {
	if f.viaEmbeddedPointer {
		return "embedded-pointer " + f.shape
	}
	return f.shape
}

func (f wireField) descriptor() string {
	if len(f.options) == 0 {
		return f.descriptorShape()
	}
	return f.descriptorShape() + "," + strings.Join(f.options, ",")
}

func TestHIP0004FileFormats(t *testing.T) {
	tests := []struct {
		name             string
		contract         string
		typ              reflect.Type
		repositoryFormat bool
	}{
		{"Chart.yaml (v2)", "chart-v2.fields", reflect.TypeFor[chart.Metadata](), false},
		{"index.yaml (v1)", "index-v1.fields", reflect.TypeFor[IndexFile](), true},
		{"repositories.yaml (v1)", "repositories-v1.fields", reflect.TypeFor[File](), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "hip-0004", tt.contract))
			require.NoError(t, err)
			baseline := make(map[string]string)
			for line := range strings.Lines(string(data)) {
				p, desc, ok := strings.Cut(strings.TrimSpace(line), "\t")
				require.True(t, ok, "invalid contract line %q", line)
				require.NotContains(t, baseline, p, "duplicate contract field")
				baseline[p] = desc
			}

			fields := make(map[string]wireField)
			require.NoError(t, collectWireFields(tt.typ, "", fields, make(map[reflect.Type]bool)))
			for _, change := range incompatibleFields(baseline, fields, tt.repositoryFormat) {
				t.Errorf("%s: %s (see %s)", tt.name, change, formatPolicyURL)
			}
		})
	}
}

func incompatibleFields(baseline map[string]string, fields map[string]wireField, repositoryFormat bool) []string {
	var changes []string
	for path, old := range baseline {
		if field, ok := fields[path]; !ok {
			changes = append(changes, fmt.Sprintf("field %q was removed", path))
		} else if newShape := field.descriptor(); newShape != old &&
			(!repositoryFormat || !addedOmissionOption(old, field)) {
			changes = append(changes, fmt.Sprintf("field %q changed from %s to %s", path, old, newShape))
		}
	}
	for path, field := range fields {
		if _, ok := baseline[path]; ok {
			continue
		}
		if repositoryFormat {
			changes = append(changes, fmt.Sprintf("new field %q (%s) needs a contract entry and reader compatibility evidence", path, field.descriptor()))
		} else {
			changes = append(changes, fmt.Sprintf("field %q was added (%s)", path, field.descriptor()))
		}
	}
	slices.Sort(changes)
	return changes
}

// Match the old descriptor after removing only omission options that are
// newly specified. Keep every other option and the field shape unchanged.
func addedOmissionOption(old string, field wireField) bool {
	if !field.omitsZero {
		return false
	}
	oldParts := strings.Split(old, ",")
	oldOptions := oldParts[1:]
	if slices.Contains(oldOptions, "omitempty") || slices.Contains(oldOptions, "omitzero") {
		return false
	}
	options := slices.DeleteFunc(slices.Clone(field.options), func(option string) bool {
		return option == "omitempty" || option == "omitzero"
	})
	return oldParts[0] == field.descriptorShape() && slices.Equal(oldOptions, options)
}

// sigs.k8s.io/yaml uses encoding/json. Inspect JSON names and options,
// flatten embedded structs like ChartVersion.Metadata, and descend through
// collections of objects to check their fields.
func collectWireFields(typ reflect.Type, prefix string, fields map[string]wireField, visiting map[reflect.Type]bool) error {
	if visiting[typ] {
		return fmt.Errorf("recursive JSON type %s at %q", typ, prefix)
	}
	if hasWireCodec(typ) {
		return fmt.Errorf("custom JSON encoding for %s at %q needs its own compatibility check", typ, prefix)
	}
	visiting[typ] = true
	defer delete(visiting, typ)

	candidates := make(map[string]jsonField)
	collectJSONFields(typ, 0, false, candidates, make(map[reflect.Type]bool))
	for name, candidate := range candidates {
		if candidate.tied {
			continue
		}
		path := prefix + name
		if _, exists := fields[path]; exists {
			return fmt.Errorf("ambiguous JSON field path %q", path)
		}
		shape, element := wireShape(candidate.typ)
		options := candidate.options
		fields[path] = wireField{
			shape:              shape,
			options:            options,
			viaEmbeddedPointer: candidate.viaEmbeddedPointer,
			omitsZero: slices.Contains(options, "omitzero") ||
				(slices.Contains(options, "omitempty") && emptyValueOmitted(candidate.typ)),
		}
		if element != nil {
			if err := collectWireFields(element, path+".", fields, visiting); err != nil {
				return err
			}
		}
	}
	return nil
}

type jsonField struct {
	typ                reflect.Type
	options            []string
	depth              int
	tagged             bool
	tied               bool
	viaEmbeddedPointer bool
}

// encoding/json prefers the shallowest field. At equal depth a tagged field
// wins over an untagged one. Multiple winners hide the field.
func collectJSONFields(typ reflect.Type, depth int, viaEmbeddedPointer bool, candidates map[string]jsonField, visiting map[reflect.Type]bool) {
	if visiting[typ] {
		return
	}
	visiting[typ] = true
	defer delete(visiting, typ)

	for field := range typ.Fields() {
		rawTag := field.Tag.Get("json")
		if rawTag == "-" {
			continue
		}
		tag, suffix, _ := strings.Cut(rawTag, ",")
		if !validJSONTag(tag) {
			tag = ""
		}
		fieldType := field.Type
		if fieldType.Kind() == reflect.Pointer && fieldType.Name() == "" {
			fieldType = fieldType.Elem()
		}
		if !field.IsExported() && (!field.Anonymous || fieldType.Kind() != reflect.Struct) {
			continue
		}
		if field.Anonymous && tag == "" && fieldType.Kind() == reflect.Struct {
			// A nil embedded pointer omits its promoted fields even without an omission tag.
			collectJSONFields(fieldType, depth+1, viaEmbeddedPointer || field.Type.Kind() == reflect.Pointer, candidates, visiting)
			continue
		}
		tagged := tag != ""
		if !tagged {
			tag = field.Name
		}
		var options []string
		if suffix != "" {
			options = strings.Split(suffix, ",")
			slices.Sort(options)
		}
		old, exists := candidates[tag]
		switch {
		case !exists || depth < old.depth || (depth == old.depth && tagged && !old.tagged):
			candidates[tag] = jsonField{
				typ: field.Type, options: options, depth: depth, tagged: tagged,
				viaEmbeddedPointer: viaEmbeddedPointer,
			}
		case depth == old.depth && tagged == old.tagged:
			old.tied = true
			candidates[tag] = old
		}
	}
}

func validJSONTag(name string) bool {
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", r) {
			return false
		}
	}
	return name != ""
}

func wireShape(typ reflect.Type) (string, reflect.Type) {
	if typ.Kind() == reflect.Pointer {
		shape, element := wireShape(typ.Elem())
		return "*" + shape, element
	}
	if typ == reflect.TypeFor[json.Number]() || hasWireCodec(typ) {
		return typ.String(), nil
	}
	switch typ.Kind() {
	case reflect.Struct:
		return "object", typ
	case reflect.Map:
		shape, element := wireShape(typ.Elem())
		return "map[" + typ.Key().Kind().String() + "]" + shape, element
	case reflect.Slice:
		shape, element := wireShape(typ.Elem())
		return "[]" + shape, element
	case reflect.Array:
		shape, element := wireShape(typ.Elem())
		return "[" + strconv.Itoa(typ.Len()) + "]" + shape, element
	case reflect.Interface:
		if typ.NumMethod() == 0 {
			return "any", nil
		}
		return typ.String(), nil
	default:
		return typ.Kind().String(), nil
	}
}

func hasWireCodec(typ reflect.Type) bool {
	ptr := reflect.PointerTo(typ)
	return ptr.Implements(reflect.TypeFor[json.Marshaler]()) ||
		ptr.Implements(reflect.TypeFor[json.Unmarshaler]()) ||
		ptr.Implements(reflect.TypeFor[encoding.TextMarshaler]()) ||
		ptr.Implements(reflect.TypeFor[encoding.TextUnmarshaler]())
}

// encoding/json does not omit a zero struct or nonempty fixed-length array
// with omitempty. omitzero can omit these types.
func emptyValueOmitted(typ reflect.Type) bool {
	switch typ.Kind() {
	case reflect.Struct:
		return false
	case reflect.Array:
		return typ.Len() == 0
	default:
		return true
	}
}

func TestFieldOmissionOptions(t *testing.T) {
	tests := []struct {
		name             string
		before           string
		after            wireField
		repositoryFormat bool
		wantChange       bool
	}{
		{"index allows adding omitempty", "string", wireField{shape: "string", options: []string{"omitempty"}, omitsZero: true}, true, false},
		{"repositories allows adding omitzero", "string", wireField{shape: "string", options: []string{"omitzero"}, omitsZero: true}, true, false},
		{"chart fields stay fixed", "string", wireField{shape: "string", options: []string{"omitempty"}, omitsZero: true}, false, true},
		{"existing optional fields stay optional", "string,omitempty", wireField{shape: "string"}, true, true},
		{"omission cannot hide a type change", "string", wireField{shape: "*string", options: []string{"omitempty"}, omitsZero: true}, true, true},
		{"omission cannot hide an encoding change", "int", wireField{shape: "int", options: []string{"omitempty", "string"}, omitsZero: true}, true, true},
		{"omission cannot hide pointer embedding", "string", wireField{shape: "string", options: []string{"omitempty"}, omitsZero: true, viaEmbeddedPointer: true}, true, true},
		{"omitempty does not omit structs", "object", wireField{shape: "object", options: []string{"omitempty"}}, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changes := incompatibleFields(map[string]string{"field": tt.before}, map[string]wireField{"field": tt.after}, tt.repositoryFormat)
			require.Equal(t, tt.wantChange, len(changes) != 0, "%v", changes)
		})
	}
}

func TestJSONFieldDominance(t *testing.T) {
	type Untagged struct {
		Name string
	}
	type Tagged struct {
		Alternate int `json:"Name"`
	}

	tests := []struct {
		name  string
		value any
		want  string
	}{
		{"shallower field wins", struct {
			Tagged
			Name string
		}{Name: "direct"}, "string"},
		{"tagged field wins at equal depth", struct {
			Untagged
			Tagged
		}{}, "int"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields := make(map[string]wireField)
			require.NoError(t, collectWireFields(reflect.TypeOf(tt.value), "", fields, make(map[reflect.Type]bool)))
			data, err := json.Marshal(tt.value)
			require.NoError(t, err)
			var emitted map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(data, &emitted))
			require.Contains(t, emitted, "Name")
			require.Equal(t, tt.want, fields["Name"].descriptor())
		})
	}
}

func TestEmbeddedPointerFieldOmission(t *testing.T) {
	type DependencyName struct {
		Name string `json:"name"`
	}
	type ValueDependency struct {
		DependencyName
	}
	type PointerDependency struct {
		*DependencyName
	}
	before := struct {
		Dependencies []ValueDependency `json:"dependencies"`
	}{Dependencies: []ValueDependency{{}}}
	after := struct {
		Dependencies []PointerDependency `json:"dependencies"`
	}{Dependencies: []PointerDependency{{}}}

	beforeJSON, err := json.Marshal(before)
	require.NoError(t, err)
	require.JSONEq(t, `{"dependencies":[{"name":""}]}`, string(beforeJSON))
	afterJSON, err := json.Marshal(after)
	require.NoError(t, err)
	require.JSONEq(t, `{"dependencies":[{}]}`, string(afterJSON))

	beforeFields := make(map[string]wireField)
	require.NoError(t, collectWireFields(reflect.TypeOf(before), "", beforeFields, make(map[reflect.Type]bool)))
	baseline := make(map[string]string)
	for path, field := range beforeFields {
		baseline[path] = field.descriptor()
	}
	afterFields := make(map[string]wireField)
	require.NoError(t, collectWireFields(reflect.TypeOf(after), "", afterFields, make(map[reflect.Type]bool)))
	require.Equal(t, []string{
		`field "dependencies.name" changed from string to embedded-pointer string`,
	}, incompatibleFields(baseline, afterFields, false))
}

func TestAmbiguousJSONFieldPath(t *testing.T) {
	type chart struct {
		Dependencies []struct {
			Name string `json:"name"`
		} `json:"dependencies"`
		Literal string `json:"dependencies.name"`
	}

	fields := make(map[string]wireField)
	err := collectWireFields(reflect.TypeFor[chart](), "", fields, make(map[reflect.Type]bool))
	require.EqualError(t, err, `ambiguous JSON field path "dependencies.name"`)
}

func TestSpecialWireShapes(t *testing.T) {
	tests := []struct {
		typ  reflect.Type
		want string
	}{
		{reflect.TypeFor[[]any](), "[]any"},
		{reflect.TypeFor[[]fmt.Stringer](), "[]fmt.Stringer"},
		{reflect.TypeFor[string](), "string"},
		{reflect.TypeFor[json.Number](), "json.Number"},
		{reflect.TypeFor[[]*string](), "[]*string"},
	}
	for _, tt := range tests {
		t.Run(tt.typ.String(), func(t *testing.T) {
			shape, _ := wireShape(tt.typ)
			require.Equal(t, tt.want, shape)
		})
	}
}

func TestIncompatibleFields(t *testing.T) {
	tests := []struct {
		name             string
		typ              reflect.Type
		repositoryFormat bool
		acceptedFields   map[string]string
		want             []string
	}{
		{
			name: "Chart.yaml rejects optional nested addition",
			typ: reflect.TypeFor[struct {
				Entries map[string][]struct {
					Name    string `json:"name"`
					RepoURL string `json:"repoURL,omitempty"`
				} `json:"entries"`
			}](),
			want: []string{`field "entries.repoURL" was added (string,omitempty)`},
		},
		{
			name: "index requires contract entries for optional new object and its child",
			typ: reflect.TypeFor[struct {
				Entries map[string][]struct {
					Name string `json:"name"`
					Auth *struct {
						Provider string `json:"provider"`
					} `json:"auth,omitempty"`
				} `json:"entries"`
			}](),
			repositoryFormat: true,
			want: []string{
				`new field "entries.auth" (*object,omitempty) needs a contract entry and reader compatibility evidence`,
				`new field "entries.auth.provider" (string) needs a contract entry and reader compatibility evidence`,
			},
		},
		{
			name: "repository detects nested addition without omitempty and removal",
			typ: reflect.TypeFor[struct {
				Entries map[string][]struct {
					RepoURL string `json:"repoURL"`
				} `json:"entries"`
			}](),
			repositoryFormat: true,
			want: []string{
				`field "entries.name" was removed`,
				`new field "entries.repoURL" (string) needs a contract entry and reader compatibility evidence`,
			},
		},
		{
			name: "index rejects changed nested field",
			typ: reflect.TypeFor[struct {
				Entries map[string][]struct {
					Name int `json:"name"`
				} `json:"entries"`
			}](),
			repositoryFormat: true,
			want:             []string{`field "entries.name" changed from string to int`},
		},
		{
			name: "index rejects a change in nullability",
			typ: reflect.TypeFor[struct {
				Entries map[string][]struct {
					Name *string `json:"name"`
				} `json:"entries"`
			}](),
			repositoryFormat: true,
			want:             []string{`field "entries.name" changed from string to *string`},
		},
		{
			name: "index protects previous optional additions",
			typ: reflect.TypeFor[struct {
				Entries map[string][]struct {
					Name string `json:"name"`
				} `json:"entries"`
			}](),
			repositoryFormat: true,
			acceptedFields:   map[string]string{"entries.auth": "*object,omitempty", "entries.auth.provider": "string"},
			want: []string{
				`field "entries.auth" was removed`,
				`field "entries.auth.provider" was removed`,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			baseline := map[string]string{"entries": "map[string][]object", "entries.name": "string"}
			maps.Copy(baseline, tt.acceptedFields)
			fields := make(map[string]wireField)
			require.NoError(t, collectWireFields(tt.typ, "", fields, make(map[reflect.Type]bool)))
			require.Equal(t, tt.want, incompatibleFields(baseline, fields, tt.repositoryFormat))
		})
	}
}
