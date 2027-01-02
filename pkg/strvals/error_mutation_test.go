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

package strvals

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseErrorsDoNotMutateDest(t *testing.T) {
	t.Run("ParseIntoFile keeps existing value on reader error", func(t *testing.T) {
		dest := map[string]any{"secret": "original"}
		err := ParseIntoFile("secret=missing.txt", dest, func([]rune) (any, error) {
			return nil, errors.New("file not found")
		})
		require.Error(t, err)
		assert.Equal(t, map[string]any{"secret": "original"}, dest)
	})

	t.Run("ParseInto keeps value when key ends with comma", func(t *testing.T) {
		dest := map[string]any{"secret": "original"}
		err := ParseInto("secret,", dest)
		require.Error(t, err)
		assert.Equal(t, map[string]any{"secret": "original"}, dest)
	})

	t.Run("ParseInto keeps nested value when key ends with comma", func(t *testing.T) {
		dest := map[string]any{"a": map[string]any{"b": "original"}}
		err := ParseInto("a.b,", dest)
		require.Error(t, err)
		assert.Equal(t, map[string]any{"a": map[string]any{"b": "original"}}, dest)
	})

	t.Run("ParseInto keeps list element on nested key error", func(t *testing.T) {
		dest := map[string]any{"list": []any{"keep"}}
		err := ParseInto("list[0].broken", dest)
		require.Error(t, err)
		assert.Equal(t, map[string]any{"list": []any{"keep"}}, dest)
	})

	t.Run("ParseLiteralInto keeps list element on nested key error", func(t *testing.T) {
		dest := map[string]any{"list": []any{"keep"}}
		err := ParseLiteralInto("list[0].broken", dest)
		require.Error(t, err)
		assert.Equal(t, map[string]any{"list": []any{"keep"}}, dest)
	})

	t.Run("ParseInto does not insert a list on invalid index", func(t *testing.T) {
		dest := map[string]any{}
		err := ParseInto("list[-1]=foo", dest)
		require.Error(t, err)
		assert.Empty(t, dest)
	})

	t.Run("ParseLiteralInto does not insert a list on invalid index", func(t *testing.T) {
		dest := map[string]any{}
		err := ParseLiteralInto("list[-1]=foo", dest)
		require.Error(t, err)
		assert.Empty(t, dest)
	})
}
