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
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/engine"
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/event"
	"github.com/fluxcd/cli-utils/pkg/kstatus/status"
	"github.com/fluxcd/cli-utils/pkg/kstatus/watcher"
	"github.com/fluxcd/cli-utils/pkg/object"
	"github.com/fluxcd/cli-utils/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/kubectl/pkg/scheme"
)

var podCurrentManifest = `
apiVersion: v1
kind: Pod
metadata:
  name: current-pod
  namespace: ns
status:
  conditions:
  - type: Ready
    status: "True"
  phase: Running
`

var podNoStatusManifest = `
apiVersion: v1
kind: Pod
metadata:
  name: in-progress-pod
  namespace: ns
`

var jobNoStatusManifest = `
apiVersion: batch/v1
kind: Job
metadata:
   name: test
   namespace: qual
   generation: 1
`

var jobReadyManifest = `
apiVersion: batch/v1
kind: Job
metadata:
  name: ready-not-complete
  namespace: default
  generation: 1
status:
  startTime: 2025-02-06T16:34:20-05:00
  active: 1
  ready: 1
`

var jobCompleteManifest = `
apiVersion: batch/v1
kind: Job
metadata:
   name: test
   namespace: qual
   generation: 1
status:
   succeeded: 1
   active: 0
   conditions:
    - type: Complete
      status: "True"
`

var jobFailedManifest = `
apiVersion: batch/v1
kind: Job
metadata:
  name: failed-job
  namespace: default
  generation: 1
status:
  failed: 1
  active: 0
  conditions:
  - type: Failed
    status: "True"
    reason: BackoffLimitExceeded
    message: "Job has reached the specified backoff limit"
`

var podCompleteManifest = `
apiVersion: v1
kind: Pod
metadata:
  name: good-pod
  namespace: ns
status:
  phase: Succeeded
`

var pausedDeploymentManifest = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: paused
  namespace: ns-1
  generation: 1
spec:
  paused: true
  replicas: 1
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
        image: nginx:1.19.6
        ports:
        - containerPort: 80
`

var notReadyDeploymentManifest = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: not-ready
  namespace: ns-1
  generation: 1
spec:
  replicas: 1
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
        image: nginx:1.19.6
        ports:
        - containerPort: 80
`

var podNamespace1Manifest = `
apiVersion: v1
kind: Pod
metadata:
  name: pod-ns1
  namespace: namespace-1
status:
  conditions:
  - type: Ready
    status: "True"
  phase: Running
`

var podNamespace2Manifest = `
apiVersion: v1
kind: Pod
metadata:
  name: pod-ns2
  namespace: namespace-2
status:
  conditions:
  - type: Ready
    status: "True"
  phase: Running
`

var podNamespace1NoStatusManifest = `
apiVersion: v1
kind: Pod
metadata:
  name: pod-ns1
  namespace: namespace-1
`

var jobNamespace1CompleteManifest = `
apiVersion: batch/v1
kind: Job
metadata:
  name: job-ns1
  namespace: namespace-1
  generation: 1
status:
  succeeded: 1
  active: 0
  conditions:
  - type: Complete
    status: "True"
`

var podNamespace2SucceededManifest = `
apiVersion: v1
kind: Pod
metadata:
  name: pod-ns2
  namespace: namespace-2
status:
  phase: Succeeded
`

var clusterRoleManifest = `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: test-cluster-role
rules:
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["get", "list"]
`

var namespaceManifest = `
apiVersion: v1
kind: Namespace
metadata:
  name: test-namespace
`

var hookPodManifest = `
apiVersion: v1
kind: Pod
metadata:
  name: pre-upgrade-hook
  namespace: ns
  annotations:
    "helm.sh/hook": pre-upgrade
    "helm.sh/hook-delete-policy": before-hook-creation
`

func getGVR(t *testing.T, mapper meta.RESTMapper, obj *unstructured.Unstructured) schema.GroupVersionResource {
	t.Helper()
	gvk := obj.GroupVersionKind()
	mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	require.NoError(t, err)
	return mapping.Resource
}

func getRuntimeObjFromManifests(t *testing.T, manifests []string) []runtime.Object {
	t.Helper()
	objects := []runtime.Object{}
	for _, manifest := range manifests {
		m := make(map[string]any)
		require.NoError(t, yaml.Unmarshal([]byte(manifest), &m))
		resource := &unstructured.Unstructured{Object: m}
		objects = append(objects, resource)
	}
	return objects
}

func getResourceListFromRuntimeObjs(t *testing.T, c *Client, objs []runtime.Object) ResourceList {
	t.Helper()
	resourceList := ResourceList{}
	for _, obj := range objs {
		list, err := c.Build(objBody(obj), false)
		require.NoError(t, err)
		resourceList = append(resourceList, list...)
	}
	return resourceList
}

