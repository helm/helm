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
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/resource"
	"k8s.io/client-go/rest/fake"

	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/kube"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/registry"
	"helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
)

func upgradeAction(t *testing.T) *Upgrade {
	t.Helper()
	config := actionConfigFixture(t)
	upAction := NewUpgrade(config)
	upAction.Namespace = "spaced"

	return upAction
}

func TestUpgradeRelease_Success(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	upAction := upgradeAction(t)
	rel := releaseStub()
	rel.Name = "previous-release"
	rel.Info.Status = common.StatusDeployed
	req.NoError(upAction.cfg.Releases.Create(rel))

	upAction.WaitStrategy = kube.StatusWatcherStrategy
	vals := map[string]any{}

	ctx, done := context.WithCancel(t.Context())
	resi, err := upAction.RunWithContext(ctx, rel.Name, buildChart(), vals)
	req.NoError(err)
	res, err := releaserToV1Release(resi)
	req.NoError(err)
	is.Equal(common.StatusDeployed, res.Info.Status)
	done()

	// Detecting previous bug where context termination after successful release
	// caused release to fail.
	time.Sleep(time.Millisecond * 100)
	lastReleasei, err := upAction.cfg.Releases.Last(rel.Name)
	req.NoError(err)
	lastRelease, err := releaserToV1Release(lastReleasei)
	req.NoError(err)
	is.Equal(common.StatusDeployed, lastRelease.Info.Status)
}

type upgradeAdoptionKubeClient struct {
	kube.Interface
	target           kube.ResourceList
	original         kube.ResourceList
	originalManifest string
}

func (c *upgradeAdoptionKubeClient) Build(r io.Reader, _ bool) (kube.ResourceList, error) {
	manifest, err := io.ReadAll(r)
	if err != nil || len(manifest) == 0 {
		return nil, err
	}
	if string(manifest) == c.originalManifest {
		return c.original, nil
	}
	return c.target, nil
}

func (c *upgradeAdoptionKubeClient) Update(original, target kube.ResourceList, options ...kube.ClientUpdateOption) (*kube.Result, error) {
	return (&kube.Client{}).Update(original, target, options...)
}

func TestUpgradeRelease_TakeOwnershipCustomResource(t *testing.T) {
	const live = `{"apiVersion":"example.com/v1","kind":"Widget","metadata":{"name":"widget","namespace":"spaced","annotations":{"example.com/extra":"keep"}},"spec":{"value":"old"}}`
	const desired = `{"apiVersion":"example.com/v1","kind":"Widget","metadata":{"name":"widget","namespace":"spaced"},"spec":{"value":"new"}}`

	const ownedDesired = `{"apiVersion":"example.com/v1","kind":"Widget","metadata":{"name":"owned","namespace":"spaced","annotations":{"meta.helm.sh/release-name":"upgrade-adoption","meta.helm.sh/release-namespace":"spaced"},"labels":{"app.kubernetes.io/managed-by":"Helm"}},"spec":{"replicas":2}}`
	const ownedLive = `{"apiVersion":"example.com/v1","kind":"Widget","metadata":{"name":"owned","namespace":"spaced","annotations":{"meta.helm.sh/release-name":"upgrade-adoption","meta.helm.sh/release-namespace":"spaced"},"labels":{"app.kubernetes.io/managed-by":"Helm"}},"spec":{"replicas":5}}`

	newWidget := func(live, desired string, patch *[]byte) *resource.Info {
		obj := &unstructured.Unstructured{}
		require.NoError(t, obj.UnmarshalJSON([]byte(desired)))
		gv := schema.GroupVersion{Group: "example.com", Version: "v1"}
		client := &fake.RESTClient{
			GroupVersion:         gv,
			NegotiatedSerializer: resource.UnstructuredPlusDefaultContentConfig().NegotiatedSerializer,
			Client: fake.CreateHTTPClient(func(req *http.Request) (*http.Response, error) {
				body := live
				if req.Method == http.MethodPatch {
					var err error
					*patch, err = io.ReadAll(req.Body)
					if err != nil {
						return nil, err
					}
					body = desired
				}
				header := http.Header{}
				header.Set("Content-Type", runtime.ContentTypeJSON)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     header,
					Body:       stringBody(body),
				}, nil
			}),
		}
		return &resource.Info{
			Name:      obj.GetName(),
			Namespace: obj.GetNamespace(),
			Object:    obj,
			Client:    client,
			Mapping: &meta.RESTMapping{
				Resource:         gv.WithResource("widgets"),
				GroupVersionKind: gv.WithKind("Widget"),
				Scope:            meta.RESTScopeNamespace,
			},
		}
	}

	var patch, ownedPatch []byte
	target := newWidget(live, desired, &patch)
	owned := newWidget(ownedLive, ownedDesired, &ownedPatch)
	ownedOriginal := *owned
	ownedOriginal.Object = owned.Object.DeepCopyObject()

	upAction := upgradeAction(t)
	upAction.TakeOwnership = true
	upAction.DisableHooks = true
	upAction.WaitStrategy = kube.HookOnlyStrategy
	upAction.cfg.KubeClient = &upgradeAdoptionKubeClient{
		Interface:        upAction.cfg.KubeClient,
		target:           kube.ResourceList{target, owned},
		original:         kube.ResourceList{&ownedOriginal},
		originalManifest: ownedDesired,
	}
	original := namedReleaseStub("upgrade-adoption", common.StatusDeployed)
	original.Namespace = "spaced"
	original.Manifest = ownedDesired
	require.NoError(t, upAction.cfg.Releases.Create(original))
	upgraded := namedReleaseStub(original.Name, common.StatusPendingUpgrade)
	upgraded.Namespace = original.Namespace
	upgraded.Version = original.Version + 1
	upgraded.Manifest = desired + "\n---\n" + ownedDesired

	result, err := upAction.performUpgrade(t.Context(), original, upgraded, false)
	require.NoError(t, err)
	require.Equal(t, common.StatusDeployed, result.Info.Status)
	assert.JSONEq(t, `{
		"metadata": {
			"annotations": {
				"meta.helm.sh/release-name": "upgrade-adoption",
				"meta.helm.sh/release-namespace": "spaced"
			},
			"labels": {"app.kubernetes.io/managed-by": "Helm"}
		},
		"spec": {"value": "new"}
	}`, string(patch))
	assert.Empty(t, ownedPatch, "take ownership must not reset replicas on already-owned custom resources")
}

