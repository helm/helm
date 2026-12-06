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
	"log/slog"
	"runtime"
	"strings"
	"testing"
)

func TestDependencyListCmd(t *testing.T) {
	noSuchChart := cmdTestCase{
		name:      "No such chart",
		cmd:       "dependency list /no/such/chart",
		golden:    "output/dependency-list-no-chart-linux.txt",
		wantError: true,
	}

	noDependencies := cmdTestCase{
		name:   "No dependencies",
		cmd:    "dependency list testdata/testcharts/alpine",
		golden: "output/dependency-list-no-requirements-linux.txt",
	}

	if runtime.GOOS == "windows" {
		noSuchChart.golden = "output/dependency-list-no-chart-windows.txt"
		noDependencies.golden = "output/dependency-list-no-requirements-windows.txt"
	}

	tests := []cmdTestCase{
		noSuchChart,
		noDependencies,
		{
			name:   "Dependencies in chart dir",
			cmd:    "dependency list testdata/testcharts/reqtest",
			golden: "output/dependency-list.txt",
		},
		{
			name:   "Dependencies in chart archive",
			cmd:    "dependency list testdata/testcharts/reqtest-0.1.0.tgz",
			golden: "output/dependency-list-archive.txt",
		},
	}
	runTestCmd(t, tests)
}

func TestDependencyFileCompletion(t *testing.T) {
	checkFileCompletion(t, "dependency", false)
}

func TestWarnDependencyCliCredentials(t *testing.T) {
	const (
		ignoredMsg  = warnCliCredentialsIgnored
		passAllMsg  = warnCliCredentialsPassAll
		loginHint   = "helm registry login <host>"
		trustedHint = "trusted charts"
	)

	testCases := map[string]struct {
		username           string
		password           string
		passCredentialsAll bool
		// wantWarnings is the number of WARN records expected.
		wantWarnings int
		wantContains []string
		wantExcludes []string
	}{
		"no credentials": {},
		"no credentials, --pass-credentials-all is silent": {
			passCredentialsAll: true,
		},
		"username and password: credentials ignored": {
			username:     "user",
			password:     "pass",
			wantWarnings: 1,
			wantContains: []string{ignoredMsg, loginHint},
			wantExcludes: []string{passAllMsg},
		},
		"username only: credentials ignored": {
			username:     "user",
			wantWarnings: 1,
			wantContains: []string{ignoredMsg, loginHint},
			wantExcludes: []string{passAllMsg},
		},
		"password only: credentials ignored": {
			password:     "pass",
			wantWarnings: 1,
			wantContains: []string{ignoredMsg, loginHint},
			wantExcludes: []string{passAllMsg},
		},
		"username and password with --pass-credentials-all: sent everywhere": {
			username:           "user",
			password:           "pass",
			passCredentialsAll: true,
			wantWarnings:       1,
			wantContains:       []string{passAllMsg, trustedHint, loginHint},
			wantExcludes:       []string{ignoredMsg},
		},
		"username only with --pass-credentials-all: sent everywhere": {
			username:           "user",
			passCredentialsAll: true,
			wantWarnings:       1,
			wantContains:       []string{passAllMsg, trustedHint},
			wantExcludes:       []string{ignoredMsg},
		},
		"password only with --pass-credentials-all: sent everywhere": {
			password:           "pass",
			passCredentialsAll: true,
			wantWarnings:       1,
			wantContains:       []string{passAllMsg, trustedHint},
			wantExcludes:       []string{ignoredMsg},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&output, nil)))
			t.Cleanup(func() {
				slog.SetDefault(previous)
			})

			warnDependencyCliCredentials(tc.username, tc.password, tc.passCredentialsAll)

			got := output.String()
			if n := strings.Count(got, "level=WARN"); n != tc.wantWarnings {
				t.Errorf("got %d warnings, want %d; output: %q", n, tc.wantWarnings, got)
			}
			if tc.wantWarnings == 0 && got != "" {
				t.Errorf("unexpected log output: %q", got)
			}
			for _, want := range tc.wantContains {
				if !strings.Contains(got, want) {
					t.Errorf("log output %q does not contain %q", got, want)
				}
			}
			for _, unwanted := range tc.wantExcludes {
				if strings.Contains(got, unwanted) {
					t.Errorf("log output %q unexpectedly contains %q", got, unwanted)
				}
			}
			// The credential values themselves must never be logged.
			for _, secret := range []string{tc.username, tc.password} {
				if secret != "" && strings.Contains(got, "="+secret) {
					t.Errorf("log output leaks credential value %q: %q", secret, got)
				}
			}
		})
	}
}
