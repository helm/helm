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
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	chart "helm.sh/helm/v4/internal/chart/v3"
	"helm.sh/helm/v4/internal/chart/v3/lint/support"
	"helm.sh/helm/v4/internal/chart/v3/loader"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
)

// ValuesWithOverrides tests the values.yaml file.
//
// If a schema is present in the chart, values are tested against that. Otherwise,
// they are only tested for well-formedness.
//
// If additional values are supplied, they are coalesced into the values in values.yaml.
func ValuesWithOverrides(linter *support.Linter, valueOverrides map[string]any, skipSchemaValidation bool) {
	file := "values.yaml"
	vf := filepath.Join(linter.ChartDir, file)
	fileExists := linter.RunLinterRule(support.InfoSev, file, validateValuesFileExistence(vf))

	if !fileExists {
		return
	}

	linter.RunLinterRule(support.ErrorSev, file, validateValuesFile(vf, valueOverrides, skipSchemaValidation))
}

func validateValuesFileExistence(valuesPath string) error {
	_, err := os.Stat(valuesPath)
	if err != nil {
		return errors.New("file does not exist")
	}
	return nil
}

func validateValuesFile(valuesPath string, overrides map[string]any, skipSchemaValidation bool) error {
	values, err := common.ReadValuesFile(valuesPath)
	if err != nil {
		return fmt.Errorf("unable to parse YAML: %w", err)
	}

	// Helm 3.0.0 carried over the values linting from Helm 2.x, which only tests the top
	// level values against the top-level expectations. Subchart values are not linted.
	// We could change that. For now, though, we retain that strategy, and thus can
	// coalesce tables (like reuse-values does) instead of doing the full chart
	// CoalesceValues
	coalescedValues := util.CoalesceTables(make(map[string]any, len(overrides)), overrides)
	coalescedValues = util.CoalesceTables(coalescedValues, values)

	ext := filepath.Ext(valuesPath)
	schemaPath := valuesPath[:len(valuesPath)-len(ext)] + ".schema.json"
	schema, err := os.ReadFile(schemaPath)
	if len(schema) == 0 {
		return nil
	}
	if err != nil {
		return err
	}

	if !skipSchemaValidation {
		chrt, err := loadChartWithDependencies(filepath.Dir(valuesPath))
		if err != nil {
			// A chart Helm cannot load is reported by the templates rule. Validate the
			// schema on its own instead, so that this rule keeps reporting what it
			// reported before for such charts.
			slog.Debug("unable to load chart to resolve dependency schemas", "chart", valuesPath, "error", err)
			return util.ValidateAgainstSingleSchema(coalescedValues, schema)
		}
		if chrt == nil {
			return util.ValidateAgainstSingleSchema(coalescedValues, schema)
		}
		return util.ValidateAgainstSingleSchemaWithDependencies(coalescedValues, schema, chrt)
	}

	return nil
}

// loadChartWithDependencies loads the chart valuesPath belongs to, so that the
// values schema of its dependency charts can be referenced from values.schema.json.
// It returns a nil chart when the chart has no dependencies, as there is nothing to
// resolve then.
func loadChartWithDependencies(chartDir string) (*chart.Chart, error) {
	if _, err := os.Stat(filepath.Join(chartDir, "charts")); err != nil {
		return nil, nil
	}
	return loader.Load(chartDir)
}