func TestUpgradeRelease_Wait(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	upAction := upgradeAction(t)
	rel := releaseStub()
	rel.Name = "come-fail-away"
	rel.Info.Status = common.StatusDeployed
	require.NoError(t, upAction.cfg.Releases.Create(rel))

	failer := upAction.cfg.KubeClient.(*kubefake.FailingKubeClient)
	failer.WaitError = errors.New("I timed out")
	upAction.cfg.KubeClient = failer
	upAction.WaitStrategy = kube.StatusWatcherStrategy
	vals := map[string]any{}

	resi, err := upAction.Run(rel.Name, buildChart(), vals)
	req.Error(err)
	res, err := releaserToV1Release(resi)
	req.NoError(err)
	is.Contains(res.Info.Description, "I timed out")
	is.Equal(common.StatusFailed, res.Info.Status)
}

func TestUpgradeRelease_WaitForJobs(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	upAction := upgradeAction(t)
	rel := releaseStub()
	rel.Name = "come-fail-away"
	rel.Info.Status = common.StatusDeployed
	require.NoError(t, upAction.cfg.Releases.Create(rel))

	failer := upAction.cfg.KubeClient.(*kubefake.FailingKubeClient)
	failer.WaitError = errors.New("I timed out")
	upAction.cfg.KubeClient = failer
	upAction.WaitStrategy = kube.StatusWatcherStrategy
	upAction.WaitForJobs = true
	vals := map[string]any{}

	resi, err := upAction.Run(rel.Name, buildChart(), vals)
	req.Error(err)
	res, err := releaserToV1Release(resi)
	req.NoError(err)
	is.Contains(res.Info.Description, "I timed out")
	is.Equal(common.StatusFailed, res.Info.Status)
}

func TestUpgradeRelease_CleanupOnFail(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	upAction := upgradeAction(t)
	rel := releaseStub()
	rel.Name = "come-fail-away"
	rel.Info.Status = common.StatusDeployed
	require.NoError(t, upAction.cfg.Releases.Create(rel))

	failer := upAction.cfg.KubeClient.(*kubefake.FailingKubeClient)
	failer.WaitError = errors.New("I timed out")
	failer.DeleteError = errors.New("I tried to delete nil")
	upAction.cfg.KubeClient = failer
	upAction.WaitStrategy = kube.StatusWatcherStrategy
	upAction.CleanupOnFail = true
	vals := map[string]any{}

	resi, err := upAction.Run(rel.Name, buildChart(), vals)
	req.Error(err)
	is.NotContains(err.Error(), "unable to cleanup resources")
	res, err := releaserToV1Release(resi)
	req.NoError(err)
	is.Contains(res.Info.Description, "I timed out")
	is.Equal(common.StatusFailed, res.Info.Status)
}

