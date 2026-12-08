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

package util_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v3chart "helm.sh/helm/v4/internal/chart/v3"
	v3util "helm.sh/helm/v4/internal/chart/v3/util"
	"helm.sh/helm/v4/pkg/chart/common/util"
	v2chart "helm.sh/helm/v4/pkg/chart/v2"
	v2util "helm.sh/helm/v4/pkg/chart/v2/util"
)

const dependencySchema = `{
  "$schema": "https://json-schema.org/draft-07/schema#",
  "type": "object",
  "properties": {
    "port": { "type": "integer", "minimum": 1 }
  },
  "required": ["port"]
}`

const parentSchema = `{"$schema":"https://json-schema.org/draft-07/schema#","properties":{"shared":{"$ref":%q}}}`

// Once dependencies are processed, the chart of an aliased dependency is named after
// its alias and the declared name is kept in the metadata. A values schema can
// reference the dependency by either spelling.
func TestValidateAgainstSchema_ProcessedDependencies(t *testing.T) {
	for _, ref := range []string{"charts/mylib/values.schema.json", "charts/database/values.schema.json"} {
		t.Run(ref, func(t *testing.T) {
			parent := &v2chart.Chart{
				Metadata: &v2chart.Metadata{
					Name:    "parent",
					Version: "1.0.0",
					Dependencies: []*v2chart.Dependency{
						{Name: "mylib", Alias: "database", Version: "1.0.0"},
					},
				},
				Values: map[string]any{},
				Schema: []byte(fmt.Sprintf(parentSchema, ref)),
			}
			parent.AddDependency(&v2chart.Chart{
				Metadata: &v2chart.Metadata{Name: "mylib", Version: "1.0.0"},
				Schema:   []byte(dependencySchema),
			})

			require.NoError(t, v2util.ProcessDependencies(parent, map[string]any{}))
			require.Equal(t, "database", parent.Dependencies()[0].Name(), "dependency chart should be named after its alias")

			require.NoError(t, util.ValidateAgainstSchema(parent, map[string]any{"shared": map[string]any{"port": 8080}}))

			err := util.ValidateAgainstSchema(parent, map[string]any{"shared": map[string]any{"port": 0}})
			require.Error(t, err)
			assert.ErrorContains(t, err, "at '/shared/port': minimum: got 0, want 1")
		})
	}
}

func TestValidateAgainstSchema_ProcessedDependenciesV3(t *testing.T) {
	for _, ref := range []string{"charts/mylib/values.schema.json", "charts/database/values.schema.json"} {
		t.Run(ref, func(t *testing.T) {
			parent := &v3chart.Chart{
				Metadata: &v3chart.Metadata{
					Name:    "parent",
					Version: "1.0.0",
					Dependencies: []*v3chart.Dependency{
						{Name: "mylib", Alias: "database", Version: "1.0.0"},
					},
				},
				Values: map[string]any{},
				Schema: []byte(fmt.Sprintf(parentSchema, ref)),
			}
			parent.AddDependency(&v3chart.Chart{
				Metadata: &v3chart.Metadata{Name: "mylib", Version: "1.0.0"},
				Schema:   []byte(dependencySchema),
			})

			require.NoError(t, v3util.ProcessDependencies(parent, map[string]any{}))
			require.Equal(t, "database", parent.Dependencies()[0].Name(), "dependency chart should be named after its alias")

			require.NoError(t, util.ValidateAgainstSchema(parent, map[string]any{"shared": map[string]any{"port": 8080}}))

			err := util.ValidateAgainstSchema(parent, map[string]any{"shared": map[string]any{"port": 0}})
			require.Error(t, err)
			assert.ErrorContains(t, err, "at '/shared/port': minimum: got 0, want 1")
		})
	}
}
