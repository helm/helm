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

package action

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"helm.sh/helm/v4/pkg/chart/common"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/kube"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	rcommon "helm.sh/helm/v4/pkg/release/common"
)

// fieldManagerCall records the field manager of the client that performed a
// mutating call, together with the Kubernetes client the shared configuration
// held at that moment.
type fieldManagerCall struct {
	op      string
	manager string
	shared  kube.Interface
}

// fieldManagerRecorder collects the mutating calls of a single client.
type fieldManagerRecorder struct {
	mu    sync.Mutex
	calls []fieldManagerCall
}

func (r *fieldManagerRecorder) record(op, manager string, shared kube.Interface) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, fieldManagerCall{op: op, manager: manager, shared: shared})
}

func (r *fieldManagerRecorder) snapshot() []fieldManagerCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]fieldManagerCall(nil), r.calls...)
}

// fieldManagerKubeClient records the field manager of the client that performs
// the work. WithFieldManager returns a copy, the way kube.Client does, so that
// the shared client is never modified.
type fieldManagerKubeClient struct {
	*kubefake.PrintingKubeClient

	fieldManager string
	recorder     *fieldManagerRecorder
	shared       *Configuration

	// gate, when set, holds every mutating call until it is closed, and
	// entered receives a value once the first of them is reached.
	gate    chan struct{}
	entered chan struct{}
}

func (c *fieldManagerKubeClient) WithFieldManager(name string) kube.Interface {
	derived := *c
	derived.fieldManager = name
	return &derived
}

// record notes the client a mutating call is made with, then waits for the
// gate, so that a test can hold the work inside the call.
func (c *fieldManagerKubeClient) record(op string) {
	c.recorder.record(op, c.fieldManager, c.shared.KubeClient)

	if c.gate == nil {
		return
	}
	select {
	case c.entered <- struct{}{}:
	default:
	}
	<-c.gate
}

func (c *fieldManagerKubeClient) Create(resources kube.ResourceList, options ...kube.ClientCreateOption) (*kube.Result, error) {
	c.record("create")
	return c.PrintingKubeClient.Create(resources, options...)
}

func (c *fieldManagerKubeClient) Update(original, target kube.ResourceList, options ...kube.ClientUpdateOption) (*kube.Result, error) {
	c.record("update")
	return c.PrintingKubeClient.Update(original, target, options...)
}

func (c *fieldManagerKubeClient) Delete(resources kube.ResourceList, policy metav1.DeletionPropagation) (*kube.Result, []error) {
	c.record("delete")
	return c.PrintingKubeClient.Delete(resources, policy)
}

// waitForFieldManagerCondition polls cond until it holds, and fails the test
// when it does not within a reasonable time.
func waitForFieldManagerCondition(t *testing.T, what string, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}

	require.FailNowf(t, "timed out", "timed out waiting for %s", what)
}

// fieldManagerCallCount returns the number of mutating calls all the recorders
// hold.
func fieldManagerCallCount(recorders ...*fieldManagerRecorder) int {
	total := 0
	for _, r := range recorders {
		total += len(r.snapshot())
	}

	return total
}

// fieldManagerOps returns the mutating calls a recorder holds, in order.
func fieldManagerOps(recorder *fieldManagerRecorder) []string {
	calls := recorder.snapshot()
	ops := make([]string, 0, len(calls))
	for _, call := range calls {
		ops = append(ops, call.op)
	}

	return ops
}

var manifestWithPreInstallHook = `kind: ConfigMap
metadata:
  name: test-pre-install-cm
  annotations:
    "helm.sh/hook": pre-install
data:
  name: value`

// fieldManagerChartWithPreInstallHook returns a chart with a pre-install and a
// post-install hook, so that an install makes mutating calls in two separate
// hook phases.
func fieldManagerChartWithPreInstallHook() *chart.Chart {
	modTime := time.Now()

	return buildChartWithTemplates([]*common.File{
		{Name: "templates/hello", ModTime: modTime, Data: []byte("hello: world")},
		{Name: "templates/pre-install-hook", ModTime: modTime, Data: []byte(manifestWithPreInstallHook)},
		{Name: "templates/hooks", ModTime: modTime, Data: []byte(manifestWithHook)},
	})
}

// newFieldManagerClient puts a recording client on cfg and returns it.
func newFieldManagerClient(cfg *Configuration, recorder *fieldManagerRecorder) *fieldManagerKubeClient {
	client := &fieldManagerKubeClient{
		PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard, LogOutput: io.Discard},
		recorder:           recorder,
		shared:             cfg,
	}
	cfg.KubeClient = client

	return client
}

