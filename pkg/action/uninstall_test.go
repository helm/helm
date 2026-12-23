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
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/kube"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
)

func uninstallAction(t *testing.T) *Uninstall {
	t.Helper()
	config := actionConfigFixture(t)
	unAction := NewUninstall(config)
	return unAction
}

func TestUninstallRelease_dryRun_ignoreNotFound(t *testing.T) {
	unAction := uninstallAction(t)
	unAction.DryRun = true
	unAction.IgnoreNotFound = true

	is := assert.New(t)
	res, err := unAction.Run("release-non-exist")
	is.Nil(res)
	is.NoError(err)
}

func TestUninstallRelease_ignoreNotFound(t *testing.T) {
	unAction := uninstallAction(t)
	unAction.DryRun = false
	unAction.IgnoreNotFound = true

	is := assert.New(t)
	res, err := unAction.Run("release-non-exist")
	is.Nil(res)
	is.NoError(err)
}

func TestUninstallRelease_deleteRelease(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	unAction := uninstallAction(t)
	unAction.DisableHooks = true
	unAction.DryRun = false
	unAction.KeepHistory = true

	rel := releaseStub()
	rel.Name = "keep-secret"
	rel.Manifest = `{
		"apiVersion": "v1",
		"kind": "Secret",
		"metadata": {
		  "name": "secret",
		  "annotations": {
			"helm.sh/resource-policy": "keep"
		  }
		},
		"type": "Opaque",
		"data": {
		  "password": "password"
		}
	}`
	req.NoError(unAction.cfg.Releases.Create(rel))
	res, err := unAction.Run(rel.Name)
	req.NoError(err)
	expected := `These resources were kept due to the resource policy:
[Secret] secret
`
	is.Contains(res.Info, expected)
}

func TestUninstallRelease_Wait(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	unAction := uninstallAction(t)
	unAction.DisableHooks = true
	unAction.DryRun = false
	unAction.WaitStrategy = kube.StatusWatcherStrategy

	rel := releaseStub()
	rel.Name = "come-fail-away"
	rel.Manifest = `{
		"apiVersion": "v1",
		"kind": "Secret",
		"metadata": {
		  "name": "secret"
		},
		"type": "Opaque",
		"data": {
		  "password": "password"
		}
	}`
	req.NoError(unAction.cfg.Releases.Create(rel))
	failer := unAction.cfg.KubeClient.(*kubefake.FailingKubeClient)
	failer.WaitForDeleteError = errors.New("U timed out")
	unAction.cfg.KubeClient = failer
	resi, err := unAction.Run(rel.Name)
	req.Error(err)
	req.ErrorContains(err, "U timed out")
	res, err := releaserToV1Release(resi.Release)
	req.NoError(err)
	is.Equal(common.StatusUninstalled, res.Info.Status)
}

func TestUninstallRelease_Cascade(t *testing.T) {
	is := assert.New(t)

	unAction := uninstallAction(t)
	unAction.DisableHooks = true
	unAction.DryRun = false
	unAction.WaitStrategy = kube.HookOnlyStrategy
	unAction.DeletionPropagation = "foreground"

	rel := releaseStub()
	rel.Name = "come-fail-away"
	rel.Manifest = `{
		"apiVersion": "v1",
		"kind": "Secret",
		"metadata": {
		  "name": "secret"
		},
		"type": "Opaque",
		"data": {
		  "password": "password"
		}
	}`
	require.NoError(t, unAction.cfg.Releases.Create(rel))

	// Create dummy resources with Mapping but no Client - this skips ownership verification
	// (nil Client is treated as owned) and goes directly to delete
	dummyResources := kube.ResourceList{
		newDeploymentResource("secret", "", ""),
	}

	failer := unAction.cfg.KubeClient.(*kubefake.FailingKubeClient)
	failer.DeleteError = errors.New("Uninstall with cascade failed")
	failer.DummyResources = dummyResources
	unAction.cfg.KubeClient = failer
	_, err := unAction.Run(rel.Name)
	require.Error(t, err)
	is.ErrorContains(err, "failed to delete release: come-fail-away")
}

func TestUninstallRun_UnreachableKubeClient(t *testing.T) {
	t.Helper()
	config := actionConfigFixture(t)
	failingKubeClient := kubefake.FailingKubeClient{Out: io.Discard, DummyResources: nil}
	failingKubeClient.ConnectionError = errors.New("connection refused")
	config.KubeClient = &failingKubeClient

	client := NewUninstall(config)
	result, err := client.Run("")

	assert.Nil(t, result)
	assert.ErrorContains(t, err, "connection refused")
}

