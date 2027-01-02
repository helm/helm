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
	"errors"
	"io"
	"log/slog"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/cli-runtime/pkg/resource"
	cmdtesting "k8s.io/kubectl/pkg/cmd/testing"

	"helm.sh/helm/v4/pkg/kube"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/release/common"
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

// newOwnedDeployment returns a resource owned by the release. The live object
// served by the fake client also carries liveAnnotations, the object built
// from the manifest does not.
func newOwnedDeployment(name, releaseName, namespace string, liveAnnotations map[string]string) *resource.Info {
	annotations := map[string]string{
		helmReleaseNameAnnotation:      releaseName,
		helmReleaseNamespaceAnnotation: namespace,
	}
	maps.Copy(annotations, liveAnnotations)
	info := newDeploymentWithOwner(name, namespace, map[string]string{appManagedByLabel: appManagedByHelm}, annotations)
	info.Object = newDeploymentResource(name, namespace, "").Object
	return info
}

func deploymentManifest(name string) string {
	return "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: " + name + "\n---\n"
}

const keptSecretManifest = `apiVersion: v1
kind: Secret
metadata:
  name: kept-secret
  annotations:
    helm.sh/resource-policy: keep
---
`

var liveKeepAnnotations = map[string]string{kube.ResourcePolicyAnno: kube.KeepPolicy}

func TestUninstallRelease_deleteRelease_LiveKeepPolicy(t *testing.T) {
	const releaseName = "live-keep"

	testCases := []struct {
		name        string
		manifest    string
		resources   kube.ResourceList
		wantDeleted []string
		wantKept    string
	}{
		{
			name:      "keep set on the live object only",
			manifest:  deploymentManifest("live-keep-deploy"),
			resources: kube.ResourceList{newOwnedDeployment("live-keep-deploy", releaseName, "default", liveKeepAnnotations)},
			wantKept:  "These resources were kept due to the resource policy:\n[Deployment] live-keep-deploy\n",
		},
		{
			name:     "keep set in the manifest and on another live object",
			manifest: keptSecretManifest + deploymentManifest("live-keep-deploy") + deploymentManifest("deleted-deploy"),
			resources: kube.ResourceList{
				newOwnedDeployment("live-keep-deploy", releaseName, "default", liveKeepAnnotations),
				newOwnedDeployment("deleted-deploy", releaseName, "default", nil),
			},
			wantDeleted: []string{"deleted-deploy"},
			wantKept:    "These resources were kept due to the resource policy:\n[Secret] kept-secret\n[Deployment] live-keep-deploy\n",
		},
		{
			name:     "keep set on a live object not owned by the release",
			manifest: deploymentManifest("live-keep-deploy") + deploymentManifest("unowned-deploy"),
			resources: kube.ResourceList{
				newOwnedDeployment("live-keep-deploy", releaseName, "default", liveKeepAnnotations),
				newOwnedDeployment("unowned-deploy", "another-release", "default", liveKeepAnnotations),
			},
			wantKept: "These resources were kept due to the resource policy:\n[Deployment] live-keep-deploy\n\n" +
				"1 resource(s) were not deleted because they are not owned by this release:\n[Deployment] unowned-deploy\n",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			unAction := NewUninstall(actionConfigFixtureWithDummyResources(t, tc.resources))
			rel := releaseStub()
			rel.Name = releaseName
			rel.Namespace = "default"
			rel.Manifest = tc.manifest

			deleted, kept, errs := unAction.deleteRelease(rel)
			require.Empty(t, errs)
			assert.Equal(t, tc.wantDeleted, resourceNames(deleted))
			assert.Equal(t, tc.wantKept, kept)
		})
	}
}

type uninstallWaitRecordingClient struct {
	kube.Interface
	waiter *uninstallRecordingWaiter
}

func (c *uninstallWaitRecordingClient) GetWaiter(kube.WaitStrategy) (kube.Waiter, error) {
	return c.waiter, nil
}

type uninstallRecordingWaiter struct {
	kube.Waiter
	waited []kube.ResourceList
}

func (w *uninstallRecordingWaiter) WaitForDelete(resources kube.ResourceList, timeout time.Duration) error {
	w.waited = append(w.waited, append(kube.ResourceList(nil), resources...))
	return w.Waiter.WaitForDelete(resources, timeout)
}

