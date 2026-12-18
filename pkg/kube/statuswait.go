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
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/collector"
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/engine"
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/event"
	"github.com/fluxcd/cli-utils/pkg/kstatus/polling/statusreaders"
	"github.com/fluxcd/cli-utils/pkg/kstatus/status"
	"github.com/fluxcd/cli-utils/pkg/kstatus/watcher"
	"github.com/fluxcd/cli-utils/pkg/object"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	watchtools "k8s.io/client-go/tools/watch"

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
	// deleteRecheckInterval overrides defaultDeleteRecheckInterval in tests.
	deleteRecheckInterval time.Duration
	logging.LogHolder
}

// DefaultStatusWatcherTimeout is the timeout used by the status waiter when a
// zero timeout is provided. This prevents callers from accidentally passing a
// zero value (which would immediately cancel the context) and getting
// "context deadline exceeded" errors. SDK callers can rely on this default
// when they don't set a timeout.
var DefaultStatusWatcherTimeout = 30 * time.Second

// defaultDeleteRecheckInterval is how often a delete wait checks again without
// a watcher event, the same interval the legacy waiter's WaitForDelete polls at.
const defaultDeleteRecheckInterval = 2 * time.Second

func alwaysReady(_ *unstructured.Unstructured) (*status.Result, error) {
	return &status.Result{
		Status:  status.CurrentStatus,
		Message: "Resource is current",
	}, nil
}

func getStatusWatcher(dynamicClient dynamic.Interface, mapper meta.RESTMapper) *watcher.DefaultStatusWatcher {
	sw := watcher.NewDefaultStatusWatcher(dynamicClient, mapper)
	sw.ResyncPeriod = 3 * time.Minute
	return sw
}

func (w *statusWaiter) WatchUntilReady(resourceList ResourceList, timeout time.Duration) error {
	if timeout == 0 {
		timeout = DefaultStatusWatcherTimeout
	}
	ctx, cancel := w.contextWithTimeout(w.watchUntilReadyCtx, timeout)
	defer cancel()
	w.Logger().Debug("waiting for resources", "count", len(resourceList), "timeout", timeout)
	sw := getStatusWatcher(w.client, w.restMapper)
	sw.StatusComputeWorkers = w.statusComputeWorkers
	jobSR := helmStatusReaders.NewCustomJobStatusReader(w.restMapper)
	podSR := helmStatusReaders.NewCustomPodStatusReader(w.restMapper)
	// We don't want to wait on any other resources as watchUntilReady is only for Helm hooks.
	// If custom readers are defined they can be used as Helm hooks support any resource.
	// We put them in front since the DelegatingStatusReader uses the first reader that matches.
	genericSR := statusreaders.NewGenericStatusReader(w.restMapper, alwaysReady)

	sr := &statusreaders.DelegatingStatusReader{
		StatusReaders: append(w.readers, jobSR, podSR, genericSR),
	}
	sw.StatusReader = sr
	return w.wait(ctx, resourceList, sw)
}

func (w *statusWaiter) Wait(resourceList ResourceList, timeout time.Duration) error {
	if timeout == 0 {
		timeout = DefaultStatusWatcherTimeout
	}
	ctx, cancel := w.contextWithTimeout(w.waitCtx, timeout)
	defer cancel()
	w.Logger().Debug("waiting for resources", "count", len(resourceList), "timeout", timeout)
	sw := getStatusWatcher(w.client, w.restMapper)
	sw.StatusComputeWorkers = w.statusComputeWorkers
	sw.StatusReader = statusreaders.NewStatusReader(w.restMapper, w.readers...)
	return w.wait(ctx, resourceList, sw)
}

func (w *statusWaiter) WaitWithJobs(resourceList ResourceList, timeout time.Duration) error {
	if timeout == 0 {
		timeout = DefaultStatusWatcherTimeout
	}
	ctx, cancel := w.contextWithTimeout(w.waitWithJobsCtx, timeout)
	defer cancel()
	w.Logger().Debug("waiting for resources", "count", len(resourceList), "timeout", timeout)
	sw := getStatusWatcher(w.client, w.restMapper)
	sw.StatusComputeWorkers = w.statusComputeWorkers
	newCustomJobStatusReader := helmStatusReaders.NewCustomJobStatusReader(w.restMapper)
	readers := append([]engine.StatusReader(nil), w.readers...)
	readers = append(readers, newCustomJobStatusReader)
	customSR := statusreaders.NewStatusReader(w.restMapper, readers...)
	sw.StatusReader = customSR
	return w.wait(ctx, resourceList, sw)
}