func TestUninstallRelease_OwnershipVerification(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	// Create a buffer to capture log output
	logBuffer := &bytes.Buffer{}
	handler := slog.NewTextHandler(logBuffer, &slog.HandlerOptions{Level: slog.LevelDebug})

	config := actionConfigFixture(t)
	config.SetLogger(handler)

	unAction := NewUninstall(config)
	unAction.DisableHooks = true
	unAction.DryRun = false
	unAction.KeepHistory = true

	rel := releaseStub()
	rel.Name = "ownership-test"
	rel.Namespace = "default"
	rel.Manifest = `apiVersion: v1
kind: ConfigMap
metadata:
  name: test-configmap
  labels:
    app.kubernetes.io/managed-by: Helm
  annotations:
    meta.helm.sh/release-name: ownership-test
    meta.helm.sh/release-namespace: default
data:
  key: value`
	req.NoError(config.Releases.Create(rel))

	// Create dummy resources with proper ownership metadata
	labels := map[string]string{
		"app.kubernetes.io/managed-by": "Helm",
	}
	annotations := map[string]string{
		"meta.helm.sh/release-name":      "ownership-test",
		"meta.helm.sh/release-namespace": "default",
	}
	dummyResources := kube.ResourceList{
		newDeploymentWithOwner("owned-deploy", "default", labels, annotations),
	}
	failer := config.KubeClient.(*kubefake.FailingKubeClient)
	failer.DummyResources = dummyResources

	resi, err := unAction.Run(rel.Name)
	req.NoError(err)
	is.NotNil(resi)
	res, err := releaserToV1Release(resi.Release)
	req.NoError(err)
	is.Equal(common.StatusUninstalled, res.Info.Status)

	// Verify log contains debug message about deleting owned resource
	logOutput := logBuffer.String()
	is.Contains(logOutput, "deleting resource owned by this release")
	is.Contains(logOutput, "owned-deploy")
	is.Contains(logOutput, "Deployment")
}

func TestUninstallRelease_OwnershipVerification_WithKeepPolicy(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	// Create a buffer to capture log output
	logBuffer := &bytes.Buffer{}
	handler := slog.NewTextHandler(logBuffer, &slog.HandlerOptions{Level: slog.LevelWarn})

	config := actionConfigFixture(t)
	config.SetLogger(handler)

	unAction := NewUninstall(config)
	unAction.DisableHooks = true
	unAction.DryRun = false
	unAction.KeepHistory = true

	rel := releaseStub()
	rel.Name = "keep-and-ownership"
	rel.Namespace = "default"
	rel.Manifest = `apiVersion: v1
kind: Secret
metadata:
  name: kept-secret
  annotations:
    helm.sh/resource-policy: keep
    meta.helm.sh/release-name: keep-and-ownership
    meta.helm.sh/release-namespace: default
  labels:
    app.kubernetes.io/managed-by: Helm
type: Opaque
data:
  password: cGFzc3dvcmQ=
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: deleted-configmap
  labels:
    app.kubernetes.io/managed-by: Helm
  annotations:
    meta.helm.sh/release-name: keep-and-ownership
    meta.helm.sh/release-namespace: default
data:
  key: value`
	req.NoError(config.Releases.Create(rel))

	// Create dummy resources - one unowned to test logging
	dummyResources := kube.ResourceList{
		newDeploymentWithOwner("unowned-deploy", "default", nil, nil),
	}
	failer := config.KubeClient.(*kubefake.FailingKubeClient)
	failer.DummyResources = dummyResources

	res, err := unAction.Run(rel.Name)
	req.NoError(err)
	is.NotNil(res)
	// Should contain info about kept resources
	is.Contains(res.Info, "kept due to the resource policy")

	// Verify log contains warning about skipped unowned resource
	logOutput := logBuffer.String()
	is.Contains(logOutput, "skipping delete of resource not owned by this release")
	is.Contains(logOutput, "unowned-deploy")
}

