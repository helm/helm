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
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/yaml"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/lint/support"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
)

const templateTestBasedir = "./testdata/albatross"

func TestValidateAllowedExtension(t *testing.T) {
	failTest := []string{"/foo", "/test.toml"}
	for _, test := range failTest {
		require.ErrorContainsf(t, validateAllowedExtension(test), "Valid extensions are .yaml, .yml, .tpl, or .txt", "validateAllowedExtension('%s') to return \"Valid extensions are .yaml, .yml, .tpl, or .txt\", got no error", test)
	}
	successTest := []string{"/foo.yaml", "foo.yaml", "foo.tpl", "/foo/bar/baz.yaml", "NOTES.txt"}
	for _, test := range successTest {
		assert.NoError(t, validateAllowedExtension(test), "validateAllowedExtension('%s') to return no error", test)
	}
}

var values = map[string]any{"nameOverride": "", "httpPort": 80}

const namespace = "testNamespace"

func TestTemplateParsing(t *testing.T) {
	linter := support.Linter{ChartDir: templateTestBasedir}
	Templates(
		&linter,
		namespace,
		values,
		TemplateLinterSkipSchemaValidation(false))
	res := linter.Messages

	require.Len(t, res, 1, "Expected one error, got %d, %v", len(res), res)
	assert.ErrorContains(t, res[0].Err, "deliberateSyntaxError")
}

var (
	wrongTemplatePath   = filepath.Join(templateTestBasedir, "templates", "fail.yaml")
	ignoredTemplatePath = filepath.Join(templateTestBasedir, "fail.yaml.ignored")
)

// Test a template with all the existing features:
// namespaces, partial templates
func TestTemplateIntegrationHappyPath(t *testing.T) {
	// Rename file so it gets ignored by the linter
	os.Rename(wrongTemplatePath, ignoredTemplatePath)
	defer os.Rename(ignoredTemplatePath, wrongTemplatePath)

	linter := support.Linter{ChartDir: templateTestBasedir}
	Templates(
		&linter,
		namespace,
		values,
		TemplateLinterSkipSchemaValidation(false))
	res := linter.Messages

	require.Empty(t, res, "Expected no error, got %d, %v", len(res), res)
}

func TestMultiTemplateFail(t *testing.T) {
	linter := support.Linter{ChartDir: "./testdata/multi-template-fail"}
	Templates(
		&linter,
		namespace,
		values,
		TemplateLinterSkipSchemaValidation(false))
	res := linter.Messages

	require.Len(t, res, 1, "Expected 1 error, got %d, %v", len(res), res)
	assert.ErrorContains(t, res[0].Err, "object name does not conform to Kubernetes naming requirements")
}

