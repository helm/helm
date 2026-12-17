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

package cache

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Two different plugin sources must not share a cache directory. The old
// key flattened "/" and ":" to "-", so a dash in one source lined up with
// a path or port separator in another and both landed in the same place.
func TestKeyDoesNotCollide(t *testing.T) {
	pairs := [][2]string{
		{"https://github.com/example/foo-bar", "https://github.com/example/foo/bar"},
		{"https://example.com:8080/plugin", "https://example.com-8080/plugin"},
		{"git@github.com:example/foo-bar", "git@github.com:example/foo/bar"},
		// The readable prefix ignores the query string; only the hash
		// of the raw source tells these two apart.
		{"https://example.com/plugin?ref=main", "https://example.com/plugin?ref=dev"},
	}
	for _, pair := range pairs {
		a, err := Key(pair[0])
		require.NoError(t, err)
		b, err := Key(pair[1])
		require.NoError(t, err)
		assert.NotEqual(t, a, b, "%q and %q should not share a cache key", pair[0], pair[1])
	}
}

func TestKeyStableAndFilesystemSafe(t *testing.T) {
	const source = "https://github.com/example/foo-bar"
	first, err := Key(source)
	require.NoError(t, err)
	second, err := Key(source)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.NotContains(t, first, "/")
	assert.NotContains(t, first, ":")
	assert.True(t, strings.HasPrefix(first, "https-github.com-example-foo-bar"))
}

// The hash suffix adds 33 characters to a single directory name, so a
// long (but realistic) source must stay well under the 255-byte
// component limit.
func TestKeyLongSourceWithinComponentLimit(t *testing.T) {
	const source = "https://plugins.example-company.internal/teams/platform-engineering/helm-plugins/repository-tools/deployment-helper"
	key, err := Key(source)
	require.NoError(t, err)
	assert.Less(t, len(key), 255)
	t.Logf("key length %d for %q", len(key), source)
}
