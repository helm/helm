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

package kube

import (
	"net/http"
	"path"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest/fake"
	cmdtesting "k8s.io/kubectl/pkg/cmd/testing"
)

func TestClientWithFieldManager(t *testing.T) {
	original := ManagedFieldsManager
	t.Cleanup(func() { ManagedFieldsManager = original })

	ManagedFieldsManager = "helm"

	c := &Client{}
	assert.Equal(t, "helm", c.managedFieldsManager(), "the package level manager is used by default")

	derived := c.WithFieldManager("my-controller")
	require.NotSame(t, c, derived, "the client must not be modified in place")

	derivedClient, ok := derived.(*Client)
	require.True(t, ok)
	assert.Equal(t, "my-controller", derivedClient.managedFieldsManager())
	assert.Equal(t, "helm", c.managedFieldsManager(), "the shared client must stay unchanged")

	assert.Equal(t, "helm", c.WithFieldManager("").(*Client).managedFieldsManager())
}

// fieldManagerRequest is a Kubernetes request captured by the fake REST client.
type fieldManagerRequest struct {
	method       string
	contentType  string
	fieldManager string
}

func newFieldManagerTestClient(t *testing.T, pods *v1.PodList) (*Client, *[]fieldManagerRequest) {
	t.Helper()

	testFactory := cmdtesting.NewTestFactory()
	t.Cleanup(testFactory.Cleanup)

	captured := &[]fieldManagerRequest{}
	testFactory.UnstructuredClient = &fake.RESTClient{
		NegotiatedSerializer: unstructuredSerializer,
		Client: fake.CreateHTTPClient(func(req *http.Request) (*http.Response, error) {
			*captured = append(*captured, fieldManagerRequest{
				method:       req.Method,
				contentType:  req.Header.Get("Content-Type"),
				fieldManager: req.URL.Query().Get("fieldManager"),
			})
			return newResponse(http.StatusOK, &pods.Items[0])
		}),
	}

	return &Client{Factory: testFactory.WithNamespace(v1.NamespaceDefault)}, captured
}

// fieldManagerPodList returns a pod that already carries a client-side apply
// managedFields entry owned by manager, so that the CSA to SSA upgrade produces
// a patch.
func fieldManagerPodList(manager string) *v1.PodList {
	pods := newPodList("whale")
	pods.Items[0].ManagedFields = []metav1.ManagedFieldsEntry{{
		Manager:    manager,
		Operation:  metav1.ManagedFieldsOperationUpdate,
		APIVersion: "v1",
		FieldsType: "FieldsV1",
		FieldsV1:   metav1.NewFieldsV1(`{"f:metadata":{"f:labels":{"f:app":{}}}}`),
	}}

	return &pods
}

// fieldManagerTargetPodList returns the pod of fieldManagerPodList with one
// more label, so that an update has something to patch.
func fieldManagerTargetPodList(manager string) *v1.PodList {
	pods := fieldManagerPodList(manager)
	pods.Items[0].Labels = map[string]string{"app": "patched"}

	return pods
}

func TestClientFieldManagerInRequests(t *testing.T) {
	original := ManagedFieldsManager
	t.Cleanup(func() { ManagedFieldsManager = original })
	ManagedFieldsManager = "helm"

	tests := []struct {
		name            string
		wantMethod      string
		wantContentType string
		run             func(t *testing.T, c *Client, original, target ResourceList)
	}{
		{
			name:       "create with client-side apply",
			wantMethod: http.MethodPost,
			run: func(t *testing.T, c *Client, _, target ResourceList) {
				t.Helper()

				_, err := c.Create(target, ClientCreateOptionServerSideApply(false, false))
				require.NoError(t, err)
			},
		},
		{
			name:            "create with server-side apply",
			wantMethod:      http.MethodPatch,
			wantContentType: "application/apply-patch+yaml",
			run: func(t *testing.T, c *Client, _, target ResourceList) {
				t.Helper()

				_, err := c.Create(target)
				require.NoError(t, err)
			},
		},
		{
			name:       "update with client-side patch",
			wantMethod: http.MethodPatch,
			run: func(t *testing.T, c *Client, original, target ResourceList) {
				t.Helper()

				_, err := c.Update(original, target, ClientUpdateOptionServerSideApply(false, false))
				require.NoError(t, err)
			},
		},
		{
			name:            "update with server-side apply",
			wantMethod:      http.MethodPatch,
			wantContentType: "application/apply-patch+yaml",
			run: func(t *testing.T, c *Client, original, target ResourceList) {
				t.Helper()

				_, err := c.Update(original, target)
				require.NoError(t, err)
			},
		},
		{
			name:       "update with force replace",
			wantMethod: http.MethodPut,
			run: func(t *testing.T, c *Client, original, target ResourceList) {
				t.Helper()

				_, err := c.Update(original, target,
					ClientUpdateOptionForceReplace(true),
					ClientUpdateOptionServerSideApply(false, false))
				require.NoError(t, err)
			},
		},
		{
			name:            "upgrade client-side field manager",
			wantMethod:      http.MethodPatch,
			wantContentType: "application/json-patch+json",
			run: func(t *testing.T, c *Client, original, target ResourceList) {
				t.Helper()

				_, err := c.Update(original, target, ClientUpdateOptionUpgradeClientSideFieldManager(true))
				require.NoError(t, err)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, override := range []string{"", "my-controller"} {
				want := override
				if want == "" {
					want = "helm"
				}

				pods := fieldManagerPodList(want)
				client, captured := newFieldManagerTestClient(t, pods)

				c := client
				if override != "" {
					c = client.WithFieldManager(override).(*Client)
				}

				originalList, err := buildResourceList(client.Factory, v1.NamespaceDefault, FieldValidationDirectiveStrict, objBody(pods), nil)
				require.NoError(t, err)
				targetList, err := buildResourceList(client.Factory, v1.NamespaceDefault, FieldValidationDirectiveStrict, objBody(fieldManagerTargetPodList(want)), nil)
				require.NoError(t, err)

				tt.run(t, c, originalList, targetList)

				mutating := 0
				matched := false
				for _, req := range *captured {
					switch req.method {
					case http.MethodPost, http.MethodPatch, http.MethodPut:
						mutating++
						assert.Equal(t, want, req.fieldManager,
							"%s %s must record %q as the field manager", req.method, req.contentType, want)
						if req.method == tt.wantMethod && (tt.wantContentType == "" || req.contentType == tt.wantContentType) {
							matched = true
						}
					}
				}

				require.NotZero(t, mutating, "expected at least one mutating request")
				assert.True(t, matched, "expected a %s %s request", tt.wantMethod, tt.wantContentType)
				assert.Equal(t, "helm", client.managedFieldsManager(), "the shared client must stay unchanged")
			}
		})
	}
}