func TestValidateMetadataName(t *testing.T) {
	tests := []struct {
		obj     *k8sYamlStruct
		wantErr bool
	}{
		// Most kinds use IsDNS1123Subdomain.
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: ""}}, true},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "foo"}}, false},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "foo.bar1234baz.seventyone"}}, false},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "FOO"}}, true},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "123baz"}}, false},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "foo.BAR.baz"}}, true},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "one-two"}}, false},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "-two"}}, true},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "one_two"}}, true},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "a..b"}}, true},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "%^&#$%*@^*@&#^"}}, true},
		{&k8sYamlStruct{Kind: "Pod", Metadata: k8sYamlMetadata{Name: "operator:pod"}}, true},
		{&k8sYamlStruct{Kind: "ServiceAccount", Metadata: k8sYamlMetadata{Name: "foo"}}, false},
		{&k8sYamlStruct{Kind: "ServiceAccount", Metadata: k8sYamlMetadata{Name: "foo.bar1234baz.seventyone"}}, false},
		{&k8sYamlStruct{Kind: "ServiceAccount", Metadata: k8sYamlMetadata{Name: "FOO"}}, true},
		{&k8sYamlStruct{Kind: "ServiceAccount", Metadata: k8sYamlMetadata{Name: "operator:sa"}}, true},

		// Service uses IsDNS1035Label.
		{&k8sYamlStruct{Kind: "Service", Metadata: k8sYamlMetadata{Name: "foo"}}, false},
		{&k8sYamlStruct{Kind: "Service", Metadata: k8sYamlMetadata{Name: "123baz"}}, true},
		{&k8sYamlStruct{Kind: "Service", Metadata: k8sYamlMetadata{Name: "foo.bar"}}, true},

		// Namespace uses IsDNS1123Label.
		{&k8sYamlStruct{Kind: "Namespace", Metadata: k8sYamlMetadata{Name: "foo"}}, false},
		{&k8sYamlStruct{Kind: "Namespace", Metadata: k8sYamlMetadata{Name: "123baz"}}, false},
		{&k8sYamlStruct{Kind: "Namespace", Metadata: k8sYamlMetadata{Name: "foo.bar"}}, true},
		{&k8sYamlStruct{Kind: "Namespace", Metadata: k8sYamlMetadata{Name: "foo-bar"}}, false},

		// CertificateSigningRequest has no validation.
		{&k8sYamlStruct{Kind: "CertificateSigningRequest", Metadata: k8sYamlMetadata{Name: ""}}, false},
		{&k8sYamlStruct{Kind: "CertificateSigningRequest", Metadata: k8sYamlMetadata{Name: "123baz"}}, false},
		{&k8sYamlStruct{Kind: "CertificateSigningRequest", Metadata: k8sYamlMetadata{Name: "%^&#$%*@^*@&#^"}}, false},

		// RBAC uses path validation.
		{&k8sYamlStruct{Kind: "Role", Metadata: k8sYamlMetadata{Name: "foo"}}, false},
		{&k8sYamlStruct{Kind: "Role", Metadata: k8sYamlMetadata{Name: "123baz"}}, false},
		{&k8sYamlStruct{Kind: "Role", Metadata: k8sYamlMetadata{Name: "foo.bar"}}, false},
		{&k8sYamlStruct{Kind: "Role", Metadata: k8sYamlMetadata{Name: "operator:role"}}, false},
		{&k8sYamlStruct{Kind: "Role", Metadata: k8sYamlMetadata{Name: "operator/role"}}, true},
		{&k8sYamlStruct{Kind: "Role", Metadata: k8sYamlMetadata{Name: "operator%role"}}, true},
		{&k8sYamlStruct{Kind: "ClusterRole", Metadata: k8sYamlMetadata{Name: "foo"}}, false},
		{&k8sYamlStruct{Kind: "ClusterRole", Metadata: k8sYamlMetadata{Name: "123baz"}}, false},
		{&k8sYamlStruct{Kind: "ClusterRole", Metadata: k8sYamlMetadata{Name: "foo.bar"}}, false},
		{&k8sYamlStruct{Kind: "ClusterRole", Metadata: k8sYamlMetadata{Name: "operator:role"}}, false},
		{&k8sYamlStruct{Kind: "ClusterRole", Metadata: k8sYamlMetadata{Name: "operator/role"}}, true},
		{&k8sYamlStruct{Kind: "ClusterRole", Metadata: k8sYamlMetadata{Name: "operator%role"}}, true},
		{&k8sYamlStruct{Kind: "RoleBinding", Metadata: k8sYamlMetadata{Name: "operator:role"}}, false},
		{&k8sYamlStruct{Kind: "ClusterRoleBinding", Metadata: k8sYamlMetadata{Name: "operator:role"}}, false},

		// Unknown Kind
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: ""}}, true},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "foo"}}, false},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "foo.bar1234baz.seventyone"}}, false},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "FOO"}}, true},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "123baz"}}, false},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "foo.BAR.baz"}}, true},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "one-two"}}, false},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "-two"}}, true},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "one_two"}}, true},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "a..b"}}, true},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "%^&#$%*@^*@&#^"}}, true},
		{&k8sYamlStruct{Kind: "FutureKind", Metadata: k8sYamlMetadata{Name: "operator:pod"}}, true},

		// No kind
		{&k8sYamlStruct{Metadata: k8sYamlMetadata{Name: "foo"}}, false},
		{&k8sYamlStruct{Metadata: k8sYamlMetadata{Name: "operator:pod"}}, true},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s/%s", tt.obj.Kind, tt.obj.Metadata.Name), func(t *testing.T) {
			err := validateMetadataName(tt.obj)
			if tt.wantErr {
				require.Error(t, err, "validateMetadataName()")
			} else {
				require.NoError(t, err, "validateMetadataName()")
			}
		})
	}
}

