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
package v3

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"
)

func TestValidateDependency(t *testing.T) {
	dep := &Dependency{
		Name: "example",
	}
	for value, shouldFail := range map[string]bool{
		"abcdefghijklmenopQRSTUVWXYZ-0123456780_": false,
		"-okay":      false,
		"_okay":      false,
		"- bad":      true,
		" bad":       true,
		"bad\nvalue": true,
		"bad ":       true,
		"bad$":       true,
	} {
		dep.Alias = value
		res := dep.Validate()
		if shouldFail {
			assert.Errorf(t, res, "Expected failure for %q", dep.Alias)
		} else {
			assert.NoErrorf(t, res, "Failed on case %q", dep.Alias)
		}
	}
}

func TestDependencyMarshalRepository(t *testing.T) {
	for name, tc := range map[string]struct {
		dep         *Dependency
		wantRepoKey bool
	}{
		"without repository": {
			dep:         &Dependency{Name: "foo", Version: "1.0.0"},
			wantRepoKey: false,
		},
		"with repository": {
			dep:         &Dependency{Name: "foo", Version: "1.0.0", Repository: "https://example.com/charts"},
			wantRepoKey: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			jsonData, err := json.Marshal(tc.dep)
			require.NoError(t, err)
			var fromJSON map[string]any
			require.NoError(t, json.Unmarshal(jsonData, &fromJSON))
			jsonRepo, hasJSONKey := fromJSON["repository"]
			assert.Equal(t, tc.wantRepoKey, hasJSONKey, "unexpected JSON output: %s", jsonData)

			yamlData, err := yaml.Marshal(tc.dep)
			require.NoError(t, err)
			var fromYAML map[string]any
			require.NoError(t, yaml.Unmarshal(yamlData, &fromYAML))
			yamlRepo, hasYAMLKey := fromYAML["repository"]
			assert.Equal(t, tc.wantRepoKey, hasYAMLKey, "unexpected YAML output: %s", yamlData)

			yamlv3Data, err := yamlv3.Marshal(tc.dep)
			require.NoError(t, err)
			var fromYAMLv3 map[string]any
			require.NoError(t, yamlv3.Unmarshal(yamlv3Data, &fromYAMLv3))
			yamlv3Repo, hasYAMLv3Key := fromYAMLv3["repository"]
			assert.Equal(t, tc.wantRepoKey, hasYAMLv3Key, "unexpected YAML output: %s", yamlv3Data)

			if tc.wantRepoKey {
				assert.Equal(t, tc.dep.Repository, jsonRepo, "unexpected JSON output: %s", jsonData)
				assert.Equal(t, tc.dep.Repository, yamlRepo, "unexpected YAML output: %s", yamlData)
				assert.Equal(t, tc.dep.Repository, yamlv3Repo, "unexpected YAML output: %s", yamlv3Data)
			}

			// A dependency written without the key still loads with an empty repository.
			var roundTrip Dependency
			require.NoError(t, yaml.Unmarshal(yamlData, &roundTrip))
			assert.Equal(t, tc.dep.Name, roundTrip.Name)
			assert.Equal(t, tc.dep.Version, roundTrip.Version)
			assert.Equal(t, tc.dep.Repository, roundTrip.Repository)
		})
	}
}