// TestClientFieldManagerConcurrentDerivedClients runs two clients derived with
// WithFieldManager, and the client they were derived from, at the same time on
// a single source client. Every request must carry the manager of the client
// that issued it.
func TestClientFieldManagerConcurrentDerivedClients(t *testing.T) {
	original := ManagedFieldsManager
	t.Cleanup(func() { ManagedFieldsManager = original })
	ManagedFieldsManager = "helm"

	type request struct {
		method       string
		path         string
		fieldManager string
	}

	var mu sync.Mutex
	var requests []request

	runs := []struct {
		manager string
		name    string
	}{
		{manager: "first-controller", name: "first"},
		{manager: "second-controller", name: "second"},
		{manager: "", name: "third"},
	}

	// Every run gets its own fake REST client: the client-go fake records the
	// last request on the client itself, which is not safe for concurrent use.
	// The Helm clients all derive from a single source client.
	factories := make([]Factory, len(runs))
	lists := make([][2]ResourceList, len(runs))
	for i, run := range runs {
		testFactory := cmdtesting.NewTestFactory()
		t.Cleanup(testFactory.Cleanup)

		pod := newPod(run.name)
		testFactory.UnstructuredClient = &fake.RESTClient{
			NegotiatedSerializer: unstructuredSerializer,
			Client: fake.CreateHTTPClient(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				requests = append(requests, request{
					method:       req.Method,
					path:         req.URL.Path,
					fieldManager: req.URL.Query().Get("fieldManager"),
				})
				mu.Unlock()

				return newResponse(http.StatusOK, pod.DeepCopy())
			}),
		}

		factory := testFactory.WithNamespace(v1.NamespaceDefault)
		factories[i] = factory

		originalPods := newPodList(run.name)
		targetPods := newPodList(run.name)
		targetPods.Items[0].Labels = map[string]string{"app": "patched"}

		originalList, err := buildResourceList(factory, v1.NamespaceDefault, FieldValidationDirectiveStrict, objBody(&originalPods), nil)
		require.NoError(t, err)
		targetList, err := buildResourceList(factory, v1.NamespaceDefault, FieldValidationDirectiveStrict, objBody(&targetPods), nil)
		require.NoError(t, err)

		lists[i] = [2]ResourceList{originalList, targetList}
	}

	client := &Client{Factory: factories[0]}

	var wg sync.WaitGroup
	errs := make([]error, len(runs))
	for i, run := range runs {
		wg.Go(func() {
			c := client
			if run.manager != "" {
				c = client.WithFieldManager(run.manager).(*Client)
			}

			_, errs[i] = c.Update(lists[i][0], lists[i][1], ClientUpdateOptionServerSideApply(false, false))
		})
	}
	wg.Wait()

	mu.Lock()
	captured := append([]request(nil), requests...)
	mu.Unlock()

	patched := map[string][]string{}
	for _, req := range captured {
		if req.method != http.MethodPatch {
			continue
		}
		name := path.Base(req.path)
		patched[name] = append(patched[name], req.fieldManager)
	}

	for i, run := range runs {
		require.NoError(t, errs[i])

		want := run.manager
		if want == "" {
			want = "helm"
		}

		got := patched[run.name]
		require.NotEmpty(t, got, "no patch request for %s", run.name)
		for _, manager := range got {
			assert.Equal(t, want, manager, "the requests for %s must record %q as the field manager", run.name, want)
		}
	}

	assert.Len(t, patched, len(runs), "every run must patch its own resource")
	assert.Equal(t, "helm", client.managedFieldsManager(), "the source client must stay unchanged")
}

func TestClientFieldManagerOnDelete(t *testing.T) {
	original := ManagedFieldsManager
	t.Cleanup(func() { ManagedFieldsManager = original })
	ManagedFieldsManager = "helm"

	pods := newPodList("whale")
	client, captured := newFieldManagerTestClient(t, &pods)

	target, err := buildResourceList(client.Factory, v1.NamespaceDefault, FieldValidationDirectiveStrict, objBody(&pods), nil)
	require.NoError(t, err)

	_, errs := client.WithFieldManager("my-controller").(*Client).Delete(target, metav1.DeletePropagationBackground)
	require.Empty(t, errs)

	requests := *captured
	require.NotEmpty(t, requests)
	for _, req := range requests {
		assert.Equal(t, http.MethodDelete, req.method)
		assert.Empty(t, req.fieldManager, "Kubernetes does not record managedFields for deletes")
	}
}
