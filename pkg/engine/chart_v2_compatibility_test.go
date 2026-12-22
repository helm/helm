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

package engine_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
	"helm.sh/helm/v4/pkg/engine"
)

// This fixture covers the chart layout and template behavior protected by HIP-0004.
// Run it through both loaders because unpacked and packaged charts take different paths.
func TestChartV2BehaviorCompatibility(t *testing.T) {
	const chartDir = "testdata/chart-v2-compatibility"
	expected, err := os.ReadFile("testdata/chart-v2-compatibility.golden.yaml")
	require.NoError(t, err)

	source, err := loader.Load(chartDir)
	require.NoError(t, err)
	archive, err := chartutil.Save(source, t.TempDir())
	require.NoError(t, err)
	require.Equal(t, "chart-v2-compatibility-1.0.0.tgz", filepath.Base(archive))

	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "directory", path: chartDir},
		{name: "archive", path: archive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch, err := loader.Load(tc.path)
			require.NoError(t, err)
			require.Equal(t, "v2", ch.Metadata.APIVersion)

			crds := ch.CRDObjects()
			require.Len(t, crds, 1)
			require.Equal(t, "crds/widgets.yaml", crds[0].Name)

			values, err := util.ToRenderValues(ch, map[string]any{"greeting": "overridden"}, common.ReleaseOptions{
				Name: "sample", Namespace: "example", IsInstall: true,
			}, nil)
			require.NoError(t, err)

			manifests, err := new(engine.Engine).RenderWithContext(t.Context(), ch, values)
			require.NoError(t, err)
			require.Len(t, manifests, 1)
			require.YAMLEq(t, string(expected), manifests["chart-v2-compatibility/templates/configmap.yaml"])
		})
	}
}
