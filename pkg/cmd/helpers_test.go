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
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	shellwords "github.com/mattn/go-shellwords"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"helm.sh/helm/v4/internal/test"
	"helm.sh/helm/v4/internal/version"
	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/cli"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/provenance"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/repo/v1"
	"helm.sh/helm/v4/pkg/repo/v1/repotest"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
)

func testTimestamper() time.Time { return time.Unix(242085845, 0).UTC() }

func init() {
	action.Timestamper = testTimestamper

	// Pin versions so golden files don't change on Go or k8s.io/component-base bumps
	version.KubeClientVersion = func() string { return "v1.20" }
	version.GoVersion = func() string { return "go1.27.0" }
	kv, err := common.ParseKubeVersion("v1.20.0")
	if err != nil {
		panic(err)
	}
	common.DefaultCapabilities.KubeVersion = *kv
}

func runTestCmd(t *testing.T, tests []cmdTestCase) {
	t.Helper()
	for _, tt := range tests {
		for i := 0; i <= tt.repeat; i++ {
			t.Run(tt.name, func(t *testing.T) {
				defer resetEnv()()

				storage := storageFixture()
				for _, rel := range tt.rels {
					require.NoError(t, storage.Create(rel))
				}
				t.Logf("running cmd (attempt %d): %s", i+1, tt.cmd)
				_, out, err := executeActionCommandC(storage, tt.cmd)
				if tt.wantError {
					require.Error(t, err, "expected error, got success with the following output:\n%s", out)
				} else {
					require.NoError(t, err, "expected no error")
				}
				if tt.golden != "" {
					test.AssertGoldenString(t, out, tt.golden)
				}
			})
		}
	}
}

func storageFixture() *storage.Storage {
	return storage.Init(driver.NewMemory())
}

func executeActionCommandC(store *storage.Storage, cmd string) (*cobra.Command, string, error) {
	return executeActionCommandStdinC(store, nil, cmd)
}

func executeActionCommandStdinC(store *storage.Storage, in *os.File, cmd string) (*cobra.Command, string, error) {
	args, err := shellwords.Parse(cmd)
	if err != nil {
		return nil, "", err
	}

	buf := new(bytes.Buffer)

	actionConfig := &action.Configuration{
		Releases:     store,
		KubeClient:   &kubefake.PrintingKubeClient{Out: io.Discard},
		Capabilities: common.DefaultCapabilities,
	}

	root, err := newRootCmdWithConfig(actionConfig, buf, args, SetupLogging)
	if err != nil {
		return nil, "", err
	}

	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs(args)

	oldStdin := os.Stdin
	defer func() {
		os.Stdin = oldStdin
	}()

	if in != nil {
		root.SetIn(in)
		os.Stdin = in
	}

	if mem, ok := store.Driver.(*driver.Memory); ok {
		mem.SetNamespace(settings.Namespace())
	}
	c, err := root.ExecuteC()

	result := buf.String()

	return c, result, err
}

// cmdTestCase describes a test case that works with releases.
type cmdTestCase struct {
	name      string
	cmd       string
	golden    string
	wantError bool
	// Rels are the available releases at the start of the test.
	rels []*release.Release
	// Number of repeats (in case a feature was previously flaky and the test checks
	// it's now stably producing identical results). 0 means test is run exactly once.
	repeat int
}

func executeActionCommand(cmd string) (*cobra.Command, string, error) {
	return executeActionCommandC(storageFixture(), cmd)
}

func resetEnv() func() {
	origEnv := os.Environ()
	return func() {
		os.Clearenv()
		for _, pair := range origEnv {
			kv := strings.SplitN(pair, "=", 2)
			os.Setenv(kv[0], kv[1])
		}
		settings = cli.New()
	}
}