func TestDeprecatedAPIFails(t *testing.T) {
	modTime := time.Now()
	mychart := chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: "v2",
			Name:       "failapi",
			Version:    "0.1.0",
			Icon:       "satisfy-the-linting-gods.gif",
		},
		Templates: []*common.File{
			{
				Name:    "templates/baddeployment.yaml",
				ModTime: modTime,
				Data:    []byte("apiVersion: apps/v1beta1\nkind: Deployment\nmetadata:\n  name: baddep\nspec: {selector: {matchLabels: {foo: bar}}}"),
			},
			{
				Name:    "templates/goodsecret.yaml",
				ModTime: modTime,
				Data:    []byte("apiVersion: v1\nkind: Secret\nmetadata:\n  name: goodsecret"),
			},
		},
	}
	tmpdir := t.TempDir()

	require.NoError(t, chartutil.SaveDir(&mychart, tmpdir))

	linter := support.Linter{ChartDir: filepath.Join(tmpdir, mychart.Name())}
	Templates(
		&linter,
		namespace,
		values,
		TemplateLinterSkipSchemaValidation(false))
	if !assert.Len(t, linter.Messages, 1) {
		for i, msg := range linter.Messages {
			t.Logf("Message %d: %s", i, msg)
		}
	}
	require.Len(t, linter.Messages, 1, "Expected 1 lint error")

	var depErr deprecatedAPIError
	require.ErrorAs(t, linter.Messages[0].Err, &depErr)
	assert.Equalf(t, "apps/v1beta1 Deployment", depErr.Deprecated, "Surprised to learn that %q is deprecated", depErr.Deprecated)
}

const manifest = `apiVersion: v1
kind: ConfigMap
metadata:
  name: foo
data:
  myval1: {{default "val" .Values.mymap.key1 }}
  myval2: {{default "val" .Values.mymap.key2 }}
`

// TestStrictTemplateParsingMapError is a regression test.
//
// The template engine should not produce an error when a map in values.yaml does
// not contain all possible keys.
//
// See https://github.com/helm/helm/issues/7483
func TestStrictTemplateParsingMapError(t *testing.T) {
	ch := chart.Chart{
		Metadata: &chart.Metadata{
			Name:       "regression7483",
			APIVersion: "v2",
			Version:    "0.1.0",
		},
		Values: map[string]any{
			"mymap": map[string]string{
				"key1": "val1",
			},
		},
		Templates: []*common.File{
			{
				Name:    "templates/configmap.yaml",
				ModTime: time.Now(),
				Data:    []byte(manifest),
			},
		},
	}
	dir := t.TempDir()
	require.NoError(t, chartutil.SaveDir(&ch, dir))
	linter := &support.Linter{
		ChartDir: filepath.Join(dir, ch.Metadata.Name),
	}
	Templates(
		linter,
		namespace,
		ch.Values,
		TemplateLinterSkipSchemaValidation(false))
	if !assert.Empty(t, linter.Messages, "expected zero messages") {
		for i, msg := range linter.Messages {
			t.Logf("Message %d: %q", i, msg)
		}
	}
}

func TestValidateMatchSelector(t *testing.T) {
	md := &k8sYamlStruct{
		APIVersion: "apps/v1",
		Kind:       "Deployment",
		Metadata: k8sYamlMetadata{
			Name: "mydeployment",
		},
	}
	manifest := `
	apiVersion: apps/v1
kind: Deployment
metadata:
  name: nginx-deployment
  labels:
    app: nginx
spec:
  replicas: 3
  selector:
    matchLabels:
      app: nginx
  template:
    metadata:
      labels:
        app: nginx
    spec:
      containers:
      - name: nginx
        image: nginx:1.14.2
	`
	require.NoError(t, validateMatchSelector(md, manifest))
	manifest = `
	apiVersion: apps/v1
kind: Deployment
metadata:
  name: nginx-deployment
  labels:
    app: nginx
spec:
  replicas: 3
  selector:
    matchExpressions:
      app: nginx
  template:
    metadata:
      labels:
        app: nginx
    spec:
      containers:
      - name: nginx
        image: nginx:1.14.2
	`
	require.NoError(t, validateMatchSelector(md, manifest))
	manifest = `
	apiVersion: apps/v1
kind: Deployment
metadata:
  name: nginx-deployment
  labels:
    app: nginx
spec:
  replicas: 3
  template:
    metadata:
      labels:
        app: nginx
    spec:
      containers:
      - name: nginx
        image: nginx:1.14.2
	`
	assert.Error(t, validateMatchSelector(md, manifest), "expected Deployment with no selector to fail")
}

