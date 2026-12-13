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
	"testing"

	"github.com/stretchr/testify/assert"

	"helm.sh/helm/v4/pkg/kube"
	releaseutil "helm.sh/helm/v4/pkg/release/v1/util"
)

func makePolicyManifest(name string, annotations map[string]string) releaseutil.Manifest {
	return releaseutil.Manifest{
		Name: name,
		Head: &releaseutil.SimpleHead{
			Metadata: &struct {
				Name        string            `json:"name"`
				Annotations map[string]string `json:"annotations"`
			}{
				Name:        name,
				Annotations: annotations,
			},
		},
	}
}

func TestFilterManifestsToKeep(t *testing.T) {
	kept := makePolicyManifest("kept", map[string]string{kube.ResourcePolicyAnno: "keep"})
	keptCase := makePolicyManifest("kept-case", map[string]string{kube.ResourcePolicyAnno: " KEEP "})
	nonKeep := makePolicyManifest("non-keep", map[string]string{kube.ResourcePolicyAnno: "delete"})
	emptyPolicy := makePolicyManifest("empty-policy", map[string]string{kube.ResourcePolicyAnno: ""})
	noPolicy := makePolicyManifest("no-policy", map[string]string{"other": "value"})
	nilAnnotations := makePolicyManifest("nil-annotations", nil)

	keep, remaining := filterManifestsToKeep([]releaseutil.Manifest{
		kept,
		keptCase,
		nonKeep,
		emptyPolicy,
		noPolicy,
		nilAnnotations,
	})

	assert.Equal(t, []releaseutil.Manifest{kept, keptCase}, keep)
	assert.Equal(t, []releaseutil.Manifest{nonKeep, emptyPolicy, noPolicy, nilAnnotations}, remaining)
}