func TestUninstallRelease_DryRun_OwnershipVerification(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	// Create a buffer to capture log output
	logBuffer := &bytes.Buffer{}
	handler := slog.NewTextHandler(logBuffer, &slog.HandlerOptions{Level: slog.LevelWarn})

	config := actionConfigFixture(t)
	config.SetLogger(handler)

	unAction := NewUninstall(config)
	unAction.DisableHooks = true
	unAction.DryRun = true

	rel := releaseStub()
	rel.Name = "dryrun-ownership"
	rel.Namespace = "default"
	rel.Manifest = `apiVersion: v1
kind: ConfigMap
metadata:
  name: test-configmap
  labels:
    app.kubernetes.io/managed-by: Helm
  annotations:
    meta.helm.sh/release-name: dryrun-ownership
    meta.helm.sh/release-namespace: default
data:
  key: value`
	req.NoError(config.Releases.Create(rel))

	// Create dummy resources - one unowned to test dry-run logging
	dummyResources := kube.ResourceList{
		newDeploymentWithOwner("dryrun-unowned-deploy", "default", nil, nil),
	}
	failer := config.KubeClient.(*kubefake.FailingKubeClient)
	failer.DummyResources = dummyResources

	resi, err := unAction.Run(rel.Name)
	req.NoError(err)
	is.NotNil(resi)
	is.NotNil(resi.Release)
	res, err := releaserToV1Release(resi.Release)
	req.NoError(err)
	is.Equal("dryrun-ownership", res.Name)

	// Verify log contains dry-run warning about resources that would be skipped
	logOutput := logBuffer.String()
	is.Contains(logOutput, "dry-run: would skip resource")
	is.Contains(logOutput, "dryrun-unowned-deploy")
	is.Contains(logOutput, "Deployment")
}

func TestUninstallRelease_OwnershipLookupFailure(t *testing.T) {
	for _, tt := range []struct {
		name        string
		status      int
		keepHistory bool
		deleteError bool
		noOwned     bool
	}{
		{name: "server error", status: http.StatusInternalServerError},
		{name: "forbidden", status: http.StatusForbidden},
		{name: "server error with history", status: http.StatusInternalServerError, keepHistory: true},
		{name: "forbidden with history", status: http.StatusForbidden, keepHistory: true},
		{name: "lookup and delete errors", status: http.StatusInternalServerError, deleteError: true},
		{name: "lookup and delete errors with history", status: http.StatusInternalServerError, deleteError: true, keepHistory: true},
		{name: "no verified resources", status: http.StatusInternalServerError, noOwned: true},
		{name: "no verified resources with history", status: http.StatusInternalServerError, noOwned: true, keepHistory: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := actionConfigFixture(t)
			var logOutput bytes.Buffer
			config.SetLogger(slog.NewJSONHandler(&logOutput, &slog.HandlerOptions{Level: slog.LevelWarn}))
			uninstall := NewUninstall(config)
			uninstall.DisableHooks = true
			uninstall.KeepHistory = tt.keepHistory
			rel := releaseStub()
			rel.Name = "lookup-failure"
			rel.Namespace = "default"
			rel.Manifest = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: lookup-failure\n"
			require.NoError(t, config.Releases.Create(rel))

			labels := map[string]string{appManagedByLabel: appManagedByHelm}
			annotations := map[string]string{
				helmReleaseNameAnnotation:      rel.Name,
				helmReleaseNamespaceAnnotation: rel.Namespace,
			}
			owned := newDeploymentWithOwner("owned", rel.Namespace, labels, annotations)
			unavailable := newMissingDeployment("unavailable", rel.Namespace)
			unavailable.Client = fakeClientWith(tt.status, appsV1GV, "")
			missing := newMissingDeployment("already-deleted", rel.Namespace)
			client := config.KubeClient.(*kubefake.FailingKubeClient)
			foreign := newDeploymentWithOwner("foreign", rel.Namespace, labels, map[string]string{
				helmReleaseNameAnnotation:      "another-release",
				helmReleaseNamespaceAnnotation: rel.Namespace,
			})
			client.DummyResources = kube.ResourceList{unavailable, missing, foreign}
			if !tt.noOwned {
				client.DummyResources = append(client.DummyResources, owned)
			}
			deleteErr := errors.New("delete failed")
			if tt.deleteError {
				client.DeleteError = deleteErr
			}
			output := &bytes.Buffer{}
			client.Out = output

			_, err := uninstall.Run(rel.Name)
			require.Error(t, err)
			require.ErrorContains(t, err, "unavailable")
			logs := make(map[string]map[string]any)
			decoder := json.NewDecoder(&logOutput)
			for range 2 {
				var entry map[string]any
				require.NoError(t, decoder.Decode(&entry))
				name, ok := entry["name"].(string)
				require.True(t, ok)
				logs[name] = entry
			}
			for name, message := range map[string]string{
				"foreign":     "skipping delete of resource not owned by this release",
				"unavailable": "skipping delete of resource because ownership could not be verified",
			} {
				assert.Subset(t, logs[name], map[string]any{
					"level": "WARN", "msg": message, "kind": "Deployment",
					"name": name, "namespace": rel.Namespace, "release": rel.Name,
				})
			}
			lookupError, ok := logs["unavailable"]["error"].(string)
			require.True(t, ok)
			require.NotEmpty(t, lookupError)
			assert.Contains(t, err.Error(), lookupError)
			if tt.deleteError {
				require.ErrorIs(t, err, deleteErr, "lookup and deletion errors must both be returned")
			}
			if tt.noOwned || tt.deleteError {
				assert.Empty(t, output.String())
			} else {
				assert.Contains(t, output.String(), "owned", "verified resources should still be deleted")
			}
			assert.NotContains(t, output.String(), "unavailable")
			assert.NotContains(t, output.String(), "foreign")
			assert.NotContains(t, output.String(), "already-deleted")
			stored, err := config.Releases.Get(rel.Name, rel.Version)
			require.NoError(t, err, "release history must remain available for retry")
			storedRelease, err := releaserToV1Release(stored)
			require.NoError(t, err)
			assert.Equal(t, common.StatusUninstalling, storedRelease.Info.Status)

			// Retry after recovery. Successfully deleted resources now return 404.
			client.DeleteError = nil
			client.DummyResources = kube.ResourceList{
				newDeploymentWithOwner("unavailable", rel.Namespace, labels, annotations), missing, foreign,
			}
			if !tt.noOwned {
				if tt.deleteError {
					client.DummyResources = append(client.DummyResources, owned)
				} else {
					client.DummyResources = append(client.DummyResources, newMissingDeployment("owned", rel.Namespace))
				}
			}
			output.Reset()
			_, err = uninstall.Run(rel.Name)
			require.NoError(t, err)
			assert.Contains(t, output.String(), "unavailable")
			assert.NotContains(t, output.String(), "already-deleted")
			assert.NotContains(t, output.String(), "foreign")
			if tt.deleteError && !tt.noOwned {
				assert.Contains(t, output.String(), "owned")
			} else {
				assert.NotContains(t, output.String(), "owned")
			}
			stored, err = config.Releases.Get(rel.Name, rel.Version)
			if tt.keepHistory {
				require.NoError(t, err)
				storedRelease, err = releaserToV1Release(stored)
				require.NoError(t, err)
				assert.Equal(t, common.StatusUninstalled, storedRelease.Info.Status)
			} else {
				assert.ErrorIs(t, err, driver.ErrReleaseNotFound)
			}
		})
	}
}