func TestUpgradeRelease_RollbackOnFailure(t *testing.T) {
	t.Run("rollback-on-failure rollback succeeds", func(t *testing.T) {
		is := assert.New(t)
		req := require.New(t)
		upAction := upgradeAction(t)

		rel := releaseStub()
		rel.Name = "nuketown"
		rel.Info.Status = common.StatusDeployed
		req.NoError(upAction.cfg.Releases.Create(rel))

		failer := upAction.cfg.KubeClient.(*kubefake.FailingKubeClient)
		// We can't make Update error because then the rollback won't work
		failer.WatchUntilReadyError = errors.New("arming key removed")
		upAction.cfg.KubeClient = failer
		upAction.RollbackOnFailure = true
		vals := map[string]any{}

		resi, err := upAction.Run(rel.Name, buildChart(), vals)
		req.Error(err)
		req.ErrorContains(err, "arming key removed")
		req.ErrorContains(err, "rollback-on-failure")
		res, err := releaserToV1Release(resi)
		req.NoError(err)

		// Now make sure it is actually upgraded
		updatedResi, err := upAction.cfg.Releases.Get(res.Name, 3)
		req.NoError(err)
		updatedRes, err := releaserToV1Release(updatedResi)
		req.NoError(err)
		// Should have rolled back to the previous
		is.Equal(common.StatusDeployed, updatedRes.Info.Status)
	})

	t.Run("rollback-on-failure uninstall fails", func(t *testing.T) {
		is := assert.New(t)
		req := require.New(t)
		upAction := upgradeAction(t)
		rel := releaseStub()
		rel.Name = "fallout"
		rel.Info.Status = common.StatusDeployed
		require.NoError(t, upAction.cfg.Releases.Create(rel))

		failer := upAction.cfg.KubeClient.(*kubefake.FailingKubeClient)
		failer.UpdateError = errors.New("update fail")
		upAction.cfg.KubeClient = failer
		upAction.RollbackOnFailure = true
		vals := map[string]any{}

		_, err := upAction.Run(rel.Name, buildChart(), vals)
		req.Error(err)
		req.ErrorContains(err, "update fail")
		is.ErrorContains(err, "an error occurred while rolling back the release")
	})
}

