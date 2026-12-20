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
	"sort"
	"sync"
	"time"

	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/aggregator"
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/clusterreader"
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/collector"
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/engine"
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/event"
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/statusreaders"
	"github.com/fluxcd/cli-utils/pkg/kstatus/status"
	"github.com/fluxcd/cli-utils/pkg/kstatus/watcher"
	"github.com/fluxcd/cli-utils/pkg/object"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	watchtools "k8s.io/client-go/tools/watch"
	"k8s.io/client-go/util/watchlist"

	"helm.sh/helm/v4/internal/logging"
	helmStatusReaders "helm.sh/helm/v4/internal/statusreaders"
)

type statusWaiter struct {
	client               dynamic.Interface
	restMapper           meta.RESTMapper
	ctx                  context.Context
	watchUntilReadyCtx   context.Context
	waitCtx              context.Context
	waitWithJobsCtx      context.Context
	waitForDeleteCtx     context.Context
	readers              []engine.StatusReader
	statusComputeWorkers int
	logging.LogHolder
}

// DefaultStatusWatcherTimeout is the timeout used by the status waiter when a
// zero timeout is provided. This prevents callers from accidentally passing a
// zero value (which would immediately cancel the context) and getting
// "context deadline exceeded" errors. SDK callers can rely on this default
// when they don't set a timeout.
var DefaultStatusWatcherTimeout = 30 * time.Second

func alwaysReady(_ *unstructured.Unstructured) (*status.Result, error) {
	return &status.Result{
		Status:  status.CurrentStatus,
		Message: "Resource is current",
	}, nil
}

// getStatusWatcher returns a StatusWatcher that wraps DefaultStatusWatcher to
// scope informer List/Watch requests with a metadata.name field selector while
// preserving DefaultStatusWatcher readiness evaluation and ClusterReader lookups.
func getStatusWatcher(dynamicClient dynamic.Interface, mapper meta.RESTMapper, configure func(*watcher.DefaultStatusWatcher)) watcher.StatusWatcher {
	return &scopedStatusWatcher{
		client: dynamicClient,
		mapper: mapper,
		newWatcher: func(scopedClient dynamic.Interface) *watcher.DefaultStatusWatcher {
			sw := watcher.NewDefaultStatusWatcher(scopedClient, mapper)
			sw.ResyncPeriod = 3 * time.Minute
			// Keep ClusterReader on the unwrapped client so on-demand lookups for
			// generated child objects (e.g. Deployment -> ReplicaSet -> Pod) are
			// not restricted by the parent's metadata.name selector.
			sw.ClusterReader = &clusterreader.DynamicClusterReader{
				DynamicClient: dynamicClient,
				Mapper:        mapper,
			}
			if configure != nil {
				configure(sw)
			}
			return sw
		},
	}
}

func (w *statusWaiter) WatchUntilReady(resourceList ResourceList, timeout time.Duration) error {
	if timeout == 0 {
		timeout = DefaultStatusWatcherTimeout
	}
	ctx, cancel := w.contextWithTimeout(w.watchUntilReadyCtx, timeout)
	defer cancel()
	w.Logger().Debug("waiting for resources", "count", len(resourceList), "timeout", timeout)
	sw := getStatusWatcher(w.client, w.restMapper, func(sw *watcher.DefaultStatusWatcher) {
		sw.StatusComputeWorkers = w.statusComputeWorkers
		jobSR := helmStatusReaders.NewCustomJobStatusReader(w.restMapper)
		podSR := helmStatusReaders.NewCustomPodStatusReader(w.restMapper)
		// We don't want to wait on any other resources as watchUntilReady is only for Helm hooks.
		// If custom readers are defined they can be used as Helm hooks support any resource.
		// We put them in front since the DelegatingStatusReader uses the first reader that matches.
		genericSR := statusreaders.NewGenericStatusReader(w.restMapper, alwaysReady)

		sw.StatusReader = &statusreaders.DelegatingStatusReader{
			StatusReaders: append(w.readers, jobSR, podSR, genericSR),
		}
	})
	return w.wait(ctx, resourceList, sw)
}

func (w *statusWaiter) Wait(resourceList ResourceList, timeout time.Duration) error {
	if timeout == 0 {
		timeout = DefaultStatusWatcherTimeout
	}
	ctx, cancel := w.contextWithTimeout(w.waitCtx, timeout)
	defer cancel()
	w.Logger().Debug("waiting for resources", "count", len(resourceList), "timeout", timeout)
	sw := getStatusWatcher(w.client, w.restMapper, func(sw *watcher.DefaultStatusWatcher) {
		sw.StatusComputeWorkers = w.statusComputeWorkers
		sw.StatusReader = statusreaders.NewStatusReader(w.restMapper, w.readers...)
	})
	return w.wait(ctx, resourceList, sw)
}

