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
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/cli-runtime/pkg/resource"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/kube"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
)

// fieldManagerCall records the field manager of the client that performed a
// mutating call, together with the Kubernetes client the configuration held at
// that moment.
type fieldManagerCall struct {
	manager string
	shared  kube.Interface
}

// fieldManagerRecorder collects the mutating calls of the clients it is shared
// with.
type fieldManagerRecorder struct {
	mu    sync.Mutex
	calls []fieldManagerCall
}

func (r *fieldManagerRecorder) record(manager string, shared kube.Interface) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, fieldManagerCall{manager: manager, shared: shared})
}

func (r *fieldManagerRecorder) snapshot() []fieldManagerCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]fieldManagerCall(nil), r.calls...)
}

// fieldManagerKubeClient records the field manager of the client that performs
// the work. WithFieldManager returns a copy, the way kube.Client does, so the
// shared client is never modified.
type fieldManagerKubeClient struct {
	*kubefake.PrintingKubeClient

	fieldManager string
	recorder     *fieldManagerRecorder
	shared       *action.Configuration
}

func (c *fieldManagerKubeClient) WithFieldManager(name string) kube.Interface {
	derived := *c
	derived.fieldManager = name
	return &derived
}

// Build returns a single resource for a namespace manifest, so that
// --create-namespace makes install and upgrade --install reach the client with
// something to create. Every other manifest builds into an empty list, which
// keeps the fake free of the cluster lookups a real client would perform.
func (c *fieldManagerKubeClient) Build(reader io.Reader, _ bool) (kube.ResourceList, error) {
	manifest, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}

	if !strings.Contains(string(manifest), "kind: Namespace") {
		return kube.ResourceList{}, nil
	}

	object := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Namespace",
		"metadata":   map[string]any{"name": "default"},
	}}

	return kube.ResourceList{&resource.Info{
		Mapping: &meta.RESTMapping{},
		Name:    "default",
		Object:  object,
	}}, nil
}

func (c *fieldManagerKubeClient) Create(resources kube.ResourceList, options ...kube.ClientCreateOption) (*kube.Result, error) {
	c.recorder.record(c.fieldManager, c.shared.KubeClient)
	return c.PrintingKubeClient.Create(resources, options...)
}

func (c *fieldManagerKubeClient) Update(original, target kube.ResourceList, options ...kube.ClientUpdateOption) (*kube.Result, error) {
	c.recorder.record(c.fieldManager, c.shared.KubeClient)
	return c.PrintingKubeClient.Update(original, target, options...)
}

func newFieldManagerConfiguration(client *fieldManagerKubeClient, store *storage.Storage) *action.Configuration {
	cfg := &action.Configuration{
		Releases:     store,
		KubeClient:   client,
		Capabilities: common.DefaultCapabilities,
	}
	client.shared = cfg

	return cfg
}

func executeWithConfiguration(t *testing.T, cfg *action.Configuration, args ...string) (string, error) {
	t.Helper()

	buf := new(bytes.Buffer)
	root, err := newRootCmdWithConfig(cfg, buf, args, SetupLogging)
	require.NoError(t, err)

	root.SetOut(buf)
	root.SetErr(buf)
	root.SetArgs(args)

	if mem, ok := cfg.Releases.Driver.(*driver.Memory); ok {
		mem.SetNamespace(settings.Namespace())
	}

	_, err = root.ExecuteC()
	return buf.String(), err
}

func TestApplyFieldManager(t *testing.T) {
	tests := []struct {
		name        string
		manager     string
		plainClient bool
		wantErr     string
		wantDerived bool
	}{
		{
			name:    "without the flag the configuration client is kept",
			manager: "",
		},
		{
			name:        "the flag derives a client",
			manager:     "my-controller",
			wantDerived: true,
		},
		{
			name:    "invalid value",
			manager: strings.Repeat("a", 129),
			wantErr: "invalid --field-manager value",
		},
		{
			name:        "client without support",
			manager:     "my-controller",
			plainClient: true,
			wantErr:     "not supported by the configured Kubernetes client",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := &fieldManagerKubeClient{
				PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard, LogOutput: io.Discard},
				recorder:           &fieldManagerRecorder{},
			}
			cfg := newFieldManagerConfiguration(client, storageFixture())

			var configured kube.Interface = client
			if tt.plainClient {
				configured = &kubefake.PrintingKubeClient{Out: io.Discard, LogOutput: io.Discard}
				cfg.KubeClient = configured
			}

			got, err := applyFieldManager(cfg, tt.manager)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Nil(t, got)
			} else {
				require.NoError(t, err)

				if tt.wantDerived {
					derived, ok := got.(*fieldManagerKubeClient)
					require.True(t, ok)
					assert.NotSame(t, client, derived, "the client must not be modified in place")
					assert.Equal(t, tt.manager, derived.fieldManager)
				} else {
					assert.Same(t, client, got)
				}
			}

			assert.Same(t, configured, cfg.KubeClient, "the configuration must keep its own client")
			assert.Empty(t, client.fieldManager, "the shared client must never be modified")
		})
	}
}

func TestFieldManagerFlag(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		prepare func(t *testing.T, store *storage.Storage)
		wantErr string
	}{
		{
			name: "install",
			args: []string{"install", "--create-namespace", "--field-manager", "my-controller", "aeneas", "testdata/testcharts/alpine"},
		},
		{
			name: "upgrade",
			args: []string{"upgrade", "--field-manager", "my-controller", "aeneas", "testdata/testcharts/alpine"},
			prepare: func(t *testing.T, store *storage.Storage) {
				t.Helper()

				require.NoError(t, store.Create(release.Mock(&release.MockReleaseOptions{Name: "aeneas"})))
			},
		},
		{
			name: "upgrade --install",
			args: []string{"upgrade", "--install", "--create-namespace", "--field-manager", "my-controller", "aeneas", "testdata/testcharts/alpine"},
		},
		{
			name:    "invalid value",
			args:    []string{"install", "--field-manager", strings.Repeat("a", 129), "aeneas", "testdata/testcharts/alpine"},
			wantErr: "field-manager",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer resetEnv()()

			originalGlobal := kube.ManagedFieldsManager
			client := &fieldManagerKubeClient{
				PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard},
				recorder:           &fieldManagerRecorder{},
			}

			store := storageFixture()
			if tt.prepare != nil {
				tt.prepare(t, store)
			}

			cfg := newFieldManagerConfiguration(client, store)

			_, err := executeWithConfiguration(t, cfg, tt.args...)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Empty(t, client.recorder.snapshot(), "no resource must be created or updated")
			} else {
				require.NoError(t, err)

				calls := client.recorder.snapshot()
				require.NotEmpty(t, calls, "the command did not create or update any resource")
				for _, call := range calls {
					assert.Equal(t, "my-controller", call.manager, "the override must be active while the command runs")
					assert.Same(t, client, call.shared, "the configuration must keep its own client while the command runs")
				}
			}

			assert.Same(t, client, cfg.KubeClient, "the configuration must keep its own client")
			assert.Empty(t, client.fieldManager, "the shared client must never be modified")
			assert.Equal(t, originalGlobal, kube.ManagedFieldsManager, "the package level manager must not change")
		})
	}
}