func TestUninstallRelease_deleteRelease_KeptWithLookupFailure(t *testing.T) {
	config := actionConfigFixture(t)
	uninstall := NewUninstall(config)
	rel := releaseStub()
	rel.Namespace = "default"
	rel.Manifest = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: lookup-failure\n"

	unavailable := newMissingDeployment("unavailable", rel.Namespace)
	unavailable.Client = fakeClientWith(http.StatusInternalServerError, appsV1GV, "")
	foreign := newDeploymentWithOwner("foreign", rel.Namespace,
		map[string]string{appManagedByLabel: appManagedByHelm},
		map[string]string{
			helmReleaseNameAnnotation:      "another-release",
			helmReleaseNamespaceAnnotation: rel.Namespace,
		})
	client := config.KubeClient.(*kubefake.FailingKubeClient)
	client.DummyResources = kube.ResourceList{unavailable, foreign}

	deleted, kept, errs := uninstall.deleteRelease(rel)
	require.Len(t, errs, 1)
	require.ErrorContains(t, errs[0], "unable to verify ownership of Deployment default/unavailable")
	assert.Empty(t, deleted)
	assert.Equal(t, "1 resource(s) were not deleted because they are not owned by this release:\n[Deployment] foreign\n", kept)
}

// Record hook completion and release deletion waits independently of resource output.
type uninstallRecordingWaiter struct {
	kube.Waiter
	events *[]string
}

func (w *uninstallRecordingWaiter) WaitForDelete(resources kube.ResourceList, timeout time.Duration) error {
	*w.events = append(*w.events, "wait-for-delete")
	return w.Waiter.WaitForDelete(resources, timeout)
}

