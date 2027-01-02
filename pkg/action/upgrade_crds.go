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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	apiextensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	crdclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset/typed/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"

	chartv2 "helm.sh/helm/v4/pkg/chart/v2"
)

func (u *Upgrade) checkCRDs(ctx context.Context, files []chartv2.CRD) error {
	if !interactWithServer(u.DryRunStrategy) {
		return errors.New("checking CRDs requires cluster access; use --dry-run=server to preview the upgrade")
	}

	expected, err := readChartCRDs(files)
	if err != nil {
		return err
	}
	if len(expected) == 0 {
		return nil
	}

	if u.cfg.RESTClientGetter == nil {
		return errors.New("checking CRDs requires a Kubernetes REST client")
	}
	config, err := u.cfg.RESTClientGetter.ToRESTConfig()
	if err != nil {
		return fmt.Errorf("checking CRDs: %w", err)
	}
	client, err := crdclient.NewForConfig(config)
	if err != nil {
		return fmt.Errorf("checking CRDs: %w", err)
	}
	return compareLiveCRDs(ctx, client.CustomResourceDefinitions(), expected)
}

func readChartCRDs(files []chartv2.CRD) ([]*apiextensions.CustomResourceDefinition, error) {
	var crds []*apiextensions.CustomResourceDefinition
	for _, file := range files {
		decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(file.File.Data), 4096)
		for document := 1; ; document++ {
			var raw runtime.RawExtension
			err := decoder.Decode(&raw)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("reading CRD file %s document %d: %w", file.Filename, document, err)
			}
			if len(raw.Raw) == 0 {
				continue
			}
			var kind metav1.TypeMeta
			if err := json.Unmarshal(raw.Raw, &kind); err != nil {
				return nil, fmt.Errorf("reading CRD file %s document %d: %w", file.Filename, document, err)
			}
			if kind.Kind != "CustomResourceDefinition" {
				continue
			}
			if kind.APIVersion != apiextensions.SchemeGroupVersion.String() {
				return nil, fmt.Errorf("checking CRD file %s document %d: unsupported CRD apiVersion %q", file.Filename, document, kind.APIVersion)
			}
			var crd apiextensions.CustomResourceDefinition
			if err := json.Unmarshal(raw.Raw, &crd); err != nil {
				return nil, fmt.Errorf("reading CRD file %s document %d: %w", file.Filename, document, err)
			}
			if crd.Name == "" {
				return nil, fmt.Errorf("checking CRD file %s document %d: missing metadata.name", file.Filename, document)
			}
			crds = append(crds, &crd)
		}
	}
	return crds, nil
}

type crdGetter interface {
	Get(context.Context, string, metav1.GetOptions) (*apiextensions.CustomResourceDefinition, error)
}

func compareLiveCRDs(ctx context.Context, client crdGetter, expected []*apiextensions.CustomResourceDefinition) error {
	var problems []string
	for _, crd := range expected {
		live, err := client.Get(ctx, crd.Name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			problems = append(problems, fmt.Sprintf("CRD %q is missing", crd.Name))
		case err != nil:
			problems = append(problems, fmt.Sprintf("cannot read CRD %q: %v", crd.Name, err))
		default:
			problems = append(problems, missingCRDRequirements(crd, live)...)
		}
	}
	if len(problems) == 0 {
		return nil
	}
	slices.Sort(problems)
	return fmt.Errorf("CRD preflight failed:\n- %s", strings.Join(slices.Compact(problems), "\n- "))
}

func missingCRDRequirements(expected, live *apiextensions.CustomResourceDefinition) []string {
	served := make(map[string]*apiextensions.CustomResourceValidation)
	for _, version := range live.Spec.Versions {
		if version.Served {
			served[version.Name] = version.Schema
		}
	}
	var problems []string
	for _, version := range expected.Spec.Versions {
		if !version.Served {
			continue
		}
		liveSchema, ok := served[version.Name]
		if !ok {
			problems = append(problems, fmt.Sprintf("CRD %q version %q is missing or not served", expected.Name, version.Name))
			continue
		}
		if version.Schema == nil {
			continue
		}
		var liveProperties *apiextensions.JSONSchemaProps
		if liveSchema != nil {
			liveProperties = liveSchema.OpenAPIV3Schema
		}
		for _, path := range missingCRDFields(version.Schema.OpenAPIV3Schema, liveProperties, "") {
			problems = append(problems, fmt.Sprintf("CRD %q version %q is missing schema field %s", expected.Name, version.Name, path))
		}
	}
	return problems
}

// Follow named properties through objects, arrays, and maps in the structural schema.
func missingCRDFields(expected, live *apiextensions.JSONSchemaProps, path string) []string {
	if expected == nil {
		return nil
	}
	if live == nil {
		live = &apiextensions.JSONSchemaProps{}
	}

	var missing []string
	for name, property := range expected.Properties {
		field := fmt.Sprintf("%s[%q]", path, name)
		liveProperty, ok := live.Properties[name]
		if !ok {
			missing = append(missing, field)
			continue
		}
		missing = append(missing, missingCRDFields(&property, &liveProperty, field)...)
	}
	if expected.Items != nil {
		var liveItems *apiextensions.JSONSchemaProps
		if live.Items != nil {
			liveItems = live.Items.Schema
		}
		missing = append(missing, missingCRDFields(expected.Items.Schema, liveItems, path+"[]")...)
	}
	if expected.AdditionalProperties != nil {
		var liveValues *apiextensions.JSONSchemaProps
		if live.AdditionalProperties != nil {
			liveValues = live.AdditionalProperties.Schema
		}
		missing = append(missing, missingCRDFields(expected.AdditionalProperties.Schema, liveValues, path+"[*]")...)
	}
	return missing
}
