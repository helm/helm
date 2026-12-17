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

package cmd

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/repo/v1/repotest"
)

func TestPushFileCompletion(t *testing.T) {
	checkFileCompletion(t, "push", true)
	checkFileCompletion(t, "push package.tgz", false)
	checkFileCompletion(t, "push package.tgz oci://localhost:5000", false)
}

func TestPushOCIDestination(t *testing.T) {
	srv := repotest.NewTempServer(t, repotest.WithChartSourceGlob("testdata/testcharts/oci-dependent-chart-0.1.0.tgz"))
	defer srv.Stop()
	ociSrv, err := repotest.NewOCIServer(t, srv.Root())
	require.NoError(t, err)
	ociSrv.Run(t)

	for _, tt := range []struct {
		name, suffix, repository string
	}{
		{"registry root", "", "signtest"},
		{"registry root with slash", "/", "signtest"},
		{"registry root with double slash", "//", "signtest"},
		{"repository prefix", "/charts", "charts/signtest"},
		{"repository prefix with slash", "/charts/", "charts/signtest"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			flags := fmt.Sprintf("--plain-http --registry-config %q --username %s --password %s",
				filepath.Join(dir, "config.json"), ociSrv.TestUsername, ociSrv.TestPassword)
			cmd := fmt.Sprintf("push testdata/testcharts/signtest-0.1.0.tgz oci://%s%s %s", ociSrv.RegistryURL, tt.suffix, flags)
			_, out, err := executeActionCommand(cmd)
			require.NoError(t, err)
			require.Contains(t, out, fmt.Sprintf("Pushed: %s/%s:0.1.0\n", ociSrv.RegistryURL, tt.repository))
		})
	}
}