func TestCmdGetDryRunFlagStrategy(t *testing.T) {
	type testCaseExpectedLog struct {
		Level string
		Msg   string
	}
	testCases := map[string]struct {
		DryRunFlagArg    string
		IsTemplate       bool
		ExpectedStrategy action.DryRunStrategy
		ExpectedError    bool
		ExpectedLog      *testCaseExpectedLog
	}{
		"unset_value": {
			DryRunFlagArg:    "--dry-run",
			ExpectedStrategy: action.DryRunClient,
			ExpectedLog: &testCaseExpectedLog{
				Level: "WARN",
				Msg:   `--dry-run is deprecated and should be replaced with '--dry-run=client'`,
			},
		},
		"unset_special": {
			DryRunFlagArg:    "--dry-run=unset", // Special value that matches cmd.Flags("dry-run").NoOptDefVal
			ExpectedStrategy: action.DryRunClient,
			ExpectedLog: &testCaseExpectedLog{
				Level: "WARN",
				Msg:   `--dry-run is deprecated and should be replaced with '--dry-run=client'`,
			},
		},
		"none": {
			DryRunFlagArg:    "--dry-run=none",
			ExpectedStrategy: action.DryRunNone,
		},
		"client": {
			DryRunFlagArg:    "--dry-run=client",
			ExpectedStrategy: action.DryRunClient,
		},
		"server": {
			DryRunFlagArg:    "--dry-run=server",
			ExpectedStrategy: action.DryRunServer,
		},
		"bool_false": {
			DryRunFlagArg:    "--dry-run=false",
			ExpectedStrategy: action.DryRunNone,
			ExpectedLog: &testCaseExpectedLog{
				Level: "WARN",
				Msg:   `boolean '--dry-run=false' flag is deprecated and must be replaced with '--dry-run=none'`,
			},
		},
		"bool_true": {
			DryRunFlagArg:    "--dry-run=true",
			ExpectedStrategy: action.DryRunClient,
			ExpectedLog: &testCaseExpectedLog{
				Level: "WARN",
				Msg:   `boolean '--dry-run=true' flag is deprecated and must be replaced with '--dry-run=client'`,
			},
		},
		"bool_0": {
			DryRunFlagArg:    "--dry-run=0",
			ExpectedStrategy: action.DryRunNone,
			ExpectedLog: &testCaseExpectedLog{
				Level: "WARN",
				Msg:   `boolean '--dry-run=0' flag is deprecated and must be replaced with '--dry-run=none'`,
			},
		},
		"bool_1": {
			DryRunFlagArg:    "--dry-run=1",
			ExpectedStrategy: action.DryRunClient,
			ExpectedLog: &testCaseExpectedLog{
				Level: "WARN",
				Msg:   `boolean '--dry-run=1' flag is deprecated and must be replaced with '--dry-run=client'`,
			},
		},
		"invalid": {
			DryRunFlagArg: "--dry-run=invalid",
			ExpectedError: true,
		},
		"template_unset_value": {
			DryRunFlagArg:    "--dry-run",
			IsTemplate:       true,
			ExpectedStrategy: action.DryRunClient,
			ExpectedLog: &testCaseExpectedLog{
				Level: "WARN",
				Msg:   `--dry-run is deprecated and should be replaced with '--dry-run=client'`,
			},
		},
		"template_bool_false": {
			DryRunFlagArg: "--dry-run=false",
			IsTemplate:    true,
			ExpectedError: true,
		},
		"template_bool_template_true": {
			DryRunFlagArg:    "--dry-run=true",
			IsTemplate:       true,
			ExpectedStrategy: action.DryRunClient,
			ExpectedLog: &testCaseExpectedLog{
				Level: "WARN",
				Msg:   `boolean '--dry-run=true' flag is deprecated and must be replaced with '--dry-run=client'`,
			},
		},
		"template_none": {
			DryRunFlagArg: "--dry-run=none",
			IsTemplate:    true,
			ExpectedError: true,
		},
		"template_client": {
			DryRunFlagArg:    "--dry-run=client",
			IsTemplate:       true,
			ExpectedStrategy: action.DryRunClient,
		},
		"template_server": {
			DryRunFlagArg:    "--dry-run=server",
			IsTemplate:       true,
			ExpectedStrategy: action.DryRunServer,
		},
	}

	for name, tc := range testCases {
		logBuf := new(bytes.Buffer)
		logger := slog.New(slog.NewJSONHandler(logBuf, nil))
		slog.SetDefault(logger)

		cmd := &cobra.Command{
			Use: "helm",
		}
		addDryRunFlag(cmd)
		cmd.Flags().Parse([]string{"helm", tc.DryRunFlagArg})

		t.Run(name, func(t *testing.T) {
			dryRunStrategy, err := cmdGetDryRunFlagStrategy(cmd, tc.IsTemplate)
			if tc.ExpectedError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.ExpectedStrategy, dryRunStrategy)
			}

			if tc.ExpectedLog != nil {
				logResult := map[string]string{}
				require.NoError(t, json.Unmarshal(logBuf.Bytes(), &logResult))

				assert.Equal(t, tc.ExpectedLog.Level, logResult["level"])
				assert.Equal(t, tc.ExpectedLog.Msg, logResult["msg"])
			} else {
				assert.Equal(t, 0, logBuf.Len())
			}
		})
	}
}

