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

package rules

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/internal/chart/v3/lint/support"
)

const invalidCrdsDir = "./testdata/invalidcrdsdir"

func TestInvalidCrdsDir(t *testing.T) {
	linter := support.Linter{ChartDir: invalidCrdsDir}
	Crds(&linter)
	res := linter.Messages

	require.Len(t, res, 1)
	assert.ErrorContains(t, res[0].Err, "not a directory")
}

// multi-document YAML with empty documents would panic
func TestCrdWithEmptyDocument(t *testing.T) {
	chartDir := t.TempDir()

	os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte(
		`apiVersion: v1
name: test
version: 0.1.0
`), 0o644)

	// CRD with comments before --- (creates empty document)
	crdsDir := filepath.Join(chartDir, "crds")
	os.Mkdir(crdsDir, 0o755)
	os.WriteFile(filepath.Join(crdsDir, "test.yaml"), []byte(
		`# Comments create empty document
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: test.example.io
`), 0o644)

	linter := support.Linter{ChartDir: chartDir}
	Crds(&linter)

	assert.Empty(t, linter.Messages)
}

func TestCrdsContinuesAfterInvalidYAML(t *testing.T) {
	chartDir := t.TempDir()

	require.NoError(t, os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte(
		`apiVersion: v1
name: test
version: 0.1.0
`), 0o644))

	crdsDir := filepath.Join(chartDir, "crds")
	require.NoError(t, os.Mkdir(crdsDir, 0o755))

	// Invalid first document followed by a decodable second document with a bad kind;
	// linting should stop parsing this file after the decode error and continue to the next file.
	require.NoError(t, os.WriteFile(filepath.Join(crdsDir, "01-invalid.yaml"), []byte(
		`{{- if .Values.enabled }}
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: first.example.io
{{- end }}
---
apiVersion: apiextensions.k8s.io/v1
kind: ConfigMap
metadata:
  name: skipped.example.io
`), 0o644))

	require.NoError(t, os.WriteFile(filepath.Join(crdsDir, "02-invalid-kind.yaml"), []byte(
		`apiVersion: apiextensions.k8s.io/v1
kind: ConfigMap
metadata:
  name: second.example.io
`), 0o644))

	linter := support.Linter{ChartDir: chartDir}
	Crds(&linter)

	require.Len(t, linter.Messages, 2)
	assert.Equal(t, support.ErrorSev, linter.Messages[0].Severity)
	assert.Equal(t, "crds/01-invalid.yaml", linter.Messages[0].Path)
	assert.ErrorContains(t, linter.Messages[0].Err, "unable to parse YAML")
	assert.Equal(t, support.ErrorSev, linter.Messages[1].Severity)
	assert.Equal(t, "crds/02-invalid-kind.yaml", linter.Messages[1].Path)
	assert.ErrorContains(t, linter.Messages[1].Err, "object kind is not 'CustomResourceDefinition'")
}