func (w *statusWaiter) WaitWithJobs(resourceList ResourceList, timeout time.Duration) error {
	if timeout == 0 {
		timeout = DefaultStatusWatcherTimeout
	}
	ctx, cancel := w.contextWithTimeout(w.waitWithJobsCtx, timeout)
	defer cancel()
	w.Logger().Debug("waiting for resources", "count", len(resourceList), "timeout", timeout)
	sw := getStatusWatcher(w.client, w.restMapper, func(sw *watcher.DefaultStatusWatcher) {
		sw.StatusComputeWorkers = w.statusComputeWorkers
		newCustomJobStatusReader := helmStatusReaders.NewCustomJobStatusReader(w.restMapper)
		readers := append([]engine.StatusReader(nil), w.readers...)
		readers = append(readers, newCustomJobStatusReader)
		sw.StatusReader = statusreaders.NewStatusReader(w.restMapper, readers...)
	})
	return w.wait(ctx, resourceList, sw)
}

func (w *statusWaiter) WaitForDelete(resourceList ResourceList, timeout time.Duration) error {
	if timeout == 0 {
		timeout = DefaultStatusWatcherTimeout
	}
	ctx, cancel := w.contextWithTimeout(w.waitForDeleteCtx, timeout)
	defer cancel()
	w.Logger().Debug("waiting for resources to be deleted", "count", len(resourceList), "timeout", timeout)
	sw := getStatusWatcher(w.client, w.restMapper, nil)
	return w.waitForDelete(ctx, resourceList, sw)
}

