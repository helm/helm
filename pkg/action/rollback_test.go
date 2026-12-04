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
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"helm.sh/helm/v4/pkg/kube"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
)

func rollbackAction(t *testing.T) *Rollback {
	t.Helper()
	config := actionConfigFixture(t)
	rollAction := NewRollback(config)
	return rollAction
}

func TestNewRollback(t *testing.T) {
	is := assert.New(t)
	config := actionConfigFixture(t)

	rollback := NewRollback(config)

	is.NotNil(rollback)
	is.Equal(config, rollback.cfg)
	is.Equal(DryRunNone, rollback.DryRunStrategy)
	is.Empty(rollback.Description)
}

func TestRollbackRun_UnreachableKubeClient(t *testing.T) {
	config := actionConfigFixture(t)
	failingKubeClient := kubefake.FailingKubeClient{Out: io.Discard, DummyResources: nil}
	failingKubeClient.ConnectionError = errors.New("connection refused")
	config.KubeClient = &failingKubeClient

	client := NewRollback(config)
	assert.Error(t, client.Run(""))
}

func TestRollbackFieldValidationDirectiveOptionPassed(t *testing.T) {
	tests := []struct {
		name      string
		directive kube.FieldValidationDirective
		wantOpts  int
	}{
		{name: "empty directive", wantOpts: 4},
		{name: "warn directive", directive: kube.FieldValidationDirectiveWarn, wantOpts: 5},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := actionConfigFixture(t)

			rel1 := releaseStub()
			rel1.Name = "field-validation-rollback"
			rel1.Version = 1
			rel1.Info.Status = "superseded"
			rel1.ApplyMethod = "csa"
			require.NoError(t, config.Releases.Create(rel1))

			rel2 := releaseStub()
			rel2.Name = rel1.Name
			rel2.Version = 2
			rel2.Info.Status = "deployed"
			rel2.ApplyMethod = "csa"
			require.NoError(t, config.Releases.Create(rel2))

			client := NewRollback(config)
			client.Version = 1
			client.ServerSideApply = "auto"
			client.FieldValidationDirective = tt.directive

			require.NoError(t, client.Run(rel1.Name))

			failer := config.KubeClient.(*kubefake.FailingKubeClient)
			assert.Len(t, failer.RecordedUpdateOptions, tt.wantOpts,
				"unexpected update option count for directive %q", tt.directive)
		})
	}
}

func TestRollback_WaitOptionsPassedDownstream(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)
	config := actionConfigFixture(t)

	// Create a deployed release and a second version to roll back to
	rel := releaseStub()
	rel.Name = "wait-options-rollback"
	rel.Info.Status = "deployed"
	rel.ApplyMethod = "csa"
	require.NoError(t, config.Releases.Create(rel))

	rel2 := releaseStub()
	rel2.Name = "wait-options-rollback"
	rel2.Version = 2
	rel2.Info.Status = "deployed"
	rel2.ApplyMethod = "csa"
	require.NoError(t, config.Releases.Create(rel2))

	client := NewRollback(config)
	client.Version = 1
	client.WaitStrategy = kube.StatusWatcherStrategy
	client.ServerSideApply = "auto"

	// Use WithWaitContext as a marker WaitOption that we can track
	ctx := context.Background()
	client.WaitOptions = []kube.WaitOption{kube.WithWaitContext(ctx)}

	// Access the underlying FailingKubeClient to check recorded options
	failer := config.KubeClient.(*kubefake.FailingKubeClient)

	req.NoError(client.Run(rel.Name))

	// Verify that WaitOptions were passed to GetWaiter
	is.NotEmpty(failer.RecordedWaitOptions, "WaitOptions should be passed to GetWaiter")
}