func TestValidateTopIndentLevel(t *testing.T) {
	for doc, shouldFail := range map[string]bool{
		// Should not fail
		"\n\n\n\t\n   \t\n":          false,
		"apiVersion:foo\n  bar:baz":  false,
		"\n\n\napiVersion:foo\n\n\n": false,
		// Should fail
		"  apiVersion:foo":         true,
		"\n\n  apiVersion:foo\n\n": true,
	} {
		t.Run(doc, func(t *testing.T) {
			err := validateTopIndentLevel(doc)
			if shouldFail {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestEmptyWithCommentsManifests checks the lint is not failing against empty manifests that contains only comments
// See https://github.com/helm/helm/issues/8621
func TestEmptyWithCommentsManifests(t *testing.T) {
	mychart := chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: "v2",
			Name:       "emptymanifests",
			Version:    "0.1.0",
			Icon:       "satisfy-the-linting-gods.gif",
		},
		Templates: []*common.File{
			{
				Name:    "templates/empty-with-comments.yaml",
				ModTime: time.Now(),
				Data:    []byte("#@formatter:off\n"),
			},
		},
	}
	tmpdir := t.TempDir()

	require.NoError(t, chartutil.SaveDir(&mychart, tmpdir))

	linter := support.Linter{ChartDir: filepath.Join(tmpdir, mychart.Name())}
	Templates(
		&linter,
		namespace,
		values,
		TemplateLinterSkipSchemaValidation(false))
	if !assert.Empty(t, linter.Messages) {
		for i, msg := range linter.Messages {
			t.Logf("Message %d: %s", i, msg)
		}
	}
	require.Empty(t, linter.Messages, "Expected 0 lint errors")
}

// TestMultiDocumentRulesCheckEachDocument verifies that rules which inspect the
// raw manifest only look at the document being validated, not at the other
// documents rendered into the same file.
func TestMultiDocumentRulesCheckEachDocument(t *testing.T) {
	deployment := func(name, selector string) string {
		return fmt.Sprintf(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: %s
spec:%s
  template:
    metadata:
      labels:
        app: %s
    spec:
      containers:
        - name: c
          image: nginx
`, name, selector, name)
	}
	withSelector := func(name string) string {
		return deployment(name, "\n  selector:\n    matchLabels:\n      app: "+name)
	}
	keepList := `apiVersion: v1
kind: List
metadata:
  name: list
items:
  - apiVersion: v1
    kind: ConfigMap
    metadata:
      name: kept
      annotations:
        helm.sh/resource-policy: keep
`
	configMap := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n"

	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name:    "deployment without selector after one with selector",
			content: withSelector("a") + "---\n" + deployment("b", ""),
			wantErr: `a Deployment must contain matchLabels or matchExpressions, and "b" does not`,
		},
		{
			name:    "deployment without selector before one with selector",
			content: deployment("b", "") + "---\n" + withSelector("a"),
			wantErr: `a Deployment must contain matchLabels or matchExpressions, and "b" does not`,
		},
		{
			name:    "deployments with selectors",
			content: withSelector("a") + "---\n" + withSelector("b"),
		},
		{
			name: "json stream with a deployment without selector",
			content: `{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "a"}, "spec": {"selector": {"matchLabels": {"app": "a"}}}}
{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "b"}, "spec": {}}`,
			wantErr: `a Deployment must contain matchLabels or matchExpressions, and "b" does not`,
		},
		{
			name:    "numeric name next to another document",
			content: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: 123\n---\n" + configMap,
		},
		{
			name:    "list with keep annotation after another document",
			content: configMap + "---\n" + keepList,
			wantErr: "annotation 'helm.sh/resource-policy' within List objects are ignored",
		},
		{
			name:    "json document",
			content: `{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "cm"}, "data": {"url": "http:\/\/example.com"}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mychart := chart.Chart{
				Metadata: &chart.Metadata{
					APIVersion: "v2",
					Name:       "multidoc",
					Version:    "0.1.0",
					Icon:       "satisfy-the-linting-gods.gif",
				},
				Templates: []*common.File{
					{
						Name:    "templates/multidoc.yaml",
						ModTime: time.Now(),
						Data:    []byte(tt.content),
					},
				},
			}
			tmpdir := t.TempDir()
			require.NoError(t, chartutil.SaveDir(&mychart, tmpdir))

			linter := support.Linter{ChartDir: filepath.Join(tmpdir, mychart.Name())}
			Templates(&linter, namespace, values, TemplateLinterSkipSchemaValidation(false))

			if tt.wantErr == "" {
				assert.Empty(t, linter.Messages)
				return
			}
			require.Len(t, linter.Messages, 1, "messages: %v", linter.Messages)
			assert.Equal(t, support.ErrorSev, linter.Messages[0].Severity)
			assert.EqualError(t, linter.Messages[0].Err, tt.wantErr)
		})
	}
}