func TestStatusWaitForDelete(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name              string
		manifestsToCreate []string
		manifestsToDelete []string
		expectErrs        []string
	}{
		{
			name:              "wait for pod to be deleted",
			manifestsToCreate: []string{podCurrentManifest},
			manifestsToDelete: []string{podCurrentManifest},
			expectErrs:        nil,
		},
		{
			name:              "error when not all objects are deleted",
			manifestsToCreate: []string{jobCompleteManifest, podCurrentManifest},
			manifestsToDelete: []string{jobCompleteManifest},
			expectErrs:        []string{"resource Pod/ns/current-pod still exists. status: Current", "context deadline exceeded"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			timeout := time.Second
			timeUntilPodDelete := time.Millisecond * 500
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
			)
			statusWaiter := statusWaiter{
				restMapper: fakeMapper,
				client:     fakeClient,
			}
			statusWaiter.SetLogger(slog.Default().Handler())
			objsToCreate := getRuntimeObjFromManifests(t, tt.manifestsToCreate)
			for _, objToCreate := range objsToCreate {
				u := objToCreate.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}
			objsToDelete := getRuntimeObjFromManifests(t, tt.manifestsToDelete)
			for _, objToDelete := range objsToDelete {
				u := objToDelete.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				go func(gvr schema.GroupVersionResource, u *unstructured.Unstructured) {
					time.Sleep(timeUntilPodDelete)
					assert.NoError(t, fakeClient.Tracker().Delete(gvr, u.GetNamespace(), u.GetName()))
				}(gvr, u)
			}
			resourceList := getResourceListFromRuntimeObjs(t, c, objsToCreate)
			err := statusWaiter.WaitForDelete(resourceList, timeout)
			if tt.expectErrs != nil {
				require.Error(t, err)
				for _, expectedErrStr := range tt.expectErrs {
					require.ErrorContains(t, err, expectedErrStr)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestStatusWaitForDeleteNonExistentObject(t *testing.T) {
	t.Parallel()
	c := newTestClient(t)
	timeout := time.Second
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
	fakeMapper := testutil.NewFakeRESTMapper(
		v1.SchemeGroupVersion.WithKind("Pod"),
	)
	statusWaiter := statusWaiter{
		restMapper: fakeMapper,
		client:     fakeClient,
	}
	statusWaiter.SetLogger(slog.Default().Handler())
	// Don't create the object to test that the wait for delete works when the object doesn't exist
	objManifest := getRuntimeObjFromManifests(t, []string{podCurrentManifest})
	resourceList := getResourceListFromRuntimeObjs(t, c, objManifest)
	assert.NoError(t, statusWaiter.WaitForDelete(resourceList, timeout))
}

// scriptedStatusWatcher emits a fixed sequence of events, then keeps the event
// channel open until the watch context is cancelled. It pins down orderings
// that are racy with the real DefaultStatusWatcher, such as the informer
// initialization window where the Sync event is delivered while every watched
// resource still reports UnknownStatus.
type scriptedStatusWatcher struct {
	events []event.Event
	// delay holds the events back, as an informer's initial list does.
	delay time.Duration
}

func (s *scriptedStatusWatcher) Watch(ctx context.Context, _ object.ObjMetadataSet, _ watcher.Options) <-chan event.Event {
	ch := make(chan event.Event)
	go func() {
		defer close(ch)
		if s.delay > 0 {
			select {
			case <-time.After(s.delay):
			case <-ctx.Done():
				return
			}
		}
		for _, e := range s.events {
			ch <- e
		}
		<-ctx.Done()
	}()
	return ch
}

// failingRESTMapper fails every REST mapping with err.
type failingRESTMapper struct {
	meta.RESTMapper
	err error
}

func (m failingRESTMapper) RESTMapping(schema.GroupKind, ...string) (*meta.RESTMapping, error) {
	return nil, m.err
}

// TestStatusWaitForDeleteInformerSync deterministically covers the informer
// initialization window at the root of #32261: every watched resource reports
// UnknownStatus until the watcher's caches sync, and the Sync event can be
// delivered before any real status event. An Unknown-only (or empty, once
// Unknown is filtered) status set must not complete a delete wait for
// resources that still exist, while a resource that is genuinely absent must
// still complete promptly (#32214). The Sync event also never arrives while an
// informer keeps retrying a failed initial list, so resources that are gone
// must complete without it, and one that still exists must not. A kind with no
// REST mapping, such as one whose CRD was deleted with it, counts as gone, but
// any other lookup or mapping error, Forbidden included, does not. The first
// lookup round covers waits with no events at all, and a timer recheck retries
// failed lookups.
func TestStatusWaitForDeleteInformerSync(t *testing.T) {
	t.Parallel()
	timeout := time.Second
	current := func(id object.ObjMetadata) event.Event {
		return event.Event{
			Type: event.ResourceUpdateEvent,
			Resource: &event.ResourceStatus{
				Identifier: id,
				Status:     status.CurrentStatus,
				Message:    "Resource is current",
			},
		}
	}
	notFound := func(id object.ObjMetadata) event.Event {
		return event.Event{
			Type: event.ResourceUpdateEvent,
			Resource: &event.ResourceStatus{
				Identifier: id,
				Status:     status.NotFoundStatus,
			},
		}
	}
	tests := []struct {
		name         string
		createObject bool
		// unsynced is a second resource whose informer never reports, as
		// when it keeps retrying a failed initial list.
		unsynced         string
		createUnsynced   bool
		unmappedUnsynced bool
		getErr           error
		mapErr           error
		failFirstGet     bool
		recheck          time.Duration
		delay            time.Duration
		events           func(id object.ObjMetadata) []event.Event
		expectErrs       []string
		expectPrompt     bool
		// expectGets, when set, is the exact number of live lookups.
		expectGets int
	}{
		{
			name:         "existing resource with all statuses Unknown at sync does not complete",
			createObject: true,
			events: func(_ object.ObjMetadata) []event.Event {
				return []event.Event{{Type: event.SyncEvent}}
			},
			expectErrs: []string{"resource Pod/ns/current-pod not confirmed deleted. status: Unknown", "context deadline exceeded"},
		},
		{
			name:         "status event delivered after sync does not complete",
			createObject: true,
			events: func(id object.ObjMetadata) []event.Event {
				return []event.Event{{Type: event.SyncEvent}, current(id)}
			},
			expectErrs: []string{"resource Pod/ns/current-pod still exists. status: Current", "context deadline exceeded"},
		},
		{
			name: "resource absent from the cluster completes promptly at sync",
			events: func(_ object.ObjMetadata) []event.Event {
				return []event.Event{{Type: event.SyncEvent}}
			},
			expectPrompt: true,
		},
		{
			name:   "lookup errors do not confirm deletion",
			getErr: errors.New("transient apiserver error"),
			events: func(_ object.ObjMetadata) []event.Event {
				return []event.Event{{Type: event.SyncEvent}}
			},
			expectErrs: []string{"resource Pod/ns/current-pod not confirmed deleted. status: Unknown, last lookup error: transient apiserver error", "context deadline exceeded"},
		},
		{
			name:   "forbidden lookups do not confirm deletion",
			getErr: apierrors.NewForbidden(v1.Resource("pods"), "current-pod", errors.New("access denied")),
			events: func(_ object.ObjMetadata) []event.Event {
				return []event.Event{{Type: event.SyncEvent}}
			},
			expectErrs: []string{`resource Pod/ns/current-pod not confirmed deleted. status: Unknown, last lookup error: pods "current-pod" is forbidden`, "context deadline exceeded"},
		},
		{
			name:   "mapping errors do not confirm deletion",
			mapErr: errors.New("discovery unavailable"),
			events: func(_ object.ObjMetadata) []event.Event {
				return []event.Event{{Type: event.SyncEvent}}
			},
			expectErrs: []string{"resource Pod/ns/current-pod not confirmed deleted. status: Unknown, last lookup error: discovery unavailable", "context deadline exceeded"},
		},
		{
			name: "resource reported NotFound completes promptly without the Sync event",
			events: func(id object.ObjMetadata) []event.Event {
				return []event.Event{notFound(id)}
			},
			expectPrompt: true,
		},
		{
			name:     "absent resource behind an unsynced informer completes promptly",
			unsynced: jobNoStatusManifest,
			events: func(id object.ObjMetadata) []event.Event {
				return []event.Event{notFound(id)}
			},
			expectPrompt: true,
		},
		{
			name:           "existing resource behind an unsynced informer does not complete",
			unsynced:       jobNoStatusManifest,
			createUnsynced: true,
			events: func(id object.ObjMetadata) []event.Event {
				return []event.Event{notFound(id)}
			},
			expectErrs: []string{"resource Job/qual/test not confirmed deleted. status: Unknown", "context deadline exceeded"},
		},
		{
			name:             "resource whose kind has no REST mapping completes promptly",
			unsynced:         jobNoStatusManifest,
			unmappedUnsynced: true,
			events: func(_ object.ObjMetadata) []event.Event {
				return []event.Event{{Type: event.SyncEvent}}
			},
			expectPrompt: true,
		},
		{
			name:           "lookups stop at the first resource that still exists",
			createObject:   true,
			unsynced:       jobNoStatusManifest,
			createUnsynced: true,
			events: func(_ object.ObjMetadata) []event.Event {
				return []event.Event{{Type: event.SyncEvent}}
			},
			expectErrs: []string{"resource Pod/ns/current-pod not confirmed deleted. status: Unknown", "resource Job/qual/test not confirmed deleted. status: Unknown", "context deadline exceeded"},
			expectGets: 1,
		},
		{
			// The pod is confirmed absent while Unknown, then reported again
			// while the job is still being deleted.
			name:           "resource reported again after it was confirmed absent does not complete",
			unsynced:       jobNoStatusManifest,
			createUnsynced: true,
			delay:          300 * time.Millisecond,
			events: func(id object.ObjMetadata) []event.Event {
				jobID := object.ObjMetadata{Namespace: "qual", Name: "test", GroupKind: schema.GroupKind{Group: "batch", Kind: "Job"}}
				return []event.Event{current(id), notFound(jobID)}
			},
			expectErrs: []string{"resource Pod/ns/current-pod still exists. status: Current", "context deadline exceeded"},
		},
		{
			name: "absent resource completes without any watcher event",
			events: func(_ object.ObjMetadata) []event.Event {
				return nil
			},
			recheck:      time.Hour,
			expectPrompt: true,
		},
		{
			name:         "existing resource with no watcher event does not complete on a recheck",
			createObject: true,
			events: func(_ object.ObjMetadata) []event.Event {
				return nil
			},
			recheck:    50 * time.Millisecond,
			expectErrs: []string{"resource Pod/ns/current-pod not confirmed deleted. status: Unknown", "context deadline exceeded"},
		},
		{
			name:         "failed lookup is retried on a recheck",
			failFirstGet: true,
			events: func(_ object.ObjMetadata) []event.Event {
				return []event.Event{{Type: event.SyncEvent}}
			},
			recheck:      50 * time.Millisecond,
			expectPrompt: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			kinds := []schema.GroupVersionKind{v1.SchemeGroupVersion.WithKind("Pod")}
			if !tt.unmappedUnsynced {
				kinds = append(kinds, batchv1.SchemeGroupVersion.WithKind("Job"))
			}
			fakeMapper := testutil.NewFakeRESTMapper(kinds...)
			statusWaiter := statusWaiter{
				restMapper:            fakeMapper,
				client:                fakeClient,
				deleteRecheckInterval: tt.recheck,
			}
			if tt.mapErr != nil {
				statusWaiter.restMapper = failingRESTMapper{RESTMapper: fakeMapper, err: tt.mapErr}
			}
			statusWaiter.SetLogger(slog.Default().Handler())
			manifests := []string{podCurrentManifest}
			if tt.unsynced != "" {
				manifests = append(manifests, tt.unsynced)
			}
			objs := getRuntimeObjFromManifests(t, manifests)
			u := objs[0].(*unstructured.Unstructured)
			if tt.createObject {
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}
			if tt.createUnsynced {
				other := objs[1].(*unstructured.Unstructured)
				require.NoError(t, fakeClient.Tracker().Create(getGVR(t, fakeMapper, other), other, other.GetNamespace()))
			}
			if tt.getErr != nil {
				fakeClient.PrependReactor("get", "pods", func(_ clienttesting.Action) (bool, runtime.Object, error) {
					return true, nil, tt.getErr
				})
			}
			if tt.failFirstGet {
				var gets atomic.Int32
				fakeClient.PrependReactor("get", "pods", func(_ clienttesting.Action) (bool, runtime.Object, error) {
					if gets.Add(1) == 1 {
						return true, nil, errors.New("transient apiserver error")
					}
					return false, nil, nil
				})
			}
			id, err := object.RuntimeToObjMeta(u)
			require.NoError(t, err)
			sw := &scriptedStatusWatcher{events: tt.events(id), delay: tt.delay}
			resourceList := getResourceListFromRuntimeObjs(t, c, objs)

			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			start := time.Now()
			err = statusWaiter.waitForDelete(ctx, resourceList, sw)
			elapsed := time.Since(start)

			if tt.expectErrs != nil {
				require.Error(t, err)
				for _, expectedErrStr := range tt.expectErrs {
					require.ErrorContains(t, err, expectedErrStr)
				}
				// The wait must run until the deadline instead of completing
				// while a resource is not confirmed gone.
				assert.GreaterOrEqual(t, elapsed, timeout/2, "delete wait completed while a resource was not confirmed gone")
			} else {
				require.NoError(t, err)
			}
			if tt.expectPrompt {
				assert.Less(t, elapsed, timeout/2, "delete wait for absent resources should complete well before the timeout")
			}
			if tt.expectGets > 0 {
				gets := 0
				for _, action := range fakeClient.Actions() {
					if action.GetVerb() == "get" {
						gets++
					}
				}
				assert.Equal(t, tt.expectGets, gets, "lookups should stop at the first resource that still exists")
			}
		})
	}
}

// TestStatusWaitForDeleteAlreadyDeletedHookReturnsPromptly covers the #32214
// acceptance criterion for fixing #32261: a hook object that was already
// deleted (e.g. via the before-hook-creation delete policy) never receives a
// status event, because the watcher never emits one for an object absent from
// its initial LIST. The wait must still complete promptly rather than block
// until the timeout, which is the regression that got the previous fix
// (#32081) reverted.
func TestStatusWaitForDeleteAlreadyDeletedHookReturnsPromptly(t *testing.T) {
	t.Parallel()
	c := newTestClient(t)
	// The timeout is deliberately generous: the reverted #32081 made this
	// scenario block for the entire timeout, so completion well before this
	// timeout is what separates correct behavior from the regression.
	timeout := time.Second * 60
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
	fakeMapper := testutil.NewFakeRESTMapper(
		v1.SchemeGroupVersion.WithKind("Pod"),
	)
	statusWaiter := statusWaiter{
		restMapper: fakeMapper,
		client:     fakeClient,
	}
	statusWaiter.SetLogger(slog.Default().Handler())
	// The hook object is intentionally never created: it was already deleted
	// before the wait started, so it is absent from the watcher's initial LIST
	// and stays UnknownStatus for the entire watch.
	objManifest := getRuntimeObjFromManifests(t, []string{hookPodManifest})
	resourceList := getResourceListFromRuntimeObjs(t, c, objManifest)

	errCh := make(chan error, 1)
	go func() {
		errCh <- statusWaiter.WaitForDelete(resourceList, timeout)
	}()
	select {
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(time.Second * 10):
		t.Fatal("WaitForDelete blocked on an already-deleted hook object; it must return promptly instead of waiting out the timeout")
	}
}

func TestStatusWait(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		objManifests  []string
		expectErrStrs []string
		waitForJobs   bool
	}{
		{
			name:          "Job is not complete",
			objManifests:  []string{jobNoStatusManifest},
			expectErrStrs: []string{"resource Job/qual/test not ready. status: InProgress", "context deadline exceeded"},
			waitForJobs:   true,
		},
		{
			name:          "Job is ready but not complete",
			objManifests:  []string{jobReadyManifest},
			expectErrStrs: nil,
			waitForJobs:   false,
		},
		{
			name:         "Pod is ready",
			objManifests: []string{podCurrentManifest},
		},
		{
			name:          "one of the pods never becomes ready",
			objManifests:  []string{podNoStatusManifest, podCurrentManifest},
			expectErrStrs: []string{"resource Pod/ns/in-progress-pod not ready. status: InProgress", "context deadline exceeded"},
		},
		{
			name:         "paused deployment passes",
			objManifests: []string{pausedDeploymentManifest},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				appsv1.SchemeGroupVersion.WithKind("Deployment"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
			)
			statusWaiter := statusWaiter{
				client:     fakeClient,
				restMapper: fakeMapper,
			}
			statusWaiter.SetLogger(slog.Default().Handler())
			objs := getRuntimeObjFromManifests(t, tt.objManifests)
			for _, obj := range objs {
				u := obj.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}
			resourceList := getResourceListFromRuntimeObjs(t, c, objs)
			err := statusWaiter.Wait(resourceList, time.Second*3)
			if tt.expectErrStrs != nil {
				require.Error(t, err)
				for _, expectedErrStr := range tt.expectErrStrs {
					require.ErrorContains(t, err, expectedErrStr)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestWaitForJobComplete(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		objManifests  []string
		expectErrStrs []string
	}{
		{
			name:         "Job is complete",
			objManifests: []string{jobCompleteManifest},
		},
		{
			name:          "Job is not ready",
			objManifests:  []string{jobNoStatusManifest},
			expectErrStrs: []string{"resource Job/qual/test not ready. status: InProgress", "context deadline exceeded"},
		},
		{
			name:          "Job is ready but not complete",
			objManifests:  []string{jobReadyManifest},
			expectErrStrs: []string{"resource Job/default/ready-not-complete not ready. status: InProgress", "context deadline exceeded"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				batchv1.SchemeGroupVersion.WithKind("Job"),
			)
			statusWaiter := statusWaiter{
				client:     fakeClient,
				restMapper: fakeMapper,
			}
			statusWaiter.SetLogger(slog.Default().Handler())
			objs := getRuntimeObjFromManifests(t, tt.objManifests)
			for _, obj := range objs {
				u := obj.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}
			resourceList := getResourceListFromRuntimeObjs(t, c, objs)
			err := statusWaiter.WaitWithJobs(resourceList, time.Second*3)
			if tt.expectErrStrs != nil {
				require.Error(t, err)
				for _, expectedErrStr := range tt.expectErrStrs {
					require.ErrorContains(t, err, expectedErrStr)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestWatchForReady(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		objManifests  []string
		expectErrStrs []string
	}{
		{
			name:         "succeeds if pod and job are complete",
			objManifests: []string{jobCompleteManifest, podCompleteManifest},
		},
		{
			name:         "succeeds when a resource that's not a pod or job is not ready",
			objManifests: []string{notReadyDeploymentManifest},
		},
		{
			name:          "Fails if job is not complete",
			objManifests:  []string{jobReadyManifest},
			expectErrStrs: []string{"resource Job/default/ready-not-complete not ready. status: InProgress", "context deadline exceeded"},
		},
		{
			name:          "Fails if pod is not complete",
			objManifests:  []string{podCurrentManifest},
			expectErrStrs: []string{"resource Pod/ns/current-pod not ready. status: InProgress", "context deadline exceeded"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				appsv1.SchemeGroupVersion.WithKind("Deployment"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
			)
			statusWaiter := statusWaiter{
				client:     fakeClient,
				restMapper: fakeMapper,
			}
			statusWaiter.SetLogger(slog.Default().Handler())
			objs := getRuntimeObjFromManifests(t, tt.objManifests)
			for _, obj := range objs {
				u := obj.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}
			resourceList := getResourceListFromRuntimeObjs(t, c, objs)
			err := statusWaiter.WatchUntilReady(resourceList, time.Second*3)
			if tt.expectErrStrs != nil {
				require.Error(t, err)
				for _, expectedErrStr := range tt.expectErrStrs {
					require.ErrorContains(t, err, expectedErrStr)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestStatusWaitMultipleNamespaces(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		objManifests  []string
		expectErrStrs []string
		testFunc      func(*statusWaiter, ResourceList, time.Duration) error
	}{
		{
			name:         "pods in multiple namespaces",
			objManifests: []string{podNamespace1Manifest, podNamespace2Manifest},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:         "hooks in multiple namespaces",
			objManifests: []string{jobNamespace1CompleteManifest, podNamespace2SucceededManifest},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.WatchUntilReady(rl, timeout)
			},
		},
		{
			name:          "error when resource not ready in one namespace",
			objManifests:  []string{podNamespace1NoStatusManifest, podNamespace2Manifest},
			expectErrStrs: []string{"resource Pod/namespace-1/pod-ns1 not ready. status: InProgress", "context deadline exceeded"},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:         "delete resources in multiple namespaces",
			objManifests: []string{podNamespace1Manifest, podNamespace2Manifest},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.WaitForDelete(rl, timeout)
			},
		},
		{
			name:         "cluster-scoped resources work correctly with unrestricted permissions",
			objManifests: []string{podNamespace1Manifest, clusterRoleManifest},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:         "namespace-scoped and cluster-scoped resources work together",
			objManifests: []string{podNamespace1Manifest, podNamespace2Manifest, clusterRoleManifest},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:         "delete cluster-scoped resources works correctly",
			objManifests: []string{podNamespace1Manifest, namespaceManifest},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.WaitForDelete(rl, timeout)
			},
		},
		{
			name:         "watch cluster-scoped resources works correctly",
			objManifests: []string{clusterRoleManifest},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.WatchUntilReady(rl, timeout)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
				schema.GroupVersion{Group: "rbac.authorization.k8s.io", Version: "v1"}.WithKind("ClusterRole"),
				v1.SchemeGroupVersion.WithKind("Namespace"),
			)
			sw := statusWaiter{
				client:     fakeClient,
				restMapper: fakeMapper,
			}
			sw.SetLogger(slog.Default().Handler())
			objs := getRuntimeObjFromManifests(t, tt.objManifests)
			for _, obj := range objs {
				u := obj.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}

			if strings.Contains(tt.name, "delete") {
				timeUntilDelete := time.Millisecond * 500
				for _, obj := range objs {
					u := obj.(*unstructured.Unstructured)
					gvr := getGVR(t, fakeMapper, u)
					go func(gvr schema.GroupVersionResource, u *unstructured.Unstructured) {
						time.Sleep(timeUntilDelete)
						assert.NoError(t, fakeClient.Tracker().Delete(gvr, u.GetNamespace(), u.GetName()))
					}(gvr, u)
				}
			}

			resourceList := getResourceListFromRuntimeObjs(t, c, objs)
			err := tt.testFunc(&sw, resourceList, time.Second*3)
			if tt.expectErrStrs != nil {
				require.Error(t, err)
				for _, expectedErrStr := range tt.expectErrStrs {
					require.ErrorContains(t, err, expectedErrStr)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// restrictedClientConfig holds the configuration for RBAC simulation on a fake dynamic client
type restrictedClientConfig struct {
	allowedNamespaces          map[string]bool
	clusterScopedListAttempted bool
}

// setupRestrictedClient configures a fake dynamic client to simulate RBAC restrictions
// by using PrependReactor and PrependWatchReactor to intercept list/watch operations.
func setupRestrictedClient(fakeClient *dynamicfake.FakeDynamicClient, allowedNamespaces []string) *restrictedClientConfig {
	allowed := make(map[string]bool)
	for _, ns := range allowedNamespaces {
		allowed[ns] = true
	}
	config := &restrictedClientConfig{
		allowedNamespaces: allowed,
	}

	// Intercept list operations
	fakeClient.PrependReactor("list", "*", func(action clienttesting.Action) (bool, runtime.Object, error) {
		listAction := action.(clienttesting.ListAction)
		ns := listAction.GetNamespace()
		if ns == "" {
			// Cluster-scoped list
			config.clusterScopedListAttempted = true
			return true, nil, apierrors.NewForbidden(
				action.GetResource().GroupResource(),
				"",
				errors.New("user does not have cluster-wide LIST permissions for cluster-scoped resources"),
			)
		}
		if !config.allowedNamespaces[ns] {
			return true, nil, apierrors.NewForbidden(
				action.GetResource().GroupResource(),
				"",
				fmt.Errorf("user does not have LIST permissions in namespace %q", ns),
			)
		}
		// Fall through to the default handler
		return false, nil, nil
	})

	// Intercept watch operations
	fakeClient.PrependWatchReactor("*", func(action clienttesting.Action) (bool, watch.Interface, error) {
		watchAction := action.(clienttesting.WatchAction)
		ns := watchAction.GetNamespace()
		if ns == "" {
			// Cluster-scoped watch
			config.clusterScopedListAttempted = true
			return true, nil, apierrors.NewForbidden(
				action.GetResource().GroupResource(),
				"",
				errors.New("user does not have cluster-wide WATCH permissions for cluster-scoped resources"),
			)
		}
		if !config.allowedNamespaces[ns] {
			return true, nil, apierrors.NewForbidden(
				action.GetResource().GroupResource(),
				"",
				fmt.Errorf("user does not have WATCH permissions in namespace %q", ns),
			)
		}
		// Fall through to the default handler
		return false, nil, nil
	})

	return config
}

func TestStatusWaitRestrictedRBAC(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name              string
		objManifests      []string
		allowedNamespaces []string
		expectErrs        []error
		testFunc          func(*statusWaiter, ResourceList, time.Duration) error
	}{
		{
			name:              "pods in multiple namespaces with namespace permissions",
			objManifests:      []string{podNamespace1Manifest, podNamespace2Manifest},
			allowedNamespaces: []string{"namespace-1", "namespace-2"},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:              "delete pods in multiple namespaces with namespace permissions",
			objManifests:      []string{podNamespace1Manifest, podNamespace2Manifest},
			allowedNamespaces: []string{"namespace-1", "namespace-2"},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.WaitForDelete(rl, timeout)
			},
		},
		{
			name:              "hooks in multiple namespaces with namespace permissions",
			objManifests:      []string{jobNamespace1CompleteManifest, podNamespace2SucceededManifest},
			allowedNamespaces: []string{"namespace-1", "namespace-2"},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.WatchUntilReady(rl, timeout)
			},
		},
		{
			name:              "error when cluster-scoped resource included",
			objManifests:      []string{podNamespace1Manifest, clusterRoleManifest},
			allowedNamespaces: []string{"namespace-1"},
			expectErrs:        []error{errors.New("user does not have cluster-wide LIST permissions for cluster-scoped resources")},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:              "error when deleting cluster-scoped resource",
			objManifests:      []string{podNamespace1Manifest, namespaceManifest},
			allowedNamespaces: []string{"namespace-1"},
			expectErrs:        []error{errors.New("user does not have cluster-wide LIST permissions for cluster-scoped resources")},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.WaitForDelete(rl, timeout)
			},
		},
		{
			name:              "error when accessing disallowed namespace",
			objManifests:      []string{podNamespace1Manifest, podNamespace2Manifest},
			allowedNamespaces: []string{"namespace-1"},
			expectErrs:        []error{fmt.Errorf("user does not have LIST permissions in namespace %q", "namespace-2")},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			baseFakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
				schema.GroupVersion{Group: "rbac.authorization.k8s.io", Version: "v1"}.WithKind("ClusterRole"),
				v1.SchemeGroupVersion.WithKind("Namespace"),
			)
			restrictedConfig := setupRestrictedClient(baseFakeClient, tt.allowedNamespaces)
			sw := statusWaiter{
				client:     baseFakeClient,
				restMapper: fakeMapper,
			}
			sw.SetLogger(slog.Default().Handler())
			objs := getRuntimeObjFromManifests(t, tt.objManifests)
			for _, obj := range objs {
				u := obj.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, baseFakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}

			if strings.Contains(tt.name, "delet") {
				timeUntilDelete := time.Millisecond * 500
				for _, obj := range objs {
					u := obj.(*unstructured.Unstructured)
					gvr := getGVR(t, fakeMapper, u)
					go func(gvr schema.GroupVersionResource, u *unstructured.Unstructured) {
						time.Sleep(timeUntilDelete)
						assert.NoError(t, baseFakeClient.Tracker().Delete(gvr, u.GetNamespace(), u.GetName()))
					}(gvr, u)
				}
			}

			resourceList := getResourceListFromRuntimeObjs(t, c, objs)
			err := tt.testFunc(&sw, resourceList, time.Second*3)
			if tt.expectErrs != nil {
				require.Error(t, err)
				for _, expectedErr := range tt.expectErrs {
					require.ErrorContains(t, err, expectedErr.Error())
				}
			} else {
				require.NoError(t, err)
				assert.False(t, restrictedConfig.clusterScopedListAttempted)
			}
		})
	}
}

func TestStatusWaitMixedResources(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name              string
		objManifests      []string
		allowedNamespaces []string
		expectErrs        []error
		testFunc          func(*statusWaiter, ResourceList, time.Duration) error
	}{
		{
			name:              "wait succeeds with namespace-scoped resources only",
			objManifests:      []string{podNamespace1Manifest, podNamespace2Manifest},
			allowedNamespaces: []string{"namespace-1", "namespace-2"},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:              "wait fails when cluster-scoped resource included",
			objManifests:      []string{podNamespace1Manifest, clusterRoleManifest},
			allowedNamespaces: []string{"namespace-1"},
			expectErrs:        []error{errors.New("user does not have cluster-wide LIST permissions for cluster-scoped resources")},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:              "waitForDelete fails when cluster-scoped resource included",
			objManifests:      []string{podNamespace1Manifest, clusterRoleManifest},
			allowedNamespaces: []string{"namespace-1"},
			expectErrs:        []error{errors.New("user does not have cluster-wide LIST permissions for cluster-scoped resources")},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.WaitForDelete(rl, timeout)
			},
		},
		{
			name:              "wait fails when namespace resource included",
			objManifests:      []string{podNamespace1Manifest, namespaceManifest},
			allowedNamespaces: []string{"namespace-1"},
			expectErrs:        []error{errors.New("user does not have cluster-wide LIST permissions for cluster-scoped resources")},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:              "error when accessing disallowed namespace",
			objManifests:      []string{podNamespace1Manifest, podNamespace2Manifest},
			allowedNamespaces: []string{"namespace-1"},
			expectErrs:        []error{fmt.Errorf("user does not have LIST permissions in namespace %q", "namespace-2")},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			baseFakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
				schema.GroupVersion{Group: "rbac.authorization.k8s.io", Version: "v1"}.WithKind("ClusterRole"),
				v1.SchemeGroupVersion.WithKind("Namespace"),
			)
			restrictedConfig := setupRestrictedClient(baseFakeClient, tt.allowedNamespaces)
			sw := statusWaiter{
				client:     baseFakeClient,
				restMapper: fakeMapper,
			}
			sw.SetLogger(slog.Default().Handler())
			objs := getRuntimeObjFromManifests(t, tt.objManifests)
			for _, obj := range objs {
				u := obj.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, baseFakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}

			if strings.Contains(tt.name, "delet") {
				timeUntilDelete := time.Millisecond * 500
				for _, obj := range objs {
					u := obj.(*unstructured.Unstructured)
					gvr := getGVR(t, fakeMapper, u)
					go func(gvr schema.GroupVersionResource, u *unstructured.Unstructured) {
						time.Sleep(timeUntilDelete)
						assert.NoError(t, baseFakeClient.Tracker().Delete(gvr, u.GetNamespace(), u.GetName()))
					}(gvr, u)
				}
			}

			resourceList := getResourceListFromRuntimeObjs(t, c, objs)
			err := tt.testFunc(&sw, resourceList, time.Second*3)
			if tt.expectErrs != nil {
				require.Error(t, err)
				for _, expectedErr := range tt.expectErrs {
					require.ErrorContains(t, err, expectedErr.Error())
				}
			} else {
				require.NoError(t, err)
				assert.False(t, restrictedConfig.clusterScopedListAttempted)
			}
		})
	}
}

// mockStatusReader is a custom status reader for testing that tracks when it's used
// and returns a configurable status for resources it supports.
type mockStatusReader struct {
	supportedGK schema.GroupKind
	status      status.Status
	callCount   atomic.Int32
}

func (m *mockStatusReader) Supports(gk schema.GroupKind) bool {
	return gk == m.supportedGK
}

func (m *mockStatusReader) ReadStatus(_ context.Context, _ engine.ClusterReader, id object.ObjMetadata) (*event.ResourceStatus, error) {
	m.callCount.Add(1)
	return &event.ResourceStatus{
		Identifier: id,
		Status:     m.status,
		Message:    "mock status reader",
	}, nil
}

func (m *mockStatusReader) ReadStatusForObject(_ context.Context, _ engine.ClusterReader, u *unstructured.Unstructured) (*event.ResourceStatus, error) {
	m.callCount.Add(1)
	id := object.ObjMetadata{
		Namespace: u.GetNamespace(),
		Name:      u.GetName(),
		GroupKind: u.GroupVersionKind().GroupKind(),
	}
	return &event.ResourceStatus{
		Identifier: id,
		Status:     m.status,
		Message:    "mock status reader",
	}, nil
}

func TestStatusWaitWithCustomReaders(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		objManifests  []string
		customReader  *mockStatusReader
		expectErrStrs []string
	}{
		{
			name:         "custom reader makes pod immediately current",
			objManifests: []string{podNoStatusManifest},
			customReader: &mockStatusReader{
				supportedGK: v1.SchemeGroupVersion.WithKind("Pod").GroupKind(),
				status:      status.CurrentStatus,
			},
		},
		{
			name:         "custom reader returns in-progress status",
			objManifests: []string{podCurrentManifest},
			customReader: &mockStatusReader{
				supportedGK: v1.SchemeGroupVersion.WithKind("Pod").GroupKind(),
				status:      status.InProgressStatus,
			},
			expectErrStrs: []string{"resource Pod/ns/current-pod not ready. status: InProgress", "context deadline exceeded"},
		},
		{
			name:         "custom reader for different resource type is not used",
			objManifests: []string{podCurrentManifest},
			customReader: &mockStatusReader{
				supportedGK: batchv1.SchemeGroupVersion.WithKind("Job").GroupKind(),
				status:      status.InProgressStatus,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
			)
			statusWaiter := statusWaiter{
				client:     fakeClient,
				restMapper: fakeMapper,
				readers:    []engine.StatusReader{tt.customReader},
			}
			objs := getRuntimeObjFromManifests(t, tt.objManifests)
			for _, obj := range objs {
				u := obj.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}
			resourceList := getResourceListFromRuntimeObjs(t, c, objs)
			err := statusWaiter.Wait(resourceList, time.Second*3)
			if tt.expectErrStrs != nil {
				require.Error(t, err)
				for _, expectedErrStr := range tt.expectErrStrs {
					require.ErrorContains(t, err, expectedErrStr)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestStatusWaitWithJobsAndCustomReaders(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		objManifests []string
		customReader *mockStatusReader
		expectErrs   []error
	}{
		{
			name:         "custom reader makes job immediately current",
			objManifests: []string{jobNoStatusManifest},
			customReader: &mockStatusReader{
				supportedGK: batchv1.SchemeGroupVersion.WithKind("Job").GroupKind(),
				status:      status.CurrentStatus,
			},
			expectErrs: nil,
		},
		{
			name:         "custom reader for pod works with WaitWithJobs",
			objManifests: []string{podNoStatusManifest},
			customReader: &mockStatusReader{
				supportedGK: v1.SchemeGroupVersion.WithKind("Pod").GroupKind(),
				status:      status.CurrentStatus,
			},
			expectErrs: nil,
		},
		{
			name:         "built-in job reader is still appended after custom readers",
			objManifests: []string{jobCompleteManifest},
			customReader: &mockStatusReader{
				supportedGK: v1.SchemeGroupVersion.WithKind("Pod").GroupKind(),
				status:      status.CurrentStatus,
			},
			expectErrs: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
			)
			statusWaiter := statusWaiter{
				client:     fakeClient,
				restMapper: fakeMapper,
				readers:    []engine.StatusReader{tt.customReader},
			}
			objs := getRuntimeObjFromManifests(t, tt.objManifests)
			for _, obj := range objs {
				u := obj.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}
			resourceList := getResourceListFromRuntimeObjs(t, c, objs)
			err := statusWaiter.WaitWithJobs(resourceList, time.Second*3)
			if tt.expectErrs != nil {
				assert.EqualError(t, err, errors.Join(tt.expectErrs...).Error())
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestStatusWaitWithFailedResources(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		objManifests  []string
		customReader  *mockStatusReader
		expectErrStrs []string
		testFunc      func(*statusWaiter, ResourceList, time.Duration) error
	}{
		{
			name:         "Wait returns error when resource has failed",
			objManifests: []string{podNoStatusManifest},
			customReader: &mockStatusReader{
				supportedGK: v1.SchemeGroupVersion.WithKind("Pod").GroupKind(),
				status:      status.FailedStatus,
			},
			expectErrStrs: []string{"resource Pod/ns/in-progress-pod not ready. status: Failed, message: mock status reader"},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:         "WaitWithJobs returns error when job has failed",
			objManifests: []string{jobFailedManifest},
			customReader: nil, // Use the built-in job status reader
			expectErrStrs: []string{
				"resource Job/default/failed-job not ready. status: Failed",
			},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.WaitWithJobs(rl, timeout)
			},
		},
		{
			name:         "Wait returns errors when multiple resources fail",
			objManifests: []string{podNoStatusManifest, podCurrentManifest},
			customReader: &mockStatusReader{
				supportedGK: v1.SchemeGroupVersion.WithKind("Pod").GroupKind(),
				status:      status.FailedStatus,
			},
			// The mock reader will make both pods return FailedStatus
			expectErrStrs: []string{
				"resource Pod/ns/in-progress-pod not ready. status: Failed, message: mock status reader",
				"resource Pod/ns/current-pod not ready. status: Failed, message: mock status reader",
			},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.Wait(rl, timeout)
			},
		},
		{
			name:         "WatchUntilReady returns error when resource has failed",
			objManifests: []string{podNoStatusManifest},
			customReader: &mockStatusReader{
				supportedGK: v1.SchemeGroupVersion.WithKind("Pod").GroupKind(),
				status:      status.FailedStatus,
			},
			// WatchUntilReady also waits for CurrentStatus, so failed resources should return error
			expectErrStrs: []string{"resource Pod/ns/in-progress-pod not ready. status: Failed, message: mock status reader"},
			testFunc: func(sw *statusWaiter, rl ResourceList, timeout time.Duration) error {
				return sw.WatchUntilReady(rl, timeout)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
			)
			var readers []engine.StatusReader
			if tt.customReader != nil {
				readers = []engine.StatusReader{tt.customReader}
			}
			sw := statusWaiter{
				client:     fakeClient,
				restMapper: fakeMapper,
				readers:    readers,
			}
			objs := getRuntimeObjFromManifests(t, tt.objManifests)
			for _, obj := range objs {
				u := obj.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}
			resourceList := getResourceListFromRuntimeObjs(t, c, objs)
			err := tt.testFunc(&sw, resourceList, time.Second*3)
			if tt.expectErrStrs != nil {
				require.Error(t, err)
				for _, expectedErrStr := range tt.expectErrStrs {
					require.ErrorContains(t, err, expectedErrStr)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestWaitOptionFunctions(t *testing.T) {
	t.Parallel()

	t.Run("WithWatchUntilReadyMethodContext sets watchUntilReadyCtx", func(t *testing.T) {
		t.Parallel()
		type contextKey struct{}
		ctx := context.WithValue(context.Background(), contextKey{}, "test")
		opts := &waitOptions{}
		WithWatchUntilReadyMethodContext(ctx)(opts)
		assert.Equal(t, ctx, opts.watchUntilReadyCtx)
	})

	t.Run("WithWaitMethodContext sets waitCtx", func(t *testing.T) {
		t.Parallel()
		type contextKey struct{}
		ctx := context.WithValue(context.Background(), contextKey{}, "test")
		opts := &waitOptions{}
		WithWaitMethodContext(ctx)(opts)
		assert.Equal(t, ctx, opts.waitCtx)
	})

	t.Run("WithWaitWithJobsMethodContext sets waitWithJobsCtx", func(t *testing.T) {
		t.Parallel()
		type contextKey struct{}
		ctx := context.WithValue(context.Background(), contextKey{}, "test")
		opts := &waitOptions{}
		WithWaitWithJobsMethodContext(ctx)(opts)
		assert.Equal(t, ctx, opts.waitWithJobsCtx)
	})

	t.Run("WithWaitForDeleteMethodContext sets waitForDeleteCtx", func(t *testing.T) {
		t.Parallel()
		type contextKey struct{}
		ctx := context.WithValue(context.Background(), contextKey{}, "test")
		opts := &waitOptions{}
		WithWaitForDeleteMethodContext(ctx)(opts)
		assert.Equal(t, ctx, opts.waitForDeleteCtx)
	})

	t.Run("WithStatusComputeWorkers sets statusComputeWorkers", func(t *testing.T) {
		t.Parallel()
		opts := &waitOptions{}
		WithStatusComputeWorkers(8)(opts)
		assert.Equal(t, 8, opts.statusComputeWorkers)
	})

	t.Run("WithStatusComputeWorkers clamps negative values to zero", func(t *testing.T) {
		t.Parallel()
		opts := &waitOptions{}
		WithStatusComputeWorkers(-1)(opts)
		assert.Equal(t, 0, opts.statusComputeWorkers,
			"negative worker counts must not propagate to the underlying watcher")
	})

	t.Run("waitOptions.statusComputeWorkers defaults to zero", func(t *testing.T) {
		t.Parallel()
		opts := &waitOptions{}
		assert.Equal(t, 0, opts.statusComputeWorkers,
			"SDK consumers must opt in to concurrent status computation")
	})
}

func TestMethodSpecificContextCancellation(t *testing.T) {
	t.Parallel()

	t.Run("WatchUntilReady uses method-specific context", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
		)

		// Create a cancelled method-specific context
		methodCtx, methodCancel := context.WithCancel(context.Background())
		methodCancel() // Cancel immediately

		sw := statusWaiter{
			client:             fakeClient,
			restMapper:         fakeMapper,
			ctx:                context.Background(), // General context is not cancelled
			watchUntilReadyCtx: methodCtx,            // Method context is cancelled
		}

		objs := getRuntimeObjFromManifests(t, []string{podCompleteManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should fail due to cancelled method context
		assert.ErrorContains(t, sw.WatchUntilReady(resourceList, time.Second*3), "context canceled")
	})

	t.Run("Wait uses method-specific context", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
		)

		// Create a cancelled method-specific context
		methodCtx, methodCancel := context.WithCancel(context.Background())
		methodCancel() // Cancel immediately

		sw := statusWaiter{
			client:     fakeClient,
			restMapper: fakeMapper,
			ctx:        context.Background(), // General context is not cancelled
			waitCtx:    methodCtx,            // Method context is cancelled
		}

		objs := getRuntimeObjFromManifests(t, []string{podCurrentManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should fail due to cancelled method context
		assert.ErrorContains(t, sw.Wait(resourceList, time.Second*3), "context canceled")
	})

	t.Run("WaitWithJobs uses method-specific context", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			batchv1.SchemeGroupVersion.WithKind("Job"),
		)

		// Create a cancelled method-specific context
		methodCtx, methodCancel := context.WithCancel(context.Background())
		methodCancel() // Cancel immediately

		sw := statusWaiter{
			client:          fakeClient,
			restMapper:      fakeMapper,
			ctx:             context.Background(), // General context is not cancelled
			waitWithJobsCtx: methodCtx,            // Method context is cancelled
		}

		objs := getRuntimeObjFromManifests(t, []string{jobCompleteManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should fail due to cancelled method context
		assert.ErrorContains(t, sw.WaitWithJobs(resourceList, time.Second*3), "context canceled")
	})

	t.Run("WaitForDelete uses method-specific context", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
		)

		// Create a cancelled method-specific context
		methodCtx, methodCancel := context.WithCancel(context.Background())
		methodCancel() // Cancel immediately

		sw := statusWaiter{
			client:           fakeClient,
			restMapper:       fakeMapper,
			ctx:              context.Background(), // General context is not cancelled
			waitForDeleteCtx: methodCtx,            // Method context is cancelled
		}

		objs := getRuntimeObjFromManifests(t, []string{podCurrentManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should fail due to cancelled method context
		assert.ErrorContains(t, sw.WaitForDelete(resourceList, time.Second*3), "context canceled")
	})
}

func TestMethodContextFallbackToGeneralContext(t *testing.T) {
	t.Parallel()

	t.Run("WatchUntilReady falls back to general context when method context is nil", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
		)

		// Create a cancelled general context
		generalCtx, generalCancel := context.WithCancel(context.Background())
		generalCancel() // Cancel immediately

		sw := statusWaiter{
			client:             fakeClient,
			restMapper:         fakeMapper,
			ctx:                generalCtx, // General context is cancelled
			watchUntilReadyCtx: nil,        // Method context is nil, should fall back
		}

		objs := getRuntimeObjFromManifests(t, []string{podCompleteManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should fail due to cancelled general context
		assert.ErrorContains(t, sw.WatchUntilReady(resourceList, time.Second*3), "context canceled")
	})

	t.Run("Wait falls back to general context when method context is nil", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
		)

		// Create a cancelled general context
		generalCtx, generalCancel := context.WithCancel(context.Background())
		generalCancel() // Cancel immediately

		sw := statusWaiter{
			client:     fakeClient,
			restMapper: fakeMapper,
			ctx:        generalCtx, // General context is cancelled
			waitCtx:    nil,        // Method context is nil, should fall back
		}

		objs := getRuntimeObjFromManifests(t, []string{podCurrentManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should fail due to cancelled general context
		assert.ErrorContains(t, sw.Wait(resourceList, time.Second*3), "context canceled")
	})

	t.Run("WaitWithJobs falls back to general context when method context is nil", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			batchv1.SchemeGroupVersion.WithKind("Job"),
		)

		// Create a cancelled general context
		generalCtx, generalCancel := context.WithCancel(context.Background())
		generalCancel() // Cancel immediately

		sw := statusWaiter{
			client:          fakeClient,
			restMapper:      fakeMapper,
			ctx:             generalCtx, // General context is cancelled
			waitWithJobsCtx: nil,        // Method context is nil, should fall back
		}

		objs := getRuntimeObjFromManifests(t, []string{jobCompleteManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should fail due to cancelled general context
		assert.ErrorContains(t, sw.WaitWithJobs(resourceList, time.Second*3), "context canceled")
	})

	t.Run("WaitForDelete falls back to general context when method context is nil", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
		)

		// Create a cancelled general context
		generalCtx, generalCancel := context.WithCancel(context.Background())
		generalCancel() // Cancel immediately

		sw := statusWaiter{
			client:           fakeClient,
			restMapper:       fakeMapper,
			ctx:              generalCtx, // General context is cancelled
			waitForDeleteCtx: nil,        // Method context is nil, should fall back
		}

		objs := getRuntimeObjFromManifests(t, []string{podCurrentManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should fail due to cancelled general context
		assert.ErrorContains(t, sw.WaitForDelete(resourceList, time.Second*3), "context canceled")
	})
}

func TestMethodContextOverridesGeneralContext(t *testing.T) {
	t.Parallel()

	t.Run("method-specific context overrides general context for WatchUntilReady", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
		)

		// General context is cancelled, but method context is not
		generalCtx, generalCancel := context.WithCancel(context.Background())
		generalCancel()

		sw := statusWaiter{
			client:             fakeClient,
			restMapper:         fakeMapper,
			ctx:                generalCtx,           // Cancelled
			watchUntilReadyCtx: context.Background(), // Not cancelled - should be used
		}

		objs := getRuntimeObjFromManifests(t, []string{podCompleteManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should succeed because method context is used and it's not cancelled
		assert.NoError(t, sw.WatchUntilReady(resourceList, time.Second*3))
	})

	t.Run("method-specific context overrides general context for Wait", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
		)

		// General context is cancelled, but method context is not
		generalCtx, generalCancel := context.WithCancel(context.Background())
		generalCancel()

		sw := statusWaiter{
			client:     fakeClient,
			restMapper: fakeMapper,
			ctx:        generalCtx,           // Cancelled
			waitCtx:    context.Background(), // Not cancelled - should be used
		}

		objs := getRuntimeObjFromManifests(t, []string{podCurrentManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should succeed because method context is used and it's not cancelled
		assert.NoError(t, sw.Wait(resourceList, time.Second*3))
	})

	t.Run("method-specific context overrides general context for WaitWithJobs", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			batchv1.SchemeGroupVersion.WithKind("Job"),
		)

		// General context is cancelled, but method context is not
		generalCtx, generalCancel := context.WithCancel(context.Background())
		generalCancel()

		sw := statusWaiter{
			client:          fakeClient,
			restMapper:      fakeMapper,
			ctx:             generalCtx,           // Cancelled
			waitWithJobsCtx: context.Background(), // Not cancelled - should be used
		}

		objs := getRuntimeObjFromManifests(t, []string{jobCompleteManifest})
		for _, obj := range objs {
			u := obj.(*unstructured.Unstructured)
			gvr := getGVR(t, fakeMapper, u)
			require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
		}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		// Should succeed because method context is used and it's not cancelled
		assert.NoError(t, sw.WaitWithJobs(resourceList, time.Second*3))
	})

	t.Run("method-specific context overrides general context for WaitForDelete", func(t *testing.T) {
		t.Parallel()
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
		)

		// General context is cancelled, but method context is not
		generalCtx, generalCancel := context.WithCancel(context.Background())
		generalCancel()

		sw := statusWaiter{
			client:           fakeClient,
			restMapper:       fakeMapper,
			ctx:              generalCtx,           // Cancelled
			waitForDeleteCtx: context.Background(), // Not cancelled - should be used
		}

		// Use a non-existent resource: WaitForDelete should return immediately since
		// the pod is already in the desired "deleted" state.
		// This also validates context selection: if generalCtx (cancelled) were
		// incorrectly used instead of waitForDeleteCtx, the watch context would be
		// immediately cancelled and the call would return a context error.
		objs := getRuntimeObjFromManifests(t, []string{podCurrentManifest})
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)
		// Should succeed because method context is used and it's not cancelled
		assert.NoError(t, sw.WaitForDelete(resourceList, time.Second))
	})
}

func TestWatchUntilReadyWithCustomReaders(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		objManifests  []string
		customReader  *mockStatusReader
		expectErrStrs []string
	}{
		{
			name:         "custom reader makes job immediately current for hooks",
			objManifests: []string{jobNoStatusManifest},
			customReader: &mockStatusReader{
				supportedGK: batchv1.SchemeGroupVersion.WithKind("Job").GroupKind(),
				status:      status.CurrentStatus,
			},
		},
		{
			name:         "custom reader makes pod immediately current for hooks",
			objManifests: []string{podCurrentManifest},
			customReader: &mockStatusReader{
				supportedGK: v1.SchemeGroupVersion.WithKind("Pod").GroupKind(),
				status:      status.CurrentStatus,
			},
		},
		{
			name:         "custom reader takes precedence over built-in pod reader",
			objManifests: []string{podCompleteManifest},
			customReader: &mockStatusReader{
				supportedGK: v1.SchemeGroupVersion.WithKind("Pod").GroupKind(),
				status:      status.InProgressStatus,
			},
			expectErrStrs: []string{"resource Pod/ns/good-pod not ready. status: InProgress", "context deadline exceeded"},
		},
		{
			name:         "custom reader takes precedence over built-in job reader",
			objManifests: []string{jobCompleteManifest},
			customReader: &mockStatusReader{
				supportedGK: batchv1.SchemeGroupVersion.WithKind("Job").GroupKind(),
				status:      status.InProgressStatus,
			},
			expectErrStrs: []string{"resource Job/qual/test not ready. status: InProgress", "context deadline exceeded"},
		},
		{
			name:         "custom reader for different resource type does not affect pods",
			objManifests: []string{podCompleteManifest},
			customReader: &mockStatusReader{
				supportedGK: batchv1.SchemeGroupVersion.WithKind("Job").GroupKind(),
				status:      status.InProgressStatus,
			},
		},
		{
			name:         "built-in readers still work when custom reader does not match",
			objManifests: []string{jobCompleteManifest},
			customReader: &mockStatusReader{
				supportedGK: v1.SchemeGroupVersion.WithKind("Pod").GroupKind(),
				status:      status.InProgressStatus,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
			)
			statusWaiter := statusWaiter{
				client:     fakeClient,
				restMapper: fakeMapper,
				readers:    []engine.StatusReader{tt.customReader},
			}
			objs := getRuntimeObjFromManifests(t, tt.objManifests)
			for _, obj := range objs {
				u := obj.(*unstructured.Unstructured)
				gvr := getGVR(t, fakeMapper, u)
				require.NoError(t, fakeClient.Tracker().Create(gvr, u, u.GetNamespace()))
			}
			resourceList := getResourceListFromRuntimeObjs(t, c, objs)
			err := statusWaiter.WatchUntilReady(resourceList, time.Second*3)
			if tt.expectErrStrs != nil {
				require.Error(t, err)
				for _, expectedErrStr := range tt.expectErrStrs {
					require.ErrorContains(t, err, expectedErrStr)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestStatusWaitForDeleteLookupsDoNotBlockEvents covers the cost of confirming
// deletions with live lookups. cli-utils calls the collector's observer on the
// goroutine that processes watcher events and documents that the callback must
// return quickly, so a lookup made from there holds up every other resource:
// an event that would complete the wait waits for the API call to finish. A
// resource that keeps reporting Unknown is also never confirmed, so looking it
// up per event turns watcher churn into one API call each.
func TestStatusWaitForDeleteLookupsDoNotBlockEvents(t *testing.T) {
	t.Parallel()
	notFound := func(id object.ObjMetadata) event.Event {
		return event.Event{
			Type: event.ResourceUpdateEvent,
			Resource: &event.ResourceStatus{
				Identifier: id,
				Status:     status.NotFoundStatus,
			},
		}
	}

	t.Run("an event completing the wait is not queued behind a slow lookup", func(t *testing.T) {
		t.Parallel()
		timeout := 10 * time.Second
		lookupDelay := 2 * time.Second
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
			batchv1.SchemeGroupVersion.WithKind("Job"),
		)
		fakeClient.PrependReactor("get", "jobs", func(_ clienttesting.Action) (bool, runtime.Object, error) {
			time.Sleep(lookupDelay)
			return false, nil, nil
		})
		statusWaiter := statusWaiter{restMapper: fakeMapper, client: fakeClient}
		statusWaiter.SetLogger(slog.Default().Handler())
		// Neither object is created: both were deleted before the wait started.
		objs := getRuntimeObjFromManifests(t, []string{podCurrentManifest, jobNoStatusManifest})
		podID, err := object.RuntimeToObjMeta(objs[0].(*unstructured.Unstructured))
		require.NoError(t, err)
		jobID, err := object.RuntimeToObjMeta(objs[1].(*unstructured.Unstructured))
		require.NoError(t, err)
		sw := &scriptedStatusWatcher{events: []event.Event{notFound(podID), notFound(jobID)}}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		start := time.Now()
		err = statusWaiter.waitForDelete(ctx, resourceList, sw)
		elapsed := time.Since(start)
		require.NoError(t, err)
		assert.Less(t, elapsed, lookupDelay/2, "the queued NotFound event completing the wait was held up by a lookup")
	})

	t.Run("a resource that keeps reporting Unknown is looked up per interval, not per event", func(t *testing.T) {
		t.Parallel()
		timeout := time.Second
		recheck := 250 * time.Millisecond
		c := newTestClient(t)
		fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
		fakeMapper := testutil.NewFakeRESTMapper(
			v1.SchemeGroupVersion.WithKind("Pod"),
			batchv1.SchemeGroupVersion.WithKind("Job"),
		)
		statusWaiter := statusWaiter{
			restMapper:            fakeMapper,
			client:                fakeClient,
			deleteRecheckInterval: recheck,
		}
		statusWaiter.SetLogger(slog.Default().Handler())
		objs := getRuntimeObjFromManifests(t, []string{podCurrentManifest, jobNoStatusManifest})
		// The pod still exists and its informer never reports it, so it stays
		// Unknown and no lookup can confirm it gone.
		pod := objs[0].(*unstructured.Unstructured)
		require.NoError(t, fakeClient.Tracker().Create(getGVR(t, fakeMapper, pod), pod, pod.GetNamespace()))
		jobID, err := object.RuntimeToObjMeta(objs[1].(*unstructured.Unstructured))
		require.NoError(t, err)
		events := make([]event.Event, 0, 200)
		for range 200 {
			events = append(events, notFound(jobID))
		}
		sw := &scriptedStatusWatcher{events: events}
		resourceList := getResourceListFromRuntimeObjs(t, c, objs)

		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		err = statusWaiter.waitForDelete(ctx, resourceList, sw)
		require.ErrorContains(t, err, "context deadline exceeded")
		gets := 0
		for _, action := range fakeClient.Actions() {
			if action.GetVerb() == "get" {
				gets++
			}
		}
		assert.LessOrEqual(t, gets, int(timeout/recheck)+1, "lookups should be bounded by the recheck interval, not by the number of events")
	})
}

// TestStatusWaitForDeleteConfirmsLastUnknownOnEvent covers a resource that was
// deleted before the wait started, so it never gets a watcher event, next to
// one still being deleted. The first lookup round stops at the resource that
// still exists, which sorts first, so the deleted one is not looked up yet.
// Once the other resource's NotFound event leaves only it holding up the wait,
// it must be looked up then rather than on the next tick.
func TestStatusWaitForDeleteConfirmsLastUnknownOnEvent(t *testing.T) {
	t.Parallel()
	timeout := 10 * time.Second
	recheck := 2 * time.Second
	tests := []struct {
		name         string
		failFirstGet bool
		maxElapsed   time.Duration
		expectGets   int
	}{
		{
			name:       "deleted resource is confirmed when the last event arrives",
			maxElapsed: recheck * 3 / 4,
			expectGets: 1,
		},
		{
			name:         "failed lookup on the last event is retried on the next tick",
			failFirstGet: true,
			maxElapsed:   recheck * 7 / 4,
			expectGets:   2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t)
			fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
			fakeMapper := testutil.NewFakeRESTMapper(
				v1.SchemeGroupVersion.WithKind("Pod"),
				batchv1.SchemeGroupVersion.WithKind("Job"),
			)
			statusWaiter := statusWaiter{
				restMapper:            fakeMapper,
				client:                fakeClient,
				deleteRecheckInterval: recheck,
			}
			statusWaiter.SetLogger(slog.Default().Handler())
			objs := getRuntimeObjFromManifests(t, []string{podCurrentManifest, jobNoStatusManifest})
			pod := objs[0].(*unstructured.Unstructured)
			require.NoError(t, fakeClient.Tracker().Create(getGVR(t, fakeMapper, pod), pod, pod.GetNamespace()))
			if tt.failFirstGet {
				var gets atomic.Int32
				fakeClient.PrependReactor("get", "jobs", func(_ clienttesting.Action) (bool, runtime.Object, error) {
					if gets.Add(1) == 1 {
						return true, nil, errors.New("transient apiserver error")
					}
					return false, nil, nil
				})
			}
			podID, err := object.RuntimeToObjMeta(pod)
			require.NoError(t, err)
			sw := &scriptedStatusWatcher{
				events: []event.Event{{
					Type: event.ResourceUpdateEvent,
					Resource: &event.ResourceStatus{
						Identifier: podID,
						Status:     status.NotFoundStatus,
					},
				}},
				delay: 300 * time.Millisecond,
			}
			resourceList := getResourceListFromRuntimeObjs(t, c, objs)

			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			start := time.Now()
			err = statusWaiter.waitForDelete(ctx, resourceList, sw)
			elapsed := time.Since(start)
			require.NoError(t, err)
			assert.Less(t, elapsed, tt.maxElapsed, "the deleted resource was not looked up when the last event left only it pending")
			gets := 0
			for _, action := range fakeClient.Actions() {
				if action.GetVerb() == "get" && action.GetResource().Resource == "jobs" {
					gets++
				}
			}
			assert.Equal(t, tt.expectGets, gets)
		})
	}
}

// TestStatusWaitForDeleteClusterScopedLookup covers a cluster-scoped resource
// whose identifier carries a namespace, as a ResourceList built by hand can.
// Its lookup must not be namespaced: the 404 from a namespaced path would
// confirm a deletion that never happened.
func TestStatusWaitForDeleteClusterScopedLookup(t *testing.T) {
	t.Parallel()
	timeout := time.Second
	fakeClient := dynamicfake.NewSimpleDynamicClient(scheme.Scheme)
	clusterRoleGVK := schema.GroupVersion{Group: "rbac.authorization.k8s.io", Version: "v1"}.WithKind("ClusterRole")
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{clusterRoleGVK.GroupVersion()})
	mapper.Add(clusterRoleGVK, meta.RESTScopeRoot)
	statusWaiter := statusWaiter{restMapper: mapper, client: fakeClient}
	statusWaiter.SetLogger(slog.Default().Handler())
	clusterRole := getRuntimeObjFromManifests(t, []string{clusterRoleManifest})[0].(*unstructured.Unstructured)
	require.NoError(t, fakeClient.Tracker().Create(getGVR(t, mapper, clusterRole), clusterRole, ""))
	withNamespace := clusterRole.DeepCopy()
	withNamespace.SetNamespace("ns")

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	start := time.Now()
	err := statusWaiter.waitForDelete(ctx, ResourceList{{Object: withNamespace}}, &scriptedStatusWatcher{})
	elapsed := time.Since(start)
	require.ErrorContains(t, err, "resource ClusterRole/ns/test-cluster-role not confirmed deleted. status: Unknown")
	require.ErrorContains(t, err, "context deadline exceeded")
	assert.GreaterOrEqual(t, elapsed, timeout/2, "delete wait completed for a cluster-scoped resource that still exists")
}