// assertOnlyOwnFieldManager asserts that every mutating call made through the
// client recorded by recorder used manager, and that the shared configuration
// held the original client at that moment.
func assertOnlyOwnFieldManager(t *testing.T, recorder *fieldManagerRecorder, manager string, original kube.Interface) {
	t.Helper()

	calls := recorder.snapshot()
	require.NotEmpty(t, calls, "the action did not reach the Kubernetes client")
	for _, call := range calls {
		assert.Equal(t, manager, call.manager, "the action must only use its own client")
		assert.Same(t, original, call.shared, "the shared configuration must keep its own client while the action runs")
	}
}

func TestConfigurationWithKubeClient(t *testing.T) {
	cfg := actionConfigFixture(t)
	other := &kubefake.PrintingKubeClient{Out: io.Discard, LogOutput: io.Discard}

	derived := cfg.withKubeClient(other)

	require.NotSame(t, cfg, derived)
	assert.Same(t, other, derived.KubeClient)
	assert.Same(t, cfg.Releases, derived.Releases)
	assert.Same(t, cfg.Capabilities, derived.Capabilities)
	assert.Same(t, cfg.RegistryClient, derived.RegistryClient)
	assert.Equal(t, cfg.RESTClientGetter, derived.RESTClientGetter)
	assert.Equal(t, cfg.Logger().Handler(), derived.Logger().Handler(), "the logger must be carried over")

	assert.NotSame(t, other, cfg.KubeClient, "the receiver must keep its own client")
}

func TestInstallRunWithKubeClientKeepsSharedConfiguration(t *testing.T) {
	cfg := actionConfigFixture(t)
	sharedRecorder := &fieldManagerRecorder{}
	original := newFieldManagerClient(cfg, sharedRecorder)

	recorder := &fieldManagerRecorder{}
	derived := original.WithFieldManager("my-controller").(*fieldManagerKubeClient)
	derived.recorder = recorder

	inst := NewInstall(cfg)
	inst.ReleaseName = "test-install-release"
	inst.Namespace = "spaced"
	inst.CreateNamespace = true
	inst.DisableHooks = true

	_, err := inst.RunWithKubeClient(t.Context(), derived, buildChart(), map[string]any{})
	require.NoError(t, err)

	assertOnlyOwnFieldManager(t, recorder, "my-controller", original)
	assert.Same(t, cfg, inst.cfg, "the action must keep the shared configuration")

	assert.Empty(t, sharedRecorder.snapshot(), "the shared client must never be used")
	assert.Empty(t, original.fieldManager, "the shared client must never be modified")
	assert.Same(t, original, cfg.KubeClient, "the shared configuration must keep its own client")
}

func TestUpgradeRunWithKubeClientKeepsSharedConfiguration(t *testing.T) {
	cfg := actionConfigFixture(t)
	sharedRecorder := &fieldManagerRecorder{}
	original := newFieldManagerClient(cfg, sharedRecorder)

	rel := namedReleaseStub("test-upgrade-release", rcommon.StatusDeployed)
	require.NoError(t, cfg.Releases.Create(rel))

	recorder := &fieldManagerRecorder{}
	derived := original.WithFieldManager("my-controller").(*fieldManagerKubeClient)
	derived.recorder = recorder

	up := NewUpgrade(cfg)
	up.Namespace = "spaced"

	resi, err := up.RunWithKubeClient(t.Context(), derived, rel.Name, buildChart(), map[string]any{})
	require.NoError(t, err)
	res, err := releaserToV1Release(resi)
	require.NoError(t, err)
	assert.Equal(t, rcommon.StatusDeployed, res.Info.Status)

	assertOnlyOwnFieldManager(t, recorder, "my-controller", original)
	assert.Same(t, cfg, up.cfg, "the action must keep the shared configuration")

	assert.Empty(t, sharedRecorder.snapshot(), "the shared client must never be used")
	assert.Empty(t, original.fieldManager, "the shared client must never be modified")
	assert.Same(t, original, cfg.KubeClient, "the shared configuration must keep its own client")
}