// ociIndexRef is the repository of the index artifact that ociIndexFixture
// pushes, without the registry. It shares the namespace of the chart that the
// OCI test server pushes.
const ociIndexRef = "u/ocitestuser/index"

// ociChartArchive is the chart that the OCI test server pushes, as
// u/ocitestuser/oci-dependent-chart:0.1.0.
const ociChartArchive = "testdata/testcharts/oci-dependent-chart-0.1.0.tgz"

// ociIndexFixture starts an OCI test registry, which needs a login and is
// reached over plain HTTP. Its Run pushes u/ocitestuser/oci-dependent-chart:0.1.0.
//
// Run unpacks the chart and packages it again before it pushes it, so that the
// digest of the archive changes with every run. The fixture pushes the
// archive of the test data in its place, as a layer holds the bytes of a
// chart archive.
//
// The fixture then pushes an index artifact to u/ocitestuser/index:latest. The
// index lists that chart, with the relative URL "./oci-dependent-chart:0.1.0"
// and the digest of the archive. Its times are fixed, so that its bytes and
// the digest of the manifest that holds it are the same in every run.
//
// It returns the registry, the oci:// reference of the index, the credentials
// file of the login that Run performs, and the bytes of the index.
func ociIndexFixture(t *testing.T) (*repotest.OCIServer, string, string, []byte) {
	t.Helper()

	srv := repotest.NewTempServer(t, repotest.WithChartSourceGlob("testdata/testcharts/*.tgz*"))
	t.Cleanup(srv.Stop)

	ociSrv, err := repotest.NewOCIServer(t, srv.Root())
	require.NoError(t, err)
	ociSrv.Run(t)
	t.Cleanup(func() {
		_ = ociSrv.Shutdown(context.Background())
	})

	archive, err := os.ReadFile(ociChartArchive)
	require.NoError(t, err)
	pushed, err := ociSrv.Client.Push(archive, ociSrv.RegistryURL+"/u/ocitestuser/oci-dependent-chart:0.1.0")
	require.NoError(t, err, "pushing the chart archive of the test data")

	indexData, err := ociChartIndex(ociChartArchive)
	require.NoError(t, err)
	digest, err := provenance.DigestFile(ociChartArchive)
	require.NoError(t, err)
	require.Equal(t, "sha256:"+digest, pushed.Chart.Digest, "the index does not list the digest of the chart in the registry")
	indexRef := ociSrv.RegistryURL + "/" + ociIndexRef + ":latest"
	_, err = ociSrv.Client.PushRepositoryIndex(indexData, indexRef)
	require.NoError(t, err, "pushing the index fixture")

	return ociSrv, "oci://" + indexRef, filepath.Join(srv.Root(), "config.json"), indexData
}

// ociIndexTime is the fixed generated time of the index of ociIndexFixture,
// and the fixed creation time of its entry. With both fixed, the index has
// the same bytes in every run, so that pushing it gives the same digest.
var ociIndexTime = time.Date(2026, time.December, 9, 0, 0, 0, 0, time.UTC)

// ociChartIndex returns an index.yaml that lists the chart archive at archive,
// by a relative OCI URL and with its digest, as an index generated with
// "--url oci://" does.
func ociChartIndex(archive string) ([]byte, error) {
	c, err := loader.Load(archive)
	if err != nil {
		return nil, err
	}
	digest, err := provenance.DigestFile(archive)
	if err != nil {
		return nil, err
	}
	index := repo.NewIndexFile()
	if err := index.MustAdd(c.Metadata, "", "oci://", digest); err != nil {
		return nil, err
	}
	index.Generated = ociIndexTime
	for _, versions := range index.Entries {
		for _, version := range versions {
			version.Created = ociIndexTime
		}
	}
	return yaml.Marshal(index)
}