func TestUpgradeRelease_ReuseValues(t *testing.T) {
	t.Run("reuse values should work with values", func(t *testing.T) {
		is := assert.New(t)
		req := require.New(t)
		upAction := upgradeAction(t)

		existingValues := map[string]any{
			"name":        "value",
			"maxHeapSize": "128m",
			"replicas":    2,
		}
		newValues := map[string]any{
			"name":        "newValue",
			"maxHeapSize": "512m",
			"cpu":         "12m",
		}
		expectedValues := map[string]any{
			"name":        "newValue",
			"maxHeapSize": "512m",
			"cpu":         "12m",
			"replicas":    2,
		}

		rel := releaseStub()
		rel.Name = "nuketown"
		rel.Info.Status = common.StatusDeployed
		rel.Config = existingValues

		req.NoError(upAction.cfg.Releases.Create(rel))

		upAction.ReuseValues = true
		// setting newValues and upgrading
		resi, err := upAction.Run(rel.Name, buildChart(), newValues)
		req.NoError(err)
		res, err := releaserToV1Release(resi)
		req.NoError(err)

		// Now make sure it is actually upgraded
		updatedResi, err := upAction.cfg.Releases.Get(res.Name, 2)
		req.NoError(err)
		req.NotNil(updatedResi, "Updated Release is nil")

		updatedRes, err := releaserToV1Release(updatedResi)
		req.NoError(err)

		is.Equal(common.StatusDeployed, updatedRes.Info.Status)
		is.Equal(expectedValues, updatedRes.Config)
	})

	t.Run("reuse values should not install disabled charts", func(t *testing.T) {
		is := assert.New(t)
		req := require.New(t)
		upAction := upgradeAction(t)
		chartDefaultValues := map[string]any{
			"subchart": map[string]any{
				"enabled": true,
			},
		}
		dependency := chart.Dependency{
			Name:       "subchart",
			Version:    "0.1.0",
			Repository: "http://some-repo.com",
			Condition:  "subchart.enabled",
		}
		sampleChart := buildChart(
			withName("sample"),
			withValues(chartDefaultValues),
			withMetadataDependency(dependency),
		)
		now := time.Now()
		existingValues := map[string]any{
			"subchart": map[string]any{
				"enabled": false,
			},
		}
		rel := &release.Release{
			Name: "nuketown",
			Info: &release.Info{
				FirstDeployed: now,
				LastDeployed:  now,
				Status:        common.StatusDeployed,
				Description:   "Named Release Stub",
			},
			Chart:   sampleChart,
			Config:  existingValues,
			Version: 1,
		}
		req.NoError(upAction.cfg.Releases.Create(rel))

		upAction.ReuseValues = true
		sampleChartWithSubChart := buildChart(
			withName(sampleChart.Name()),
			withValues(sampleChart.Values),
			withDependency(withName("subchart")),
			withMetadataDependency(dependency),
		)
		// reusing values and upgrading
		resi, err := upAction.Run(rel.Name, sampleChartWithSubChart, map[string]any{})
		req.NoError(err)
		res, err := releaserToV1Release(resi)
		req.NoError(err)

		// Now get the upgraded release
		updatedResi, err := upAction.cfg.Releases.Get(res.Name, 2)
		req.NoError(err)
		req.NotNil(updatedResi, "Updated Release is nil")

		updatedRes, err := releaserToV1Release(updatedResi)
		req.NoError(err)

		is.Equal(common.StatusDeployed, updatedRes.Info.Status)
		is.Empty(updatedRes.Chart.Dependencies(), "expected 0 dependencies")

		expectedValues := map[string]any{
			"subchart": map[string]any{
				"enabled": false,
			},
		}
		is.Equal(expectedValues, updatedRes.Config)
	})
}

func TestUpgradeRelease_ResetThenReuseValues(t *testing.T) {
	t.Run("reset then reuse values should work with values", func(t *testing.T) {
		is := assert.New(t)
		req := require.New(t)
		upAction := upgradeAction(t)

		existingValues := map[string]any{
			"name":        "value",
			"maxHeapSize": "128m",
			"replicas":    2,
		}
		newValues := map[string]any{
			"name":        "newValue",
			"maxHeapSize": "512m",
			"cpu":         "12m",
		}
		newChartValues := map[string]any{
			"memory": "256m",
		}
		expectedValues := map[string]any{
			"name":        "newValue",
			"maxHeapSize": "512m",
			"cpu":         "12m",
			"replicas":    2,
		}

		rel := releaseStub()
		rel.Name = "nuketown"
		rel.Info.Status = common.StatusDeployed
		rel.Config = existingValues

		req.NoError(upAction.cfg.Releases.Create(rel))

		upAction.ResetThenReuseValues = true
		// setting newValues and upgrading
		resi, err := upAction.Run(rel.Name, buildChart(withValues(newChartValues)), newValues)
		req.NoError(err)
		res, err := releaserToV1Release(resi)
		req.NoError(err)

		// Now make sure it is actually upgraded
		updatedResi, err := upAction.cfg.Releases.Get(res.Name, 2)
		req.NoError(err)
		req.NotNil(updatedResi, "Updated Release is nil")

		updatedRes, err := releaserToV1Release(updatedResi)
		req.NoError(err)

		is.Equal(common.StatusDeployed, updatedRes.Info.Status)
		is.Equal(expectedValues, updatedRes.Config)
		is.Equal(newChartValues, updatedRes.Chart.Values)
	})
}

func TestUpgradeRelease_Pending(t *testing.T) {
	req := require.New(t)

	upAction := upgradeAction(t)
	rel := releaseStub()
	rel.Name = "come-fail-away"
	rel.Info.Status = common.StatusDeployed
	require.NoError(t, upAction.cfg.Releases.Create(rel))
	rel2 := releaseStub()
	rel2.Name = "come-fail-away"
	rel2.Info.Status = common.StatusPendingUpgrade
	rel2.Version = 2
	require.NoError(t, upAction.cfg.Releases.Create(rel2))

	vals := map[string]any{}

	_, err := upAction.Run(rel.Name, buildChart(), vals)
	req.ErrorContains(err, "progress")
}

