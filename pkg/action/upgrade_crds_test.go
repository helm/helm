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

package action

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"

	"helm.sh/helm/v4/pkg/chart/common"
	releasecommon "helm.sh/helm/v4/pkg/release/common"
)

func TestUpgradeCheckCRDs(t *testing.T) {
	const crd = `
---
# Empty document
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  versions:
  - name: v1
    served: true
    schema:
      openAPIV3Schema:
        properties:
          spec:
            properties:
              size:
                type: string
              ports:
                items:
                  properties:
                    name:
                      type: string
              labels:
                additionalProperties:
                  properties:
                    value:
                      type: string
  - name: v2
    served: true
  - name: retired
    served: false
`
	const partialSchema = `"schema":{"openAPIV3Schema":{"properties":{"spec":{"properties":{"ports":{"items":{}},"labels":{"additionalProperties":{}}}},"extra":{}}}}`
	const fullSchema = `"schema":{"openAPIV3Schema":{"properties":{"spec":{"properties":{"size":{},"ports":{"items":{"properties":{"name":{}}}},"labels":{"additionalProperties":{"properties":{"value":{}}}}}},"extra":{}}}}`
	tests := []struct {
		name       string
		check      bool
		dryRun     DryRunStrategy
		status     int
		versions   string
		wantErrors []string
	}{
		{
			name: "default skips lookup", dryRun: DryRunNone,
		},
		{
			name: "offline mode rejects live check", check: true, dryRun: DryRunClient,
			wantErrors: []string{"use --dry-run=server"},
		},
		{
			name: "missing CRD", check: true, dryRun: DryRunNone, status: http.StatusNotFound,
			wantErrors: []string{`CRD "widgets.example.com" is missing`},
		},
		{
			name: "permission denied", check: true, dryRun: DryRunNone, status: http.StatusForbidden,
			wantErrors: []string{`cannot read CRD "widgets.example.com"`},
		},
		{
			name: "stale schema and unserved version", check: true, dryRun: DryRunServer, status: http.StatusOK,
			versions: `{"name":"v1","served":true,` + partialSchema + `},{"name":"v2","served":false}`,
			wantErrors: []string{
				`["spec"]["size"]`,
				`["spec"]["ports"][]["name"]`,
				`["spec"]["labels"][*]["value"]`,
				`version "v2" is missing or not served`,
			},
		},
		{
			name: "matching CRD permits upgrade", check: true, dryRun: DryRunNone, status: http.StatusOK,
			versions: `{"name":"v1","served":true,` + fullSchema + `},{"name":"v2","served":true},{"name":"extra","served":true}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := make(chan struct{}, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/apis/apiextensions.k8s.io/v1/customresourcedefinitions/widgets.example.com" || tt.status == 0 {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				requests <- struct{}{}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				if tt.status == http.StatusOK {
					_, _ = w.Write([]byte(`{"apiVersion":"apiextensions.k8s.io/v1","kind":"CustomResourceDefinition","spec":{"versions":[` + tt.versions + `]}}`))
				}
			}))
			defer server.Close()

			up := upgradeAction(t)
			up.cfg.RESTClientGetter = crdTestRESTClientGetter{config: &rest.Config{Host: server.URL}}
			up.CheckCRDs = tt.check
			up.DryRunStrategy = tt.dryRun
			rel := releaseStub()
			rel.Info.Status = releasecommon.StatusDeployed
			require.NoError(t, up.cfg.Releases.Create(rel))
			ch := buildChart()
			ch.Files = append(ch.Files, &common.File{Name: "crds/widgets.yaml", Data: []byte(crd)})

			_, err := up.RunWithContext(t.Context(), rel.Name, ch, nil)
			if len(tt.wantErrors) == 0 {
				require.NoError(t, err)
			} else {
				for _, message := range tt.wantErrors {
					require.ErrorContains(t, err, message)
				}
				last, err := up.cfg.Releases.Last(rel.Name)
				require.NoError(t, err)
				lastRelease, err := releaserToV1Release(last)
				require.NoError(t, err)
				require.Equal(t, rel.Version, lastRelease.Version)
			}
			if tt.status != 0 {
				require.Len(t, requests, 1)
			}
		})
	}
}

type crdTestRESTClientGetter struct {
	RESTClientGetter
	config *rest.Config
}

func (g crdTestRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	return g.config, nil
}
