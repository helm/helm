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

package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

func TestNewLookupFunction(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1":
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				GroupVersion: "v1",
				APIResources: []metav1.APIResource{
					{Name: "pods", Namespaced: true, Kind: "Pod"},
					{Name: "pods/status", Namespaced: true, Kind: "PodStatus"},
				},
			})
		case "/apis/apps/v1":
			_ = json.NewEncoder(w).Encode(metav1.APIResourceList{
				GroupVersion: "apps/v1",
				APIResources: []metav1.APIResource{
					{Name: "deployments", Namespaced: true, Kind: "Deployment"},
				},
			})
		case "/api/v1/namespaces/default/pods/my-pod":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata": map[string]any{
					"name":      "my-pod",
					"namespace": "default",
				},
			})
		case "/api/v1/namespaces/default/pods/missing":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(metav1.Status{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
				Status:   metav1.StatusFailure,
				Message:  "pods \"missing\" not found",
				Reason:   metav1.StatusReasonNotFound,
				Code:     http.StatusNotFound,
			})
		case "/api":
			_ = json.NewEncoder(w).Encode(metav1.APIVersions{
				Versions: []string{"v1"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	lookup := NewLookupFunction(&rest.Config{Host: srv.URL})

	t.Run("unknown kind in core v1 returns error without hitting /api", func(t *testing.T) {
		mu.Lock()
		requests = nil
		mu.Unlock()

		obj, err := lookup("v1", "NoSuchKind", "default", "my-obj")
		require.ErrorContains(t, err, `resource kind "NoSuchKind" not found in group/version "v1"`)
		assert.Empty(t, obj)

		mu.Lock()
		recorded := slices.Clone(requests)
		mu.Unlock()
		assert.Equal(t, []string{"GET /api/v1"}, recorded)
	})

	t.Run("unknown kind list in core v1 returns error without hitting /api", func(t *testing.T) {
		mu.Lock()
		requests = nil
		mu.Unlock()

		obj, err := lookup("v1", "NoSuchKind", "", "")
		require.ErrorContains(t, err, `resource kind "NoSuchKind" not found in group/version "v1"`)
		assert.Empty(t, obj)

		mu.Lock()
		recorded := slices.Clone(requests)
		mu.Unlock()
		assert.Equal(t, []string{"GET /api/v1"}, recorded)
	})

	t.Run("unknown kind in named group returns error without hitting /api", func(t *testing.T) {
		mu.Lock()
		requests = nil
		mu.Unlock()

		obj, err := lookup("apps/v1", "NoSuchKind", "default", "my-deploy")
		require.ErrorContains(t, err, `resource kind "NoSuchKind" not found in group/version "apps/v1"`)
		assert.Empty(t, obj)

		mu.Lock()
		recorded := slices.Clone(requests)
		mu.Unlock()
		assert.Equal(t, []string{"GET /apis/apps/v1"}, recorded)
	})

	t.Run("subresource kind is ignored and does not hit /api", func(t *testing.T) {
		mu.Lock()
		requests = nil
		mu.Unlock()

		obj, err := lookup("v1", "PodStatus", "default", "my-pod")
		require.ErrorContains(t, err, `resource kind "PodStatus" not found in group/version "v1"`)
		assert.Empty(t, obj)

		mu.Lock()
		recorded := slices.Clone(requests)
		mu.Unlock()
		assert.Equal(t, []string{"GET /api/v1"}, recorded)
	})

	t.Run("known kind returns resource", func(t *testing.T) {
		obj, err := lookup("v1", "Pod", "default", "my-pod")
		require.NoError(t, err)
		assert.Equal(t, "Pod", obj["kind"])
	})

	t.Run("known kind with missing object returns empty map", func(t *testing.T) {
		obj, err := lookup("v1", "Pod", "default", "missing")
		require.NoError(t, err)
		assert.Empty(t, obj)
	})
}