func TestUpgradeRelease_Interrupted_Wait(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	upAction := upgradeAction(t)
	rel := releaseStub()
	rel.Name = "interrupted-release"
	rel.Info.Status = common.StatusDeployed
	require.NoError(t, upAction.cfg.Releases.Create(rel))

	failer := upAction.cfg.KubeClient.(*kubefake.FailingKubeClient)
	failer.WaitDuration = 10 * time.Second
	upAction.cfg.KubeClient = failer
	upAction.WaitStrategy = kube.StatusWatcherStrategy
	vals := map[string]any{}

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(time.Second, cancel)

	resi, err := upAction.RunWithContext(ctx, rel.Name, buildChart(), vals)

	req.Error(err)
	res, err := releaserToV1Release(resi)
	req.NoError(err)
	is.Contains(res.Info.Description, "Upgrade \"interrupted-release\" failed: context canceled")
	is.Equal(common.StatusFailed, res.Info.Status)
}

func TestUpgradeRelease_Interrupted_RollbackOnFailure(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	upAction := upgradeAction(t)
	rel := releaseStub()
	rel.Name = "interrupted-release"
	rel.Info.Status = common.StatusDeployed
	req.NoError(upAction.cfg.Releases.Create(rel))

	failer := upAction.cfg.KubeClient.(*kubefake.FailingKubeClient)
	failer.WaitDuration = 5 * time.Second
	upAction.cfg.KubeClient = failer
	upAction.RollbackOnFailure = true
	vals := map[string]any{}

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(time.Second, cancel)

	resi, err := upAction.RunWithContext(ctx, rel.Name, buildChart(), vals)

	req.Error(err)
	req.ErrorContains(err, "release interrupted-release failed, and has been rolled back due to rollback-on-failure being set: context canceled")
	res, err := releaserToV1Release(resi)
	req.NoError(err)
	// Now make sure it is actually upgraded
	updatedResi, err := upAction.cfg.Releases.Get(res.Name, 3)
	req.NoError(err)
	updatedRes, err := releaserToV1Release(updatedResi)
	req.NoError(err)
	// Should have rolled back to the previous
	is.Equal(common.StatusDeployed, updatedRes.Info.Status)
}

func TestMergeCustomLabels(t *testing.T) {
	tests := [][3]map[string]string{
		{nil, nil, map[string]string{}},
		{map[string]string{}, map[string]string{}, map[string]string{}},
		{map[string]string{"k1": "v1", "k2": "v2"}, nil, map[string]string{"k1": "v1", "k2": "v2"}},
		{nil, map[string]string{"k1": "v1", "k2": "v2"}, map[string]string{"k1": "v1", "k2": "v2"}},
		{map[string]string{"k1": "v1", "k2": "v2"}, map[string]string{"k1": "null", "k2": "v3"}, map[string]string{"k2": "v3"}},
	}
	for _, test := range tests {
		output := mergeCustomLabels(test[0], test[1])
		assert.Truef(t, reflect.DeepEqual(test[2], output), "Expected {%v}, got {%v}", test[2], output)
	}
}

func TestUpgradeRelease_Labels(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)
	upAction := upgradeAction(t)

	rel := releaseStub()
	rel.Name = "labels"
	// It's needed to check that suppressed release would keep original labels
	rel.Labels = map[string]string{
		"key1": "val1",
		"key2": "val2.1",
	}
	rel.Info.Status = common.StatusDeployed

	req.NoError(upAction.cfg.Releases.Create(rel))

	upAction.Labels = map[string]string{
		"key1": "null",
		"key2": "val2.2",
		"key3": "val3",
	}
	// setting newValues and upgrading
	resi, err := upAction.Run(rel.Name, buildChart(), nil)
	req.NoError(err)
	res, err := releaserToV1Release(resi)
	req.NoError(err)

	// Now make sure it is actually upgraded and labels were merged
	updatedResi, err := upAction.cfg.Releases.Get(res.Name, 2)
	req.NoError(err)
	req.NotNil(updatedResi, "Updated Release is nil")

	updatedRes, err := releaserToV1Release(updatedResi)
	req.NoError(err)
	is.Equal(common.StatusDeployed, updatedRes.Info.Status)
	is.Equal(mergeCustomLabels(rel.Labels, upAction.Labels), updatedRes.Labels)

	// Now make sure it is suppressed release still contains original labels
	initialResi, err := upAction.cfg.Releases.Get(res.Name, 1)
	req.NoError(err)
	req.NotNil(initialResi, "Initial Release is nil")

	initialRes, err := releaserToV1Release(initialResi)
	req.NoError(err)
	is.Equal(common.StatusSuperseded, initialRes.Info.Status)
	is.Equal(initialRes.Labels, rel.Labels)
}