func TestRollbackSetsRollbackRevision(t *testing.T) {
	config := actionConfigFixture(t)

	rel1 := releaseStub()
	rel1.Name = "rollback-rev-test"
	rel1.Version = 1
	rel1.Info.Status = "superseded"
	rel1.ApplyMethod = "csa"
	require.NoError(t, config.Releases.Create(rel1))

	rel2 := releaseStub()
	rel2.Name = "rollback-rev-test"
	rel2.Version = 2
	rel2.Info.Status = "deployed"
	rel2.ApplyMethod = "csa"
	require.NoError(t, config.Releases.Create(rel2))

	client := NewRollback(config)
	client.Version = 1
	client.ServerSideApply = "auto"

	require.NoError(t, client.Run("rollback-rev-test"))

	reli, err := config.Releases.Get("rollback-rev-test", 3)
	require.NoError(t, err)
	rel, err := releaserToV1Release(reli)
	require.NoError(t, err)

	assert.Equal(t, 1, rel.Info.RollbackRevision)
	assert.Equal(t, "Rollback to 1", rel.Info.Description)
}

func TestRollbackRevisionZeroForNonRollback(t *testing.T) {
	config := actionConfigFixture(t)

	rel := releaseStub()
	rel.Name = "non-rollback"
	rel.Info.Status = "deployed"
	require.NoError(t, config.Releases.Create(rel))

	reli, err := config.Releases.Get("non-rollback", 1)
	require.NoError(t, err)
	r, err := releaserToV1Release(reli)
	require.NoError(t, err)

	assert.Equal(t, 0, r.Info.RollbackRevision)
}

func TestRollback_WithDescription(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	rollAction := rollbackAction(t)

	// Create two releases - version 1 (superseded) and version 2 (deployed)
	rel1 := releaseStub()
	rel1.Name = "test-release"
	rel1.Version = 1
	rel1.Info.Status = common.StatusSuperseded
	rel1.ApplyMethod = "csa" // client-side apply
	req.NoError(rollAction.cfg.Releases.Create(rel1))

	rel2 := releaseStub()
	rel2.Name = "test-release"
	rel2.Version = 2
	rel2.Info.Status = common.StatusDeployed
	rel2.ApplyMethod = "csa" // client-side apply
	req.NoError(rollAction.cfg.Releases.Create(rel2))

	// Set custom description
	customDescription := "Rollback due to critical bug in version 2"
	rollAction.Description = customDescription
	rollAction.Version = 1
	rollAction.ServerSideApply = "false" // Disable server-side apply for testing

	err := rollAction.Run("test-release")
	req.NoError(err)

	// Get the new release (version 3)
	newReleasei, err := rollAction.cfg.Releases.Get("test-release", 3)
	req.NoError(err)
	newRelease, err := releaserToV1Release(newReleasei)
	req.NoError(err)

	// Verify the custom description was set
	is.Equal(customDescription, newRelease.Info.Description)
}

func TestRollback_DefaultDescription(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	rollAction := rollbackAction(t)

	// Create two releases - version 1 (superseded) and version 2 (deployed)
	rel1 := releaseStub()
	rel1.Name = "test-release-default"
	rel1.Version = 1
	rel1.Info.Status = common.StatusSuperseded
	rel1.ApplyMethod = "csa" // client-side apply
	req.NoError(rollAction.cfg.Releases.Create(rel1))

	rel2 := releaseStub()
	rel2.Name = "test-release-default"
	rel2.Version = 2
	rel2.Info.Status = common.StatusDeployed
	rel2.ApplyMethod = "csa" // client-side apply
	req.NoError(rollAction.cfg.Releases.Create(rel2))

	// Don't set a description, rely on default
	rollAction.Version = 1
	rollAction.ServerSideApply = "false" // Disable server-side apply for testing

	err := rollAction.Run("test-release-default")
	req.NoError(err)

	// Get the new release (version 3)
	newReleasei, err := rollAction.cfg.Releases.Get("test-release-default", 3)
	req.NoError(err)
	newRelease, err := releaserToV1Release(newReleasei)
	req.NoError(err)

	// Verify the default description was set
	is.Equal("Rollback to 1", newRelease.Info.Description)
}