func (w *statusWaiter) waitForDelete(ctx context.Context, resourceList ResourceList, sw watcher.StatusWatcher) error {
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	resources := []object.ObjMetadata{}
	for _, resource := range resourceList {
		obj, err := object.RuntimeToObjMeta(resource.Object)
		if err != nil {
			return err
		}
		resources = append(resources, obj)
	}
	eventCh := sw.Watch(cancelCtx, resources, watcher.Options{
		RESTScopeStrategy: watcher.RESTScopeNamespace,
	})
	statusCollector := collector.NewResourceStatusCollector(resources)
	done := statusCollector.ListenWithObserver(eventCh, statusObserver(cancel, status.NotFoundStatus, w.Logger()))
	<-done

	if statusCollector.Error != nil {
		return statusCollector.Error
	}

	errs := []error{}
	for _, id := range resources {
		rs := statusCollector.ResourceStatuses[id]
		if rs.Status == status.NotFoundStatus || rs.Status == status.UnknownStatus {
			continue
		}
		errs = append(errs, fmt.Errorf("resource %s/%s/%s still exists. status: %s, message: %s",
			rs.Identifier.GroupKind.Kind, rs.Identifier.Namespace, rs.Identifier.Name, rs.Status, rs.Message))
	}
	if err := ctx.Err(); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

type resourceNamespaceKey struct {
	resource  schema.GroupVersionResource
	namespace string
}

type targetScopeKey struct {
	gk        schema.GroupKind
	namespace string
}

// scopedStatusWatcher partitions watched objects so each DefaultStatusWatcher
// batch has at most one object per (GroupKind, Namespace) (or GroupKind when
// root-scoped). That allows the underlying informer List/Watch calls to include
// a metadata.name field selector without changing readiness semantics.
type scopedStatusWatcher struct {
	client     dynamic.Interface
	mapper     meta.RESTMapper
	newWatcher func(dynamic.Interface) *watcher.DefaultStatusWatcher
}

func (w *scopedStatusWatcher) Watch(ctx context.Context, ids object.ObjMetadataSet, opts watcher.Options) <-chan event.Event {
	rootScoped := isRootScoped(ids, opts.RESTScopeStrategy)
	batches := partitionWatchTargets(ids, rootScoped)
	if len(batches) <= 1 {
		var batch object.ObjMetadataSet
		if len(batches) == 1 {
			batch = batches[0]
		}
		return w.newBatchWatcher(batch, rootScoped).Watch(ctx, batch, opts)
	}

	out := make(chan event.Event)
	var wg sync.WaitGroup
	wg.Add(len(batches))
	for _, batch := range batches {
		ch := w.newBatchWatcher(batch, rootScoped).Watch(ctx, batch, opts)
		go func() {
			defer wg.Done()
			for ev := range ch {
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	go func() {
		wg.Wait()
		close(out)
	}()

	return out
}

func isRootScoped(ids object.ObjMetadataSet, strategy watcher.RESTScopeStrategy) bool {
	if strategy == watcher.RESTScopeRoot {
		return true
	}
	if strategy == watcher.RESTScopeNamespace || len(ids) <= 1 {
		return false
	}
	firstNS := ids[0].Namespace
	for _, id := range ids[1:] {
		if id.Namespace != firstNS {
			return true
		}
	}
	return false
}

func partitionWatchTargets(ids object.ObjMetadataSet, rootScoped bool) []object.ObjMetadataSet {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[object.ObjMetadata]struct{}, len(ids))
	nextBatch := make(map[targetScopeKey]int, len(ids))
	var batches []object.ObjMetadataSet
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		ns := id.Namespace
		if rootScoped {
			ns = ""
		}
		key := targetScopeKey{gk: id.GroupKind, namespace: ns}
		idx := nextBatch[key]
		nextBatch[key] = idx + 1
		if idx == len(batches) {
			batches = append(batches, nil)
		}
		batches[idx] = append(batches[idx], id)
	}
	return batches
}

func (w *scopedStatusWatcher) newBatchWatcher(batch object.ObjMetadataSet, rootScoped bool) *watcher.DefaultStatusWatcher {
	if w.client == nil || w.mapper == nil || len(batch) == 0 {
		return w.newWatcher(w.client)
	}
	selectors := make(map[resourceNamespaceKey]string, len(batch))
	for _, id := range batch {
		mapping, err := w.mapper.RESTMapping(id.GroupKind)
		if err != nil {
			continue
		}
		ns := id.Namespace
		if rootScoped {
			ns = ""
		}
		selectors[resourceNamespaceKey{resource: mapping.Resource, namespace: ns}] = id.Name
	}
	if len(selectors) == 0 {
		return w.newWatcher(w.client)
	}
	return w.newWatcher(&fieldSelectorDynamicClient{
		Interface: w.client,
		selectors: selectors,
	})
}

type fieldSelectorDynamicClient struct {
	dynamic.Interface
	selectors map[resourceNamespaceKey]string
}

func (c *fieldSelectorDynamicClient) Resource(resource schema.GroupVersionResource) dynamic.NamespaceableResourceInterface {
	return &fieldSelectorNamespaceableResource{
		NamespaceableResourceInterface: c.Interface.Resource(resource),
		gvr:                            resource,
		selectors:                      c.selectors,
	}
}

// IsWatchListSemanticsUnSupported preserves client-go's WatchList feature
// detection (e.g. for dynamicfake clients in tests) through the wrapper.
func (c *fieldSelectorDynamicClient) IsWatchListSemanticsUnSupported() bool {
	return watchlist.DoesClientNotSupportWatchListSemantics(c.Interface)
}

type fieldSelectorNamespaceableResource struct {
	dynamic.NamespaceableResourceInterface
	gvr       schema.GroupVersionResource
	selectors map[resourceNamespaceKey]string
}

func (r *fieldSelectorNamespaceableResource) Namespace(ns string) dynamic.ResourceInterface {
	return &fieldSelectorResource{
		ResourceInterface: r.NamespaceableResourceInterface.Namespace(ns),
		key:               resourceNamespaceKey{resource: r.gvr, namespace: ns},
		selectors:         r.selectors,
	}
}

func (r *fieldSelectorNamespaceableResource) List(ctx context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	if name, ok := r.selectors[resourceNamespaceKey{resource: r.gvr, namespace: ""}]; ok {
		opts = withNameFieldSelector(opts, name)
	}
	return r.NamespaceableResourceInterface.List(ctx, opts)
}

func (r *fieldSelectorNamespaceableResource) Watch(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
	if name, ok := r.selectors[resourceNamespaceKey{resource: r.gvr, namespace: ""}]; ok {
		opts = withNameFieldSelector(opts, name)
	}
	return r.NamespaceableResourceInterface.Watch(ctx, opts)
}

type fieldSelectorResource struct {
	dynamic.ResourceInterface
	key       resourceNamespaceKey
	selectors map[resourceNamespaceKey]string
}

func (r *fieldSelectorResource) List(ctx context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	if name, ok := r.selectors[r.key]; ok {
		opts = withNameFieldSelector(opts, name)
	}
	return r.ResourceInterface.List(ctx, opts)
}

func (r *fieldSelectorResource) Watch(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
	if name, ok := r.selectors[r.key]; ok {
		opts = withNameFieldSelector(opts, name)
	}
	return r.ResourceInterface.Watch(ctx, opts)
}

func withNameFieldSelector(opts metav1.ListOptions, name string) metav1.ListOptions {
	sel := fields.OneTermEqualSelector("metadata.name", name).String()
	if opts.FieldSelector == "" {
		opts.FieldSelector = sel
		return opts
	}
	opts.FieldSelector += "," + sel
	return opts
}

func (w *statusWaiter) wait(ctx context.Context, resourceList ResourceList, sw watcher.StatusWatcher) error {
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	resources := []object.ObjMetadata{}
	for _, resource := range resourceList {
		if value, ok := AsVersioned(resource).(*appsv1.Deployment); ok && value.Spec.Paused {
			continue
		}
		obj, err := object.RuntimeToObjMeta(resource.Object)
		if err != nil {
			return err
		}
		resources = append(resources, obj)
	}

	eventCh := sw.Watch(cancelCtx, resources, watcher.Options{
		RESTScopeStrategy: watcher.RESTScopeNamespace,
	})
	statusCollector := collector.NewResourceStatusCollector(resources)
	done := statusCollector.ListenWithObserver(eventCh, statusObserver(cancel, status.CurrentStatus, w.Logger()))
	<-done

	if statusCollector.Error != nil {
		return statusCollector.Error
	}

	errs := []error{}
	for _, id := range resources {
		rs := statusCollector.ResourceStatuses[id]
		if rs.Status == status.CurrentStatus {
			continue
		}
		errs = append(errs, fmt.Errorf("resource %s/%s/%s not ready. status: %s, message: %s",
			rs.Identifier.GroupKind.Kind, rs.Identifier.Namespace, rs.Identifier.Name, rs.Status, rs.Message))
	}
	if err := ctx.Err(); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

func (w *statusWaiter) contextWithTimeout(methodCtx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if methodCtx == nil {
		methodCtx = w.ctx
	}
	return contextWithTimeout(methodCtx, timeout)
}

func contextWithTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return watchtools.ContextWithOptionalTimeout(ctx, timeout)
}

func statusObserver(cancel context.CancelFunc, desired status.Status, logger *slog.Logger) collector.ObserverFunc {
	return func(statusCollector *collector.ResourceStatusCollector, _ event.Event) {
		var rss []*event.ResourceStatus
		var nonDesiredResources []*event.ResourceStatus
		for _, rs := range statusCollector.ResourceStatuses {
			if rs == nil {
				continue
			}
			// If a resource is already deleted before waiting has started, it will show as unknown.
			// This check ensures we don't wait forever for a resource that is already deleted.
			if rs.Status == status.UnknownStatus && desired == status.NotFoundStatus {
				continue
			}
			// Failed is a terminal state. This check ensures we don't wait forever for a resource
			// that has already failed, as intervention is required to resolve the failure.
			if rs.Status == status.FailedStatus && desired == status.CurrentStatus {
				continue
			}
			rss = append(rss, rs)
			if rs.Status != desired {
				nonDesiredResources = append(nonDesiredResources, rs)
			}
		}

		if aggregator.AggregateStatus(rss, desired) == desired {
			logger.Debug("all resources achieved desired status", "desiredStatus", desired, "resourceCount", len(rss))
			cancel()
			return
		}

		if len(nonDesiredResources) > 0 {
			// Log a single resource so the user knows what they're waiting for without an overwhelming amount of output
			sort.Slice(nonDesiredResources, func(i, j int) bool {
				return nonDesiredResources[i].Identifier.Name < nonDesiredResources[j].Identifier.Name
			})
			first := nonDesiredResources[0]
			logger.Debug("waiting for resource", "namespace", first.Identifier.Namespace, "name", first.Identifier.Name, "kind", first.Identifier.GroupKind.Kind, "expectedStatus", desired, "actualStatus", first.Status)
		}
	}
}

type hookOnlyWaiter struct {
	sw *statusWaiter
}

func (w *hookOnlyWaiter) WatchUntilReady(resourceList ResourceList, timeout time.Duration) error {
	return w.sw.WatchUntilReady(resourceList, timeout)
}

func (w *hookOnlyWaiter) Wait(_ ResourceList, _ time.Duration) error {
	return nil
}

func (w *hookOnlyWaiter) WaitWithJobs(_ ResourceList, _ time.Duration) error {
	return nil
}

func (w *hookOnlyWaiter) WaitForDelete(_ ResourceList, _ time.Duration) error {
	return nil
}
