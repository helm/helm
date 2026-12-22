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

package common_test

import (
	"testing"

	"helm.sh/helm/v4/pkg/chart/common"
)

// Capabilities exposes BuildInfo from an internal package. API diff tools compare
// the named type in the HelmVersion field, so compile SDK consumer operations to
// catch changes to the fields and comparability of the value itself.
func TestCapabilitiesHelmVersionCompatibility(_ *testing.T) {
	info := common.Capabilities{}.HelmVersion
	_ = []*string{&info.Version, &info.GitCommit, &info.GitTreeState, &info.GoVersion, &info.KubeClientVersion}
	_ = info == common.Capabilities{}.HelmVersion
}