func TestRollback_EmptyDescription(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	rollAction := rollbackAction(t)

	// Create two releases - version 1 (superseded) and version 2 (deployed)
	rel1 := releaseStub()
	rel1.Name = "test-release-empty"
	rel1.Version = 1
	rel1.Info.Status = common.StatusSuperseded
	rel1.ApplyMethod = "csa" // client-side apply
	req.NoError(rollAction.cfg.Releases.Create(rel1))

	rel2 := releaseStub()
	rel2.Name = "test-release-empty"
	rel2.Version = 2
	rel2.Info.Status = common.StatusDeployed
	rel2.ApplyMethod = "csa" // client-side apply
	req.NoError(rollAction.cfg.Releases.Create(rel2))

	// Set empty description (should use default)
	rollAction.Description = ""
	rollAction.Version = 1
	rollAction.ServerSideApply = "false" // Disable server-side apply for testing

	err := rollAction.Run("test-release-empty")
	req.NoError(err)

	// Get the new release (version 3)
	newReleasei, err := rollAction.cfg.Releases.Get("test-release-empty", 3)
	req.NoError(err)
	newRelease, err := releaserToV1Release(newReleasei)
	req.NoError(err)

	// Verify the default description was used for empty string
	is.Equal("Rollback to 1", newRelease.Info.Description)
}

func TestRollback_DescriptionTooLong(t *testing.T) {
	req := require.New(t)

	rollAction := rollbackAction(t)

	rel1 := releaseStub()
	rel1.Name = "test-release-desc-long"
	rel1.Version = 1
	rel1.Info.Status = common.StatusSuperseded
	rel1.ApplyMethod = "csa"
	req.NoError(rollAction.cfg.Releases.Create(rel1))

	rel2 := releaseStub()
	rel2.Name = "test-release-desc-long"
	rel2.Version = 2
	rel2.Info.Status = common.StatusDeployed
	rel2.ApplyMethod = "csa"
	req.NoError(rollAction.cfg.Releases.Create(rel2))

	rollAction.Description = strings.Repeat("a", MaxDescriptionLength+1)
	rollAction.Version = 1
	rollAction.ServerSideApply = "false"

	err := rollAction.Run("test-release-desc-long")
	req.Error(err)
	req.Contains(err.Error(), "description must be")
}

func TestRollback_DescriptionAtMaxLength(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	rollAction := rollbackAction(t)

	rel1 := releaseStub()
	rel1.Name = "test-release-desc-max"
	rel1.Version = 1
	rel1.Info.Status = common.StatusSuperseded
	rel1.ApplyMethod = "csa"
	req.NoError(rollAction.cfg.Releases.Create(rel1))

	rel2 := releaseStub()
	rel2.Name = "test-release-desc-max"
	rel2.Version = 2
	rel2.Info.Status = common.StatusDeployed
	rel2.ApplyMethod = "csa"
	req.NoError(rollAction.cfg.Releases.Create(rel2))

	rollAction.Description = strings.Repeat("a", MaxDescriptionLength)
	rollAction.Version = 1
	rollAction.ServerSideApply = "false"

	err := rollAction.Run("test-release-desc-max")
	req.NoError(err)

	newReleasei, err := rollAction.cfg.Releases.Get("test-release-desc-max", 3)
	req.NoError(err)
	newRelease, err := releaserToV1Release(newReleasei)
	req.NoError(err)

	is.Equal(strings.Repeat("a", MaxDescriptionLength), newRelease.Info.Description)
}

