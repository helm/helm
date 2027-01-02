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

package engine

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type templateParameter struct {
	Type       string
	AcceptsAny bool
}

type templateSignature struct {
	Inputs   []templateParameter
	Outputs  []string
	Variadic bool
}

func TestTemplateCompatibility(t *testing.T) {
	output := os.Getenv("HELM_TEMPLATE_COMPAT_SNAPSHOT")
	baseline := os.Getenv("HELM_TEMPLATE_COMPAT_BASELINE")
	if output == "" && baseline == "" {
		t.Skip("template compatibility comparison runs in its own CI job")
	}

	var provider ClientProvider = clientProviderFromConfig{}
	configurations := map[string]Engine{
		"default":   {},
		"connected": {clientProvider: &provider},
		"dns":       {EnableDNS: true},
		"lint":      {LintMode: true, clientProvider: &provider},
	}
	current := make(map[string]map[string]templateSignature, len(configurations))
	for name, engine := range configurations {
		funcs := engine.templateFunctions(t.Context(), template.New("compatibility"))
		require.NotEmpty(t, funcs, "no registered functions in %s mode", name)
		signatures := make(map[string]templateSignature, len(funcs))
		for function, fn := range funcs {
			signatures[function] = signatureOf(reflect.TypeOf(fn))
		}
		current[name] = signatures
	}

	if output != "" {
		data, err := json.MarshalIndent(current, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(output, data, 0o600))
	}
	if baseline != "" {
		data, err := os.ReadFile(baseline)
		require.NoError(t, err)
		var previous map[string]map[string]templateSignature
		require.NoError(t, json.Unmarshal(data, &previous))
		require.NotEmpty(t, previous)
		const hip = "https://github.com/helm/community/blob/main/hips/hip-0004.md"
		for mode, functions := range previous {
			for name, oldSignature := range functions {
				currentSignature, ok := current[mode][name]
				if assert.True(t, ok, "%s: template function %q was removed. See %s", mode, name, hip) {
					assert.True(t, acceptsTemplateCalls(oldSignature, currentSignature),
						"%s: template function %q changed incompatibly from %+v to %+v. See %s",
						mode, name, oldSignature, currentSignature, hip)
				}
			}
		}
	}
}

func TestTemplateCompatibilityLateBindings(t *testing.T) {
	tmpl := template.New("compatibility")
	engine := Engine{}
	engine.initFunMap(t.Context(), tmpl)
	_, err := tmpl.Parse(`{{ define "child" }}{{ . }}{{ end }}{{ include "child" "included" }}|{{ tpl "{{ . }}" "templated" }}|{{ required "missing" "present" }}|{{ required "missing" 42 }}|{{ lookup "v1" "Pod" "default" "example" | len }}`)
	require.NoError(t, err)
	var out strings.Builder
	require.NoError(t, tmpl.Execute(&out, nil))
	assert.Equal(t, "included|templated|present|42|0", out.String())
}

func signatureOf(typ reflect.Type) templateSignature {
	signature := templateSignature{Variadic: typ.IsVariadic()}
	for i := range typ.NumIn() {
		input := typ.In(i)
		if signature.Variadic && i == typ.NumIn()-1 {
			input = input.Elem()
		}
		signature.Inputs = append(signature.Inputs, templateParameter{
			Type:       templateTypeName(input),
			AcceptsAny: input.Kind() == reflect.Interface && input.NumMethod() == 0,
		})
	}
	for output := range typ.Outs() {
		signature.Outputs = append(signature.Outputs, templateTypeName(output))
	}
	return signature
}

func templateTypeName(typ reflect.Type) string {
	if typ.Name() != "" && typ.PkgPath() != "" {
		return typ.PkgPath() + "." + typ.Name()
	}
	return typ.String()
}

func acceptsTemplateCalls(old, current templateSignature) bool {
	if !reflect.DeepEqual(old.Outputs, current.Outputs) {
		return false
	}

	minArgs := len(old.Inputs)
	if old.Variadic {
		minArgs--
		if !current.Variadic {
			return false
		}
	}
	currentMinArgs := len(current.Inputs)
	if current.Variadic {
		currentMinArgs--
	}
	if minArgs < currentMinArgs || !current.Variadic && len(old.Inputs) != len(current.Inputs) {
		return false
	}
	for i, parameter := range old.Inputs {
		replacement := current.Inputs[min(i, len(current.Inputs)-1)]
		if replacement.Type != parameter.Type && !replacement.AcceptsAny {
			return false
		}
	}
	return true
}

func TestAcceptsTemplateCalls(t *testing.T) {
	tests := []struct {
		name         string
		old, current any
		compatible   bool
	}{
		{"same", func(string) string { return "" }, func(string) string { return "" }, true},
		{"optional argument", func(string) string { return "" }, func(string, ...int) string { return "" }, true},
		{"wider input", func(string) string { return "" }, func(any) string { return "" }, true},
		{"changed output", func(string) string { return "" }, func(string) int { return 0 }, false},
		{"required argument", func(string) string { return "" }, func(string, int) string { return "" }, false},
		{"removed argument", func(string, int) string { return "" }, func(string) string { return "" }, false},
		{"removed variadic", func(...int) string { return "" }, func() string { return "" }, false},
		{"narrower input", func(any) string { return "" }, func(string) string { return "" }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.compatible, acceptsTemplateCalls(signatureOf(reflect.TypeOf(tt.old)), signatureOf(reflect.TypeOf(tt.current))))
		})
	}
}