func listFromManifest(t *testing.T, manifest string) *k8sYamlStruct {
	t.Helper()
	var md *k8sYamlStruct
	require.NoError(t, yaml.Unmarshal([]byte(manifest), &md))
	return md
}

func TestValidateListAnnotations(t *testing.T) {
	manifest := `
apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: ConfigMap
    metadata:
      annotations:
        helm.sh/resource-policy: keep
`
	require.Error(t, validateListAnnotations(listFromManifest(t, manifest)), "expected list with nested keep annotations to fail")

	manifest = `
apiVersion: v1
kind: List
metadata:
  annotations:
    helm.sh/resource-policy: keep
items:
  - apiVersion: v1
    kind: ConfigMap
`
	require.NoErrorf(t, validateListAnnotations(listFromManifest(t, manifest)), "List objects keep annotations should pass. got")
}

func TestIsYamlFileExtension(t *testing.T) {
	tests := []struct {
		filename string
		expected bool
	}{
		{"test.yaml", true},
		{"test.yml", true},
		{"test.txt", false},
		{"test", false},
	}

	for _, test := range tests {
		result := isYamlFileExtension(test.filename)
		assert.Equal(t, test.expected, result, "isYamlFileExtension(%s) = %v; want %v", test.filename, result, test.expected)
	}
}

// A chart without a templates/ directory (e.g. an umbrella chart) is valid and
// must only produce an INFO message, so that `helm lint --strict` passes.
// Regression test for https://github.com/helm/helm/issues/8033.
//
// The empty chart directory (no Chart.yaml) is intentional: this rule cannot
// tell an umbrella chart from a mistyped path. `helm lint` reports the latter
// when it fails to load the chart.
func TestMissingTemplatesDir(t *testing.T) {
	linter := support.Linter{ChartDir: t.TempDir()}
	Templates(
		&linter,
		namespace,
		values,
		TemplateLinterSkipSchemaValidation(false))
	require.Len(t, linter.Messages, 1)
	assert.Equal(t, support.InfoSev, linter.Messages[0].Severity)
	assert.ErrorContains(t, linter.Messages[0].Err, "directory does not exist")
}

func TestTemplatesPathIsNotADirectory(t *testing.T) {
	chartDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(chartDir, "templates"), nil, 0o644))

	linter := support.Linter{ChartDir: chartDir}
	Templates(
		&linter,
		namespace,
		values,
		TemplateLinterSkipSchemaValidation(false))
	require.Len(t, linter.Messages, 1)
	assert.Equal(t, support.ErrorSev, linter.Messages[0].Severity)
	assert.ErrorContains(t, linter.Messages[0].Err, "not a directory")
}

// Without a templates/ directory the chart is still loaded, so parent values
// are checked against subchart schemas.
func TestMissingTemplatesDirValidatesSubchartSchema(t *testing.T) {
	chartDir := t.TempDir()
	subDir := filepath.Join(chartDir, "charts", "sub")
	require.NoError(t, os.MkdirAll(subDir, 0o755))
	files := map[string]string{
		filepath.Join(chartDir, "Chart.yaml"):       "apiVersion: v2\nname: umbrella\nversion: 0.1.0\ndependencies:\n  - name: sub\n    version: 0.1.0\n",
		filepath.Join(chartDir, "values.yaml"):      "sub:\n  image:\n    tag: 123\n",
		filepath.Join(subDir, "Chart.yaml"):         "apiVersion: v2\nname: sub\nversion: 0.1.0\n",
		filepath.Join(subDir, "values.schema.json"): `{"type":"object","properties":{"image":{"type":"object","properties":{"tag":{"type":"string"}}}}}`,
	}
	for name, content := range files {
		require.NoError(t, os.WriteFile(name, []byte(content), 0o644))
	}

	linter := support.Linter{ChartDir: chartDir}
	Templates(&linter, namespace, nil, TemplateLinterSkipSchemaValidation(false))
	require.Len(t, linter.Messages, 2)
	assert.Equal(t, support.InfoSev, linter.Messages[0].Severity)
	assert.Equal(t, support.ErrorSev, linter.Messages[1].Severity)
	assert.ErrorContains(t, linter.Messages[1].Err, "got number, want string")
}