// TestInstallRunWithKubeClientKeepsRunConfigurationAfterCancel checks that the
// work an install goes on doing in the background once its context is
// cancelled keeps using the configuration of that run, instead of falling back
// to the configuration of the action.
func TestInstallRunWithKubeClientKeepsRunConfigurationAfterCancel(t *testing.T) {
	cfg := actionConfigFixture(t)
	sharedRecorder := &fieldManagerRecorder{}
	original := newFieldManagerClient(cfg, sharedRecorder)

	recorder := &fieldManagerRecorder{}
	derived := original.WithFieldManager("my-controller").(*fieldManagerKubeClient)
	derived.recorder = recorder
	derived.gate = make(chan struct{})
	derived.entered = make(chan struct{}, 1)

	inst := NewInstall(cfg)
	inst.ReleaseName = "test-install-release"
	inst.Namespace = "spaced"

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Cancel the context while the background work sits inside its first
	// mutating call, which the gate holds.
	go func() {
		<-derived.entered
		cancel()
	}()

	_, err := inst.RunWithKubeClient(ctx, derived, fieldManagerChartWithPreInstallHook(), map[string]any{})
	require.ErrorIs(t, err, context.Canceled)

	callsAtReturn := fieldManagerCallCount(recorder, sharedRecorder)
	require.NotEmpty(t, callsAtReturn, "the background work must be held inside a mutating call")

	// The run has returned, so whatever the background work does from now on
	// must still go through the client of this run. The pre-install hook it is
	// held in creates its resource, and the post-install hook that follows
	// deletes and creates its own.
	close(derived.gate)
	waitForFieldManagerCondition(t, "the background install to run its post-install hook", func() bool {
		return fieldManagerCallCount(recorder, sharedRecorder) >= callsAtReturn+3
	})
	waitForFieldManagerCondition(t, "the background install to finish", func() bool {
		return inst.getGoroutineCount() == 0
	})

	assert.Equal(t, []string{"delete", "create", "delete", "create"}, fieldManagerOps(recorder),
		"the background install must only run the hooks of the release")

	assertOnlyOwnFieldManager(t, recorder, "my-controller", original)
	assert.Same(t, cfg, inst.cfg, "the action must keep the shared configuration")

	assert.Empty(t, sharedRecorder.snapshot(), "the shared client must never be used")
	assert.Empty(t, original.fieldManager, "the shared client must never be modified")
	assert.Same(t, original, cfg.KubeClient, "the shared configuration must keep its own client")
}

// TestUpgradeRunWithKubeClientKeepsRunConfigurationAfterCancel checks that the
// upgrade that keeps running in the background once its context is cancelled
// keeps using the configuration of that run, instead of falling back to the
// configuration of the action.
func TestUpgradeRunWithKubeClientKeepsRunConfigurationAfterCancel(t *testing.T) {
	cfg := actionConfigFixture(t)
	sharedRecorder := &fieldManagerRecorder{}
	original := newFieldManagerClient(cfg, sharedRecorder)

	rel := namedReleaseStub("test-upgrade-release", rcommon.StatusDeployed)
	require.NoError(t, cfg.Releases.Create(rel))

	recorder := &fieldManagerRecorder{}
	derived := original.WithFieldManager("my-controller").(*fieldManagerKubeClient)
	derived.recorder = recorder
	derived.gate = make(chan struct{})
	derived.entered = make(chan struct{}, 1)

	up := NewUpgrade(cfg)
	up.Namespace = "spaced"

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Cancel the context while the background work sits inside its first
	// mutating call, which the gate holds.
	go func() {
		<-derived.entered
		cancel()
	}()

	_, err := up.RunWithKubeClient(ctx, derived, rel.Name, buildChart(), map[string]any{})
	require.ErrorIs(t, err, context.Canceled)

	callsAtReturn := fieldManagerCallCount(recorder, sharedRecorder)
	require.NotEmpty(t, callsAtReturn, "the background work must be held inside a mutating call")

	// The run has returned, so whatever the background work does from now on
	// must still go through the client of this run. The upgrade that goes on
	// deletes and creates the resources of its post-upgrade hook before it
	// reports back.
	close(derived.gate)
	waitForFieldManagerCondition(t, "the background upgrade to run its post-upgrade hook", func() bool {
		return fieldManagerCallCount(recorder, sharedRecorder) >= callsAtReturn+2
	})

	// The run returned through the context path, so upstream leaves the worker
	// parked on the unbuffered channel it reports on. The test cannot drain that
	// channel, because it belongs to performUpgrade, and this change does not
	// alter how an upgrade reports back. What the test checks is that the worker
	// parks instead of doing anything else: no rollback, no cleanup, no second
	// failure report, and no call through the client of the shared configuration.
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, []string{"update", "delete", "create"}, fieldManagerOps(recorder),
		"the background upgrade must only update the release and run its hook")

	assertOnlyOwnFieldManager(t, recorder, "my-controller", original)
	assert.Same(t, cfg, up.cfg, "the action must keep the shared configuration")

	assert.Empty(t, sharedRecorder.snapshot(), "the shared client must never be used")
	assert.Empty(t, original.fieldManager, "the shared client must never be modified")
	assert.Same(t, original, cfg.KubeClient, "the shared configuration must keep its own client")
}