func TestUpgradeRelease_SystemLabels(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)
	upAction := upgradeAction(t)

	rel := releaseStub()
	rel.Name = "labels"
	// It's needed to check that suppressed release would keep original labels
	rel.Labels = map[string]string{
		"key1": "val1",
		"key2": "val2.1",
	}
	rel.Info.Status = common.StatusDeployed

	req.NoError(upAction.cfg.Releases.Create(rel))

	upAction.Labels = map[string]string{
		"key1":  "null",
		"key2":  "val2.2",
		"owner": "val3",
	}
	// setting newValues and upgrading
	_, err := upAction.Run(rel.Name, buildChart(), nil)
	require.Error(t, err, "expected an error")

	is.EqualError(err, fmt.Sprintf("user supplied labels contains system reserved label name. System labels: %+v", driver.GetSystemLabels()))
}

func TestUpgradeRelease_DryRun(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	upAction := upgradeAction(t)
	rel := releaseStub()
	rel.Name = "previous-release"
	rel.Info.Status = common.StatusDeployed
	req.NoError(upAction.cfg.Releases.Create(rel))

	upAction.DryRunStrategy = DryRunClient
	vals := map[string]any{}

	ctx, done := context.WithCancel(t.Context())
	resi, err := upAction.RunWithContext(ctx, rel.Name, buildChart(withSampleSecret()), vals)
	done()
	req.NoError(err)
	res, err := releaserToV1Release(resi)
	req.NoError(err)
	is.Equal(common.StatusPendingUpgrade, res.Info.Status)
	is.Contains(res.Manifest, "kind: Secret")

	lastReleasei, err := upAction.cfg.Releases.Last(rel.Name)
	req.NoError(err)
	lastRelease, err := releaserToV1Release(lastReleasei)
	req.NoError(err)
	is.Equal(common.StatusDeployed, lastRelease.Info.Status)
	is.Equal(1, lastRelease.Version)

	// Test the case for hiding the secret to ensure it is not displayed
	upAction.HideSecret = true
	vals = map[string]any{}

	ctx, done = context.WithCancel(t.Context())
	resi, err = upAction.RunWithContext(ctx, rel.Name, buildChart(withSampleSecret()), vals)
	done()
	req.NoError(err)
	res, err = releaserToV1Release(resi)
	req.NoError(err)
	is.Equal(common.StatusPendingUpgrade, res.Info.Status)
	is.NotContains(res.Manifest, "kind: Secret")

	lastReleasei, err = upAction.cfg.Releases.Last(rel.Name)
	req.NoError(err)
	lastRelease, err = releaserToV1Release(lastReleasei)
	req.NoError(err)
	is.Equal(common.StatusDeployed, lastRelease.Info.Status)
	is.Equal(1, lastRelease.Version)

	// Ensure in a dry run mode when using HideSecret
	upAction.DryRunStrategy = DryRunNone
	vals = map[string]any{}

	ctx, done = context.WithCancel(t.Context())
	_, err = upAction.RunWithContext(ctx, rel.Name, buildChart(withSampleSecret()), vals)
	done()
	req.Error(err)
}