func TestUninstallRelease_Run_Wait_LiveKeepPolicy(t *testing.T) {
	const releaseName = "wait-live-keep"

	testCases := []struct {
		name       string
		manifest   string
		resources  kube.ResourceList
		wantWaited []string
	}{
		{
			name:     "wait only for deleted owned resources",
			manifest: deploymentManifest("live-keep-deploy") + deploymentManifest("deleted-deploy") + deploymentManifest("unowned-deploy"),
			resources: kube.ResourceList{
				newOwnedDeployment("live-keep-deploy", releaseName, "default", liveKeepAnnotations),
				newOwnedDeployment("deleted-deploy", releaseName, "default", nil),
				newOwnedDeployment("unowned-deploy", "another-release", "default", nil),
			},
			wantWaited: []string{"deleted-deploy"},
		},
		{
			name:      "all resources are live-kept",
			manifest:  deploymentManifest("live-keep-deploy"),
			resources: kube.ResourceList{newOwnedDeployment("live-keep-deploy", releaseName, "default", liveKeepAnnotations)},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			config := actionConfigFixtureWithDummyResources(t, tc.resources)
			waiter := &uninstallRecordingWaiter{
				Waiter: &kubefake.PrintingKubeWaiter{Out: io.Discard},
			}
			config.KubeClient = &uninstallWaitRecordingClient{Interface: config.KubeClient, waiter: waiter}
			unAction := NewUninstall(config)
			unAction.DisableHooks = true
			unAction.WaitStrategy = kube.StatusWatcherStrategy

			rel := releaseStub()
			rel.Name = releaseName
			rel.Namespace = "default"
			rel.Manifest = tc.manifest
			require.NoError(t, config.Releases.Create(rel))

			res, err := unAction.Run(rel.Name)
			require.NoError(t, err)
			require.Len(t, waiter.waited, 1)
			assert.Equal(t, tc.wantWaited, resourceNames(waiter.waited[0]))
			assert.Contains(t, res.Info, "[Deployment] live-keep-deploy\n")
		})
	}
}

func TestUninstallRelease_ListItemKeepPolicy(t *testing.T) {
	rel := releaseStub()
	rel.Name = "list-keep"
	rel.Namespace = "default"
	rel.Manifest = `apiVersion: v1
kind: List
items:
- apiVersion: apps/v1
  kind: Deployment
  metadata:
    name: stored-keep
    annotations:
      helm.sh/resource-policy: keep
- apiVersion: apps/v1
  kind: Deployment
  metadata:
    name: live-keep
- apiVersion: apps/v1
  kind: Deployment
  metadata:
    name: delete-me
`

	// Flatten the stored List as during uninstall. The live policy has been
	// removed from the first item and added to the second.
	factory := cmdtesting.NewTestFactory()
	t.Cleanup(factory.Cleanup)
	client := &kube.Client{Factory: factory.WithNamespace(rel.Namespace)}
	resources, err := client.Build(strings.NewReader(rel.Manifest), false)
	require.NoError(t, err)
	require.Len(t, resources, 3)
	for _, info := range resources {
		var annotations map[string]string
		if info.Name == "live-keep" {
			annotations = liveKeepAnnotations
		}
		info.Client = newOwnedDeployment(info.Name, rel.Name, rel.Namespace, annotations).Client
	}

	config := actionConfigFixtureWithDummyResources(t, resources)
	require.NoError(t, config.Releases.Create(rel))
	waiter := &uninstallRecordingWaiter{Waiter: &kubefake.PrintingKubeWaiter{Out: io.Discard}}
	config.KubeClient = &uninstallWaitRecordingClient{Interface: config.KubeClient, waiter: waiter}
	u := NewUninstall(config)
	u.DisableHooks = true
	u.WaitStrategy = kube.StatusWatcherStrategy

	const wantKept = "These resources were kept due to the resource policy:\n[Deployment] stored-keep\n[Deployment] live-keep\n"
	u.DryRun = true
	preview, err := u.Run(rel.Name)
	require.NoError(t, err)
	assert.Equal(t, wantKept, preview.Info)
	assert.Empty(t, waiter.waited)

	u.DryRun = false
	result, err := u.Run(rel.Name)
	require.NoError(t, err)
	assert.Equal(t, wantKept, result.Info)
	require.Len(t, waiter.waited, 1)
	assert.Equal(t, []string{"delete-me"}, resourceNames(waiter.waited[0]))
}

func TestUninstallRelease_DryRun_LiveKeepPolicy(t *testing.T) {
	testCases := []struct {
		name     string
		manifest string
		wantInfo string
	}{
		{
			name:     "keep set on the live object only",
			manifest: deploymentManifest("live-keep-deploy") + deploymentManifest("deleted-deploy"),
			wantInfo: "These resources were kept due to the resource policy:\n[Deployment] live-keep-deploy\n",
		},
		{
			name:     "keep set in the manifest and on another live object",
			manifest: keptSecretManifest + deploymentManifest("live-keep-deploy") + deploymentManifest("deleted-deploy"),
			wantInfo: "These resources were kept due to the resource policy:\n[Secret] kept-secret\n[Deployment] live-keep-deploy\n",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			logBuffer := &bytes.Buffer{}
			config := actionConfigFixtureWithDummyResources(t, kube.ResourceList{
				newOwnedDeployment("live-keep-deploy", "dryrun-live-keep", "default", liveKeepAnnotations),
				newOwnedDeployment("deleted-deploy", "dryrun-live-keep", "default", nil),
			})
			config.SetLogger(slog.NewTextHandler(logBuffer, &slog.HandlerOptions{Level: slog.LevelDebug}))

			unAction := NewUninstall(config)
			unAction.DisableHooks = true
			unAction.DryRun = true

			rel := releaseStub()
			rel.Name = "dryrun-live-keep"
			rel.Namespace = "default"
			rel.Manifest = tc.manifest
			require.NoError(t, config.Releases.Create(rel))

			res, err := unAction.Run(rel.Name)
			require.NoError(t, err)
			assert.Equal(t, tc.wantInfo, res.Info)
			assert.Contains(t, logBuffer.String(), "name=deleted-deploy")
			assert.NotContains(t, logBuffer.String(), "name=live-keep-deploy")
		})
	}
}
