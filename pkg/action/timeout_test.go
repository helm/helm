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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNegativeTimeoutRejected(t *testing.T) {
	t.Run("install", func(t *testing.T) {
		instAction := installAction(t)
		instAction.Timeout = -time.Second
		_, err := instAction.Run(buildChart(), map[string]any{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "timeout must not be negative")
	})
	t.Run("upgrade", func(t *testing.T) {
		upAction := upgradeAction(t)
		upAction.Timeout = -time.Second
		_, err := upAction.Run("previous-release", buildChart(), map[string]any{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "timeout must not be negative")
	})
	t.Run("rollback", func(t *testing.T) {
		rollAction := rollbackAction(t)
		rollAction.Timeout = -time.Second
		err := rollAction.Run("previous-release")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "timeout must not be negative")
	})
	t.Run("uninstall", func(t *testing.T) {
		unAction := uninstallAction(t)
		unAction.Timeout = -time.Second
		_, err := unAction.Run("previous-release")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "timeout must not be negative")
	})
	t.Run("release testing", func(t *testing.T) {
		testAction := NewReleaseTesting(actionConfigFixture(t))
		testAction.Timeout = -time.Second
		_, _, err := testAction.Run("previous-release")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "timeout must not be negative")
	})
}