func (w *statusWaiter) WaitForDelete(resourceList ResourceList, timeout time.Duration) error {
	if timeout == 0 {
		timeout = DefaultStatusWatcherTimeout
	}
	ctx, cancel := w.contextWithTimeout(w.waitForDeleteCtx, timeout)
	defer cancel()
	w.Logger().Debug("waiting for resources to be deleted", "count", len(resourceList), "timeout", timeout)
	sw := getStatusWatcher(w.client, w.restMapper)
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
	confirmed := newDeleteConfirmations()
	check := w.deleteStatusCheck(cancelCtx, cancel, confirmed)
	wake := make(chan struct{}, 1)
	done := statusCollector.ListenWithObserver(eventCh, collector.ObserverFunc(func(rsc *collector.ResourceStatusCollector, _ event.Event) {
		// The collector goroutine is the only writer and runs this callback,
		// so the map can be read without the collector's lock.
		statuses := make([]*event.ResourceStatus, 0, len(rsc.ResourceStatuses))
		for _, rs := range rsc.ResourceStatuses {
			statuses = append(statuses, rs)
		}
		if check(statuses) {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}))
	go w.confirmDeletes(cancelCtx, statusCollector, check, confirmed, wake)
	<-done

	if statusCollector.Error != nil {
		return statusCollector.Error
	}

	errs := []error{}
	for _, id := range resources {
		rs := statusCollector.ResourceStatuses[id]
		if rs.Status == status.NotFoundStatus {
			continue
		}
		// An Unknown resource only counts as deleted once a lookup confirmed it.
		if rs.Status == status.UnknownStatus {
			if confirmed.gone(id) {
				continue
			}
			err := fmt.Errorf("resource %s/%s/%s not confirmed deleted. status: %s",
				rs.Identifier.GroupKind.Kind, rs.Identifier.Namespace, rs.Identifier.Name, rs.Status)
			if lookupErr := confirmed.lookupError(id); lookupErr != nil {
				err = fmt.Errorf("%w, last lookup error: %w", err, lookupErr)
			}
			errs = append(errs, err)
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

		logFirstNonDesiredResource(logger, desired, nonDesiredResources)
	}
}

// deleteStatusCheck returns the completion check for delete waits, where the
// desired status is NotFound. It is safe to call from more than one goroutine.
//
// UnknownStatus is ambiguous on this path. While the status watcher initializes
// its informer caches, every watched resource briefly reports Unknown, so an
// Unknown-only set must not complete the wait: resources that still exist would
// be reported as deleted before a single real status event arrived (#32261).
// But a resource deleted before the watch started also stays Unknown forever,
// because the watcher never emits an event for an object absent from its
// initial LIST; waiting for a real status event would hang until the timeout
// for resources that are already gone (#32214).
//
// A resource still reporting Unknown is therefore confirmed with a live lookup
// by confirmDeletes: NotFound confirms the deletion, while anything else keeps
// the wait running. Confirmation does not wait for the watcher's Sync event,
// which never arrives while an informer keeps retrying a failed initial list.
//
// This check itself never looks anything up, so it is cheap enough to run on
// the collector's event goroutine, which cli-utils requires to return quickly.
// It reports whether only Unknown resources hold up the wait and at least one
// of them has not been looked up yet, so a lookup now could complete it.
func (w *statusWaiter) deleteStatusCheck(ctx context.Context, cancel context.CancelFunc, confirmed *deleteConfirmations) func([]*event.ResourceStatus) bool {
	desired := status.NotFoundStatus
	return func(statuses []*event.ResourceStatus) bool {
		if ctx.Err() != nil {
			return false
		}
		var rss []*event.ResourceStatus
		var nonDesiredResources []*event.ResourceStatus
		onlyUnknown, notLooked := true, false
		for _, rs := range statuses {
			if rs == nil {
				continue
			}
			if rs.Status == status.UnknownStatus && confirmed.gone(rs.Identifier) {
				continue
			}
			rss = append(rss, rs)
			if rs.Status != desired {
				nonDesiredResources = append(nonDesiredResources, rs)
				onlyUnknown = onlyUnknown && rs.Status == status.UnknownStatus
				notLooked = notLooked || (rs.Status == status.UnknownStatus && !confirmed.looked(rs.Identifier))
			}
		}

		if aggregator.AggregateStatus(rss, desired) == desired {
			w.Logger().Debug("all resources achieved desired status", "desiredStatus", desired, "resourceCount", len(rss))
			cancel()
			return false
		}

		logFirstNonDesiredResource(w.Logger(), desired, nonDesiredResources)
		return onlyUnknown && notLooked
	}
}

// deleteConfirmations records, for each resource looked up, whether the last
// live lookup confirmed it absent from the cluster and the error it hit, if
// any. Lookups happen on confirmDeletes' goroutine and the results are read by
// the collector's event goroutine, so access is guarded, but the lock is never
// held across a lookup.
type deleteConfirmations struct {
	mu      sync.Mutex
	done    map[object.ObjMetadata]bool
	lastErr map[object.ObjMetadata]error
}

func newDeleteConfirmations() *deleteConfirmations {
	return &deleteConfirmations{
		done:    map[object.ObjMetadata]bool{},
		lastErr: map[object.ObjMetadata]error{},
	}
}

func (c *deleteConfirmations) gone(id object.ObjMetadata) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.done[id]
}

func (c *deleteConfirmations) looked(id object.ObjMetadata) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.done[id]
	return ok
}

