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
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	chartutil "helm.sh/helm/v4/pkg/chart/v2/util"
)

// captureStderr redirects the process-wide os.Stderr for the duration of fn
// and returns what was written to it. helm's logger writes to os.Stderr
// directly (internal/logging.NewLogger), and executeActionCommand resets
// slog's default handler on every call, so a slog.SetDefault around the call
// would just be undone -- redirecting the underlying file descriptor is the
// only way to observe a `slog.Warn` emitted by code under test.
//
// This mutates global process state, so tests using it must not run in
// parallel with each other or with anything else that reads/writes
// os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)

	old := os.Stderr
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = old })

	fn()

	require.NoError(t, w.Close())
	os.Stderr = old

	var buf bytes.Buffer
	_, err = io.Copy(&buf, r)
	require.NoError(t, err)
	return buf.String()
}

// dependencyUpdateTwoRegistryChart writes an unpacked chart directory
// declaring two OCI dependencies, one at each of hostA and hostB, and
// returns the chart directory.
func dependencyUpdateTwoRegistryChart(t *testing.T, dir, hostA, hostB string) string {
	t.Helper()
	name := "credscope"
	ch := &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2,
			Name:       name,
			Version:    "0.1.0",
			Dependencies: []*chart.Dependency{
				{Name: "dep-a", Version: "0.1.0", Repository: fmt.Sprintf("oci://%s/ns", hostA)},
				{Name: "dep-b", Version: "0.1.0", Repository: fmt.Sprintf("oci://%s/ns", hostB)},
			},
		},
	}
	require.NoError(t, chartutil.SaveDir(ch, dir))
	return filepath.Join(dir, name)
}

// TestDependencyUpdateCmd_CredentialsInertWithWarning is the regression test
// for the reporter's own trigger command, `helm dependency update
// --username ... --password ...` against a chart declaring two OCI
// dependencies (one "legitimate", one "attacker" -- though under this fix
// neither label matters, which is the point). `dependency update` cannot
// name a registry on the command line at all: the only hosts in play come
// from the chart's own Chart.yaml, which is exactly the attacker-controlled
// data the report exploited. So the fix does not scope the ad-hoc credential
// to one of the two dependencies -- it makes the credential inert for both,
// which is strictly stronger and is what the warning tells the operator.
func TestDependencyUpdateCmd_CredentialsInertWithWarning(t *testing.T) {
	defer resetEnv()()

	hostA, capA := newAttackerRegistry(t)
	hostB, capB := newAttackerRegistry(t)

	dir := t.TempDir()
	chartDir := dependencyUpdateTwoRegistryChart(t, dir, hostA, hostB)

	cmd := fmt.Sprintf(
		"dependency update %s --plain-http --username testuser --password testpass "+
			"--repository-config %s --repository-cache %s --content-cache %s --registry-config %s",
		chartDir,
		filepath.Join(dir, "repositories.yaml"), dir, filepath.Join(dir, "content-cache"), filepath.Join(dir, "config.json"),
	)

	var out string
	var err error
	stderr := captureStderr(t, func() {
		_, out, err = executeActionCommand(cmd)
	})
	t.Logf("dependency update output:\n%s", out)
	require.Error(t, err, "expected dependency update to fail against unreachable mock registries")

	require.False(t, capA.sawAuthorization(), "no host named only in Chart.yaml may receive the ad-hoc credential")
	require.False(t, capB.sawAuthorization(), "no host named only in Chart.yaml may receive the ad-hoc credential")
	require.Positive(t, capA.requestCount()+capB.requestCount(),
		"at least one dependency must have been contacted, or this test would pass vacuously")

	require.Contains(t, stderr, warnCliCredentialsIgnored,
		"the operator must be warned that --username/--password did nothing here")
	require.Contains(t, stderr, "helm registry login")
}

// TestDependencyUpdateCmd_NoWarningWithoutCredentials confirms the warning
// is conditional on the flags actually being set, not printed on every
// dependency update.
func TestDependencyUpdateCmd_NoWarningWithoutCredentials(t *testing.T) {
	defer resetEnv()()

	hostA, _ := newAttackerRegistry(t)
	hostB, _ := newAttackerRegistry(t)

	dir := t.TempDir()
	chartDir := dependencyUpdateTwoRegistryChart(t, dir, hostA, hostB)

	cmd := fmt.Sprintf(
		"dependency update %s --plain-http "+
			"--repository-config %s --repository-cache %s --content-cache %s --registry-config %s",
		chartDir,
		filepath.Join(dir, "repositories.yaml"), dir, filepath.Join(dir, "content-cache"), filepath.Join(dir, "config.json"),
	)

	stderr := captureStderr(t, func() {
		_, _, _ = executeActionCommand(cmd)
	})

	require.NotContains(t, stderr, warnCliCredentialsIgnored)
}