func TestRollback_DescriptionMultiByteCharacters(t *testing.T) {
	is := assert.New(t)
	req := require.New(t)

	rollAction := rollbackAction(t)

	rel1 := releaseStub()
	rel1.Name = "test-release-desc-utf8"
	rel1.Version = 1
	rel1.Info.Status = common.StatusSuperseded
	rel1.ApplyMethod = "csa"
	req.NoError(rollAction.cfg.Releases.Create(rel1))

	rel2 := releaseStub()
	rel2.Name = "test-release-desc-utf8"
	rel2.Version = 2
	rel2.Info.Status = common.StatusDeployed
	rel2.ApplyMethod = "csa"
	req.NoError(rollAction.cfg.Releases.Create(rel2))

	// "é" is 2 bytes in UTF-8 but 1 rune
	rollAction.Description = strings.Repeat("é", MaxDescriptionLength)
	rollAction.Version = 1
	rollAction.ServerSideApply = "false"

	err := rollAction.Run("test-release-desc-utf8")
	req.NoError(err)

	newReleasei, err := rollAction.cfg.Releases.Get("test-release-desc-utf8", 3)
	req.NoError(err)
	newRelease, err := releaserToV1Release(newReleasei)
	req.NoError(err)

	is.Equal(strings.Repeat("é", MaxDescriptionLength), newRelease.Info.Description)
}

func TestRollback_FailureMarksReleaseFailed(t *testing.T) {
	const name = "rollback-fail"
	tests := []struct {
		name            string
		hookEvent       release.HookEvent
		watchErr        error
		waitErr         error
		buildErr        error
		wantErr         string
		wantDescription string
	}{
		{
			name:            "pre-rollback hook fails",
			hookEvent:       release.HookPreRollback,
			watchErr:        errors.New("hook failed"),
			wantErr:         "hook failed",
			wantDescription: `Rollback "rollback-fail" failed: hook failed`,
		},
		{
			name:            "post-rollback hook fails",
			hookEvent:       release.HookPostRollback,
			watchErr:        errors.New("hook failed"),
			wantErr:         "hook failed",
			wantDescription: `Rollback "rollback-fail" failed: hook failed`,
		},
		{
			name:            "build fails",
			buildErr:        errors.New("build failed"),
			wantErr:         "build failed",
			wantDescription: `Rollback "rollback-fail" failed: unable to build kubernetes objects from current release manifest: build failed`,
		},
		{
			// The wait failure path records its own status, which must be kept.
			name:            "wait fails",
			waitErr:         errors.New("wait failed"),
			wantErr:         "wait failed",
			wantDescription: `Release "rollback-fail" failed: wait failed`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			is := assert.New(t)
			req := require.New(t)

			rollAction := rollbackAction(t)

			rel1 := releaseStub()
			rel1.Name = name
			rel1.Version = 1
			rel1.Info.Status = common.StatusSuperseded
			if tt.hookEvent != "" {
				rel1.Hooks[0].Events = []release.HookEvent{tt.hookEvent}
			}
			req.NoError(rollAction.cfg.Releases.Create(rel1))

			rel2 := releaseStub()
			rel2.Name = name
			rel2.Version = 2
			rel2.Info.Status = common.StatusDeployed
			req.NoError(rollAction.cfg.Releases.Create(rel2))

			failer := rollAction.cfg.KubeClient.(*kubefake.FailingKubeClient)
			failer.WatchUntilReadyError = tt.watchErr
			failer.WaitError = tt.waitErr
			failer.BuildError = tt.buildErr

			rollAction.Version = 1

			err := rollAction.Run(name)
			req.ErrorContains(err, tt.wantErr)

			targeti, err := rollAction.cfg.Releases.Get(name, 3)
			req.NoError(err)
			target, err := releaserToV1Release(targeti)
			req.NoError(err)
			is.Equal(common.StatusFailed, target.Info.Status)
			is.Equal(tt.wantDescription, target.Info.Description)

			// The memory driver only recomputes labels on Create/Update, so this
			// checks that the failed status was actually written to storage.
			failed, err := rollAction.cfg.Releases.Query(map[string]string{"name": name, "owner": "helm", "status": "failed"})
			req.NoError(err)
			req.Len(failed, 1)

			currenti, err := rollAction.cfg.Releases.Get(name, 2)
			req.NoError(err)
			current, err := releaserToV1Release(currenti)
			req.NoError(err)
			is.Equal(common.StatusDeployed, current.Info.Status)
		})
	}
}