func (c *deleteConfirmations) lookupError(id object.ObjMetadata) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastErr[id]
}

func (c *deleteConfirmations) set(id object.ObjMetadata, gone bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.done[id] = gone
	c.lastErr[id] = err
}

// confirmDeletes owns the live lookups for a delete wait. It confirms once
// immediately, so resources that are already gone complete the wait without
// waiting for a tick, and then on every tick until ctx is done, so a lookup
// that failed is retried and resources that are already gone are confirmed
// even when the watcher has nothing new to report.
//
// Lookups run here, on their own goroutine and at most one round per interval,
// rather than inline on the collector's event goroutine: an event that would
// complete the wait must not sit in the queue behind an API call, and a
// resource whose informer never reports must not cost one lookup per event.
// Lookups stop at the first resource not confirmed gone, since the wait cannot
// complete while that resource is unconfirmed, so a round costs at most one
// lookup beyond those that confirm a deletion.
//
// That leaves resources after the stop unchecked until the next tick, even
// once an event leaves them as all that holds up the wait. The event goroutine
// then wakes this one for an extra round, which only looks up resources not
// looked up before and leaves repeat lookups to the ticker.
func (w *statusWaiter) confirmDeletes(ctx context.Context, statusCollector *collector.ResourceStatusCollector, check func([]*event.ResourceStatus) bool, confirmed *deleteConfirmations, wake <-chan struct{}) {
	interval := w.deleteRecheckInterval
	if interval <= 0 {
		interval = defaultDeleteRecheckInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	woken := false
	for {
		statuses := statusCollector.LatestObservation().ResourceStatuses
		for _, rs := range statuses {
			if ctx.Err() != nil {
				return
			}
			if rs == nil || rs.Status != status.UnknownStatus || confirmed.gone(rs.Identifier) {
				continue
			}
			if woken && confirmed.looked(rs.Identifier) {
				break
			}
			gone, err := w.isResourceGone(ctx, rs.Identifier)
			// A lookup cut short by the end of the wait says nothing about the resource.
			if ctx.Err() != nil {
				return
			}
			confirmed.set(rs.Identifier, gone, err)
			if !gone {
				break
			}
		}
		check(statuses)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			woken = false
		case <-wake:
			woken = true
		}
	}
}

// isResourceGone reports whether the resource is confirmed absent from the
// cluster by a live lookup, and the error that kept the lookup from telling.
// A kind with no REST mapping can't be looked up and counts as gone; a CRD
// deleted along with its CRs leaves its kind unmapped. Any other error,
// transient API errors included, reports false so the wait keeps running; the
// lookup is retried on the next round.
func (w *statusWaiter) isResourceGone(ctx context.Context, id object.ObjMetadata) (bool, error) {
	mapping, err := w.restMapper.RESTMapping(id.GroupKind)
	if meta.IsNoMatchError(err) {
		w.Logger().Debug("resource kind has no REST mapping, treating it as deleted", "namespace", id.Namespace, "name", id.Name, "kind", id.GroupKind.Kind, "error", err)
		return true, nil
	}
	if err != nil {
		w.Logger().Debug("unable to map resource to confirm deletion", "namespace", id.Namespace, "name", id.Name, "kind", id.GroupKind.Kind, "error", err)
		return false, err
	}
	// A cluster-scoped identifier can still carry a namespace when the caller
	// built the ResourceList by hand, and a namespaced path would 404.
	var client dynamic.ResourceInterface = w.client.Resource(mapping.Resource)
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		client = w.client.Resource(mapping.Resource).Namespace(id.Namespace)
	}
	_, err = client.Get(ctx, id.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		w.Logger().Debug("unable to confirm resource deletion", "namespace", id.Namespace, "name", id.Name, "kind", id.GroupKind.Kind, "error", err)
	}
	return false, err
}

// logFirstNonDesiredResource logs a single resource so the user knows what
// they're waiting for without an overwhelming amount of output
func logFirstNonDesiredResource(logger *slog.Logger, desired status.Status, nonDesiredResources []*event.ResourceStatus) {
	if len(nonDesiredResources) == 0 {
		return
	}
	sort.Slice(nonDesiredResources, func(i, j int) bool {
		return nonDesiredResources[i].Identifier.Name < nonDesiredResources[j].Identifier.Name
	})
	first := nonDesiredResources[0]
	logger.Debug("waiting for resource", "namespace", first.Identifier.Namespace, "name", first.Identifier.Name, "kind", first.Identifier.GroupKind.Kind, "expectedStatus", desired, "actualStatus", first.Status)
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