func (w *uninstallRecordingWaiter) WatchUntilReady(resources kube.ResourceList, timeout time.Duration) error {
	*w.events = append(*w.events, "hook")
	return w.Waiter.WatchUntilReady(resources, timeout)
}

type uninstallRecordingClient struct {
	*kubefake.FailingKubeClient
	events []string
}

func (c *uninstallRecordingClient) GetWaiterWithOptions(strategy kube.WaitStrategy, options ...kube.WaitOption) (kube.Waiter, error) {
	waiter, err := c.FailingKubeClient.GetWaiterWithOptions(strategy, options...)
	if err != nil {
		return nil, err
	}
	return &uninstallRecordingWaiter{Waiter: waiter, events: &c.events}, nil
}

func TestUninstallRelease_OwnershipLookupFailure_HooksAndWait(t *testing.T) {
	for _, tt := range []struct {
		name         string
		disableHooks bool
	}{
		{name: "hooks enabled"},
		{name: "hooks disabled", disableHooks: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := actionConfigFixture(t)
			client := &uninstallRecordingClient{FailingKubeClient: config.KubeClient.(*kubefake.FailingKubeClient)}
			config.KubeClient = client
			uninstall := NewUninstall(config)
			uninstall.WaitStrategy = kube.StatusWatcherStrategy
			uninstall.DisableHooks = tt.disableHooks
			rel := releaseStub()
			rel.Name = "lookup-hooks"
			rel.Namespace = "default"
			rel.Manifest = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: lookup-hooks\n"
			rel.Hooks = []*release.Hook{
				{Name: "pre-delete", Manifest: rel.Manifest, Events: []release.HookEvent{release.HookPreDelete}, DeletePolicies: []release.HookDeletePolicy{release.HookFailed}},
				{Name: "post-delete", Manifest: rel.Manifest, Events: []release.HookEvent{release.HookPostDelete}, DeletePolicies: []release.HookDeletePolicy{release.HookFailed}},
			}
			require.NoError(t, config.Releases.Create(rel))
			labels := map[string]string{appManagedByLabel: appManagedByHelm}
			annotations := map[string]string{
				helmReleaseNameAnnotation:      rel.Name,
				helmReleaseNamespaceAnnotation: rel.Namespace,
			}
			unavailable := newMissingDeployment("unavailable", rel.Namespace)
			unavailable.Client = fakeClientWith(http.StatusInternalServerError, appsV1GV, "")
			client.DummyResources = kube.ResourceList{
				newDeploymentWithOwner("owned", rel.Namespace, labels, annotations), unavailable,
			}

			_, err := uninstall.Run(rel.Name)
			require.ErrorContains(t, err, "unavailable")
			if tt.disableHooks {
				assert.Empty(t, client.events)
			} else {
				assert.Equal(t, []string{"hook"}, client.events, "only the pre-delete hook runs before the lookup failure")
			}
			stored, err := config.Releases.Get(rel.Name, rel.Version)
			require.NoError(t, err)
			storedRelease, err := releaserToV1Release(stored)
			require.NoError(t, err)
			assert.Equal(t, common.StatusUninstalling, storedRelease.Info.Status)
			if !tt.disableHooks {
				assert.Equal(t, release.HookPhaseSucceeded, storedRelease.Hooks[0].LastRun.Phase)
				assert.Empty(t, storedRelease.Hooks[1].LastRun.Phase)
			}

			client.events = nil
			client.DummyResources = kube.ResourceList{
				newMissingDeployment("owned", rel.Namespace),
				newDeploymentWithOwner("unavailable", rel.Namespace, labels, annotations),
			}
			response, err := uninstall.Run(rel.Name)
			require.NoError(t, err)
			if tt.disableHooks {
				assert.Equal(t, []string{"wait-for-delete"}, client.events)
			} else {
				assert.Equal(t, []string{"hook", "wait-for-delete", "hook"}, client.events,
					"retry reruns pre-delete, waits for deletion, then runs post-delete")
			}
			finished, err := releaserToV1Release(response.Release)
			require.NoError(t, err)
			assert.Equal(t, common.StatusUninstalled, finished.Info.Status)
			_, err = config.Releases.Get(rel.Name, rel.Version)
			assert.ErrorIs(t, err, driver.ErrReleaseNotFound)
		})
	}
}