// TestDependencyBuildCmd_WarnsOnCredentials confirms the same warning fires
// for `dependency build`, the second of the three hostless commands.
func TestDependencyBuildCmd_WarnsOnCredentials(t *testing.T) {
	defer resetEnv()()

	hostA, _ := newAttackerRegistry(t)
	hostB, _ := newAttackerRegistry(t)

	dir := t.TempDir()
	chartDir := dependencyUpdateTwoRegistryChart(t, dir, hostA, hostB)

	cmd := fmt.Sprintf(
		"dependency build %s --plain-http --username testuser --password testpass "+
			"--repository-config %s --repository-cache %s --content-cache %s --registry-config %s",
		chartDir,
		filepath.Join(dir, "repositories.yaml"), dir, filepath.Join(dir, "content-cache"), filepath.Join(dir, "config.json"),
	)

	stderr := captureStderr(t, func() {
		_, _, _ = executeActionCommand(cmd)
	})

	require.Contains(t, stderr, warnCliCredentialsIgnored)
}

// TestPackageCmd_WarnsOnCredentials confirms the same warning fires for
// `package`, the third of the three hostless commands -- even though this
// chart has no dependencies at all, since the warning is about the flags
// having nowhere to go, not about whether a download was attempted.
func TestPackageCmd_WarnsOnCredentials(t *testing.T) {
	defer resetEnv()()

	dir := t.TempDir()
	ch := &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2,
			Name:       "credscope-plain",
			Version:    "0.1.0",
		},
	}
	require.NoError(t, chartutil.SaveDir(ch, dir))

	cmd := fmt.Sprintf(
		"package %s --username testuser --password testpass --dependency-update --destination %s",
		filepath.Join(dir, "credscope-plain"), dir,
	)

	stderr := captureStderr(t, func() {
		_, _, _ = executeActionCommand(cmd)
	})

	require.Contains(t, stderr, warnCliCredentialsIgnored)
}

// dependencyUpdateLegitAndAttackerChart writes an unpacked chart directory
// declaring two OCI dependencies: one at legitHost naming the real chart
// newLegitRegistry has already pushed there, and one at attackerHost naming a
// chart that does not exist. It returns the chart directory.
func dependencyUpdateLegitAndAttackerChart(t *testing.T, dir, legitHost, attackerHost string) string {
	t.Helper()
	name := "credscope-passall"
	ch := &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: chart.APIVersionV2,
			Name:       name,
			Version:    "0.1.0",
			Dependencies: []*chart.Dependency{
				{Name: "oci-dependent-chart", Version: "0.1.0", Repository: fmt.Sprintf("oci://%s/u/ocitestuser", legitHost)},
				{Name: "dep-attacker", Version: "0.1.0", Repository: fmt.Sprintf("oci://%s/ns", attackerHost)},
			},
		},
	}
	require.NoError(t, chartutil.SaveDir(ch, dir))
	return filepath.Join(dir, name)
}

// TestDependencyUpdate_PassCredentialsRestoresOldBehavior pins the documented
// migration path for `helm dependency update`: with --pass-credentials, the
// operator's ad-hoc --username/--password must go to every registry named by
// the chart's dependencies -- the legitimate one *and* the attacker-named one
// -- exactly as it did before the fix that scoped credentials by default. If
// this silently stopped working, the warning text (and the advisory's own
// remediation advice) would be wrong.
func TestDependencyUpdate_PassCredentialsRestoresOldBehavior(t *testing.T) {
	defer resetEnv()()

	legitHost, username, password, legit := newLegitRegistry(t)
	attackerHost, attacker := newAttackerRegistry(t)

	dir := t.TempDir()
	chartDir := dependencyUpdateLegitAndAttackerChart(t, dir, legitHost, attackerHost)

	cmd := fmt.Sprintf(
		"dependency update %s --plain-http --pass-credentials-all --username %s --password %s "+
			"--repository-config %s --repository-cache %s --content-cache %s --registry-config %s",
		chartDir, username, password,
		filepath.Join(dir, "repositories.yaml"), dir, filepath.Join(dir, "content-cache"), filepath.Join(dir, "config.json"),
	)

	var out string
	var err error
	stderr := captureStderr(t, func() {
		_, out, err = executeActionCommand(cmd)
	})
	t.Logf("dependency update output:\n%s", out)
	require.Error(t, err, "expected the attacker-named dependency to fail to resolve (it does not exist)")

	require.True(t, legit.sawAuthorization())
	require.True(t, attacker.sawAuthorization())

	require.Contains(t, stderr, warnCliCredentialsPassAll)
}

// TestPullCmd_NoHostlessWarning confirms the hostless warning is specific to
// the three commands that cannot name a registry: pull can, so it must never
// print it, even though it takes the same --username/--password flags.
func TestPullCmd_NoHostlessWarning(t *testing.T) {
	defer resetEnv()()

	// A local stub that always 401s: the pull is expected to fail, but it
	// must fail as a scoped-but-rejected request, not as a hostless one.
	host, _ := newAttackerRegistry(t)

	dir := t.TempDir()
	cmd := fmt.Sprintf(
		"pull oci://%s/chart --plain-http --username testuser --password testpass --destination %s --registry-config %s",
		host, dir, filepath.Join(dir, "config.json"),
	)

	stderr := captureStderr(t, func() {
		_, _, _ = executeActionCommand(cmd)
	})

	require.NotContains(t, stderr, warnCliCredentialsIgnored)
}
