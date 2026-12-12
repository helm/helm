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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v3chart "helm.sh/helm/v4/internal/chart/v3"
	"helm.sh/helm/v4/pkg/chart"
	v2chart "helm.sh/helm/v4/pkg/chart/v2"
)

// globalsOf returns the values a chart of the bundle in issue #12181 declares:
// one key in global.data and one key in global.configMap.data.
func globalsOf(name string) map[string]any {
	return map[string]any{
		"global": map[string]any{
			"data":      map[string]any{name: "test"},
			"configMap": map[string]any{"data": map[string]any{name: "test"}},
		},
	}
}

// newGlobalsBundleV2 returns the chart structure of issue #12181:
//
//	bundle
//	|- subchart-1
//	|  |- template
//	|- subchart-2
//	   |- template
func newGlobalsBundleV2() *v2chart.Chart {
	subchart1 := &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "subchart-1"}, Values: globalsOf("subchart-1")}
	subchart1.AddDependency(&v2chart.Chart{Metadata: &v2chart.Metadata{Name: "template"}})

	subchart2 := &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "subchart-2"}, Values: globalsOf("subchart-2")}
	subchart2.AddDependency(&v2chart.Chart{Metadata: &v2chart.Metadata{Name: "template"}})

	bundle := &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "bundle"}, Values: globalsOf("bundle")}
	bundle.AddDependency(subchart1, subchart2)
	return bundle
}

// newGlobalsBundleV3 returns the chart structure of issue #12181 with the v3 chart API.
func newGlobalsBundleV3() *v3chart.Chart {
	subchart1 := &v3chart.Chart{Metadata: &v3chart.Metadata{Name: "subchart-1"}, Values: globalsOf("subchart-1")}
	subchart1.AddDependency(&v3chart.Chart{Metadata: &v3chart.Metadata{Name: "template"}})

	subchart2 := &v3chart.Chart{Metadata: &v3chart.Metadata{Name: "subchart-2"}, Values: globalsOf("subchart-2")}
	subchart2.AddDependency(&v3chart.Chart{Metadata: &v3chart.Metadata{Name: "template"}})

	bundle := &v3chart.Chart{Metadata: &v3chart.Metadata{Name: "bundle"}, Values: globalsOf("bundle")}
	bundle.AddDependency(subchart1, subchart2)
	return bundle
}

// tableAt returns the table found at path in v.
func tableAt(t *testing.T, v map[string]any, path ...string) map[string]any {
	t.Helper()
	cur := v
	for _, key := range path {
		next, ok := cur[key].(map[string]any)
		require.Truef(t, ok, "expected a table at %v, got %T at %q", path, cur[key], key)
		cur = next
	}
	return cur
}

// TestCoalesceValuesGlobalsDoNotLeakBetweenSiblings checks that a dependency cannot
// change the globals of its parent chart, or of a sibling dependency, by merging
// its own values into a global table. Global values are propagated downward only.
//
// See https://github.com/helm/helm/issues/12181
func TestCoalesceValuesGlobalsDoNotLeakBetweenSiblings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bundle chart.Charter
	}{
		{name: "v2", bundle: newGlobalsBundleV2()},
		{name: "v3", bundle: newGlobalsBundleV3()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, coalesce := range []struct {
				name string
				fn   func(chart.Charter, map[string]any) (map[string]any, error)
			}{
				{name: "coalesce", fn: func(c chart.Charter, v map[string]any) (map[string]any, error) { return CoalesceValues(c, v) }},
				{name: "merge", fn: func(c chart.Charter, v map[string]any) (map[string]any, error) { return MergeValues(c, v) }},
			} {
				t.Run(coalesce.name, func(t *testing.T) {
					v, err := coalesce.fn(tc.bundle, map[string]any{})
					require.NoError(t, err)

					for _, sub := range []string{"subchart-1", "subchart-2"} {
						want := map[string]any{"bundle": "test", sub: "test"}
						for _, path := range [][]string{
							{sub, "global", "data"},
							{sub, "global", "configMap", "data"},
							{sub, "template", "global", "data"},
							{sub, "template", "global", "configMap", "data"},
						} {
							assert.Equalf(t, want, tableAt(t, v, path...), "globals at %v", path)
						}
					}

					// The bundle keeps the globals it declares itself.
					assert.Equal(t, map[string]any{"bundle": "test"}, tableAt(t, v, "global", "data"))
					assert.Equal(t, map[string]any{"bundle": "test"}, tableAt(t, v, "global", "configMap", "data"))
				})
			}
		})
	}
}

func TestCoalesceGlobalsCopiesTablesInsideLists(t *testing.T) {
	parentItem := map[string]any{"config": map[string]any{"name": "parent"}}
	parent := map[string]any{"global": map[string]any{"items": []any{parentItem}}}
	child := map[string]any{}
	coalesceGlobals(t.Logf, child, parent, "parent.child", false)

	items, ok := tableAt(t, child, "global")["items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 1)
	childItem, ok := items[0].(map[string]any)
	require.True(t, ok)
	tableAt(t, childItem, "config")["name"] = "child"

	assert.Equal(t, "parent", tableAt(t, parentItem, "config")["name"])
}