func TestGetUpgradeServerSideValue(t *testing.T) {
	tests := []struct {
		name                    string
		actionServerSideOption  string
		releaseApplyMethod      string
		expectedServerSideApply bool
	}{
		{
			name:                    "action ssa auto / release csa",
			actionServerSideOption:  "auto",
			releaseApplyMethod:      "csa",
			expectedServerSideApply: false,
		},
		{
			name:                    "action ssa auto / release ssa",
			actionServerSideOption:  "auto",
			releaseApplyMethod:      "ssa",
			expectedServerSideApply: true,
		},
		{
			name:                    "action ssa auto / release empty",
			actionServerSideOption:  "auto",
			releaseApplyMethod:      "",
			expectedServerSideApply: false,
		},
		{
			name:                    "action ssa true / release csa",
			actionServerSideOption:  "true",
			releaseApplyMethod:      "csa",
			expectedServerSideApply: true,
		},
		{
			name:                    "action ssa true / release ssa",
			actionServerSideOption:  "true",
			releaseApplyMethod:      "ssa",
			expectedServerSideApply: true,
		},
		{
			name:                    "action ssa true / release 'unknown'",
			actionServerSideOption:  "true",
			releaseApplyMethod:      "foo",
			expectedServerSideApply: true,
		},
		{
			name:                    "action ssa true / release empty",
			actionServerSideOption:  "true",
			releaseApplyMethod:      "",
			expectedServerSideApply: true,
		},
		{
			name:                    "action ssa false / release csa",
			actionServerSideOption:  "false",
			releaseApplyMethod:      "ssa",
			expectedServerSideApply: false,
		},
		{
			name:                    "action ssa false / release ssa",
			actionServerSideOption:  "false",
			releaseApplyMethod:      "ssa",
			expectedServerSideApply: false,
		},
		{
			name:                    "action ssa false / release 'unknown'",
			actionServerSideOption:  "false",
			releaseApplyMethod:      "foo",
			expectedServerSideApply: false,
		},
		{
			name:                    "action ssa false / release empty",
			actionServerSideOption:  "false",
			releaseApplyMethod:      "ssa",
			expectedServerSideApply: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serverSideApply, err := getUpgradeServerSideValue(tt.actionServerSideOption, tt.releaseApplyMethod)
			require.NoError(t, err)
			assert.Equal(t, tt.expectedServerSideApply, serverSideApply)
		})
	}

	testsError := []struct {
		name                   string
		actionServerSideOption string
		releaseApplyMethod     string
		expectedErrorMsg       string
	}{
		{
			name:                   "action invalid option",
			actionServerSideOption: "invalid",
			releaseApplyMethod:     "ssa",
			expectedErrorMsg:       "invalid/unknown release server-side apply method: invalid",
		},
	}

	for _, tt := range testsError {
		t.Run(tt.name, func(t *testing.T) {
			_, err := getUpgradeServerSideValue(tt.actionServerSideOption, tt.releaseApplyMethod)
			assert.ErrorContains(t, err, tt.expectedErrorMsg)
		})
	}
}

func TestUpgradeRun_UnreachableKubeClient(t *testing.T) {
	t.Helper()
	config := actionConfigFixture(t)
	failingKubeClient := kubefake.FailingKubeClient{Out: io.Discard, DummyResources: nil}
	failingKubeClient.ConnectionError = errors.New("connection refused")
	config.KubeClient = &failingKubeClient

	client := NewUpgrade(config)
	vals := map[string]any{}
	result, err := client.Run("", buildChart(), vals)

	assert.Nil(t, result)
	assert.ErrorContains(t, err, "connection refused")
}

func TestUpgradeSetRegistryClient(t *testing.T) {
	config := actionConfigFixture(t)
	client := NewUpgrade(config)

	registryClient := &registry.Client{}
	client.SetRegistryClient(registryClient)
	assert.Equal(t, registryClient, client.registryClient)
}

func TestObjectKey(t *testing.T) {
	obj := &appsv1.Deployment{}
	obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"})
	info := resource.Info{Name: "name", Namespace: "namespace", Object: obj}

	assert.Equal(t, "apps/v1/Deployment/namespace/name", objectKey(&info))
}

func TestUpgradeRelease_WaitOptionsPassedDownstream(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	upAction := upgradeAction(t)
	rel := releaseStub()
	rel.Name = "wait-options-test"
	rel.Info.Status = common.StatusDeployed
	req.NoError(upAction.cfg.Releases.Create(rel))

	upAction.WaitStrategy = kube.StatusWatcherStrategy

	// Use WithWaitContext as a marker WaitOption that we can track
	ctx := context.Background()
	upAction.WaitOptions = []kube.WaitOption{kube.WithWaitContext(ctx)}

	// Access the underlying FailingKubeClient to check recorded options
	failer := upAction.cfg.KubeClient.(*kubefake.FailingKubeClient)

	vals := map[string]any{}
	_, err := upAction.Run(rel.Name, buildChart(), vals)
	req.NoError(err)

	// Verify that WaitOptions were passed to GetWaiter
	is.NotEmpty(failer.RecordedWaitOptions, "WaitOptions should be passed to GetWaiter")
}
