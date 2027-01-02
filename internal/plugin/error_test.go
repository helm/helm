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

package plugin

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestInvokeExecError(t *testing.T) {
	t.Run("with underlying error", func(t *testing.T) {
		baseErr := errors.New(`plugin "foo" exited with error`)
		err := &InvokeExecError{
			ExitCode: 2,
			Err:      baseErr,
		}

		assert.Equal(t, `plugin "foo" exited with error`, err.Error())
		assert.ErrorIs(t, err, baseErr)
	})

	t.Run("with nil underlying error", func(t *testing.T) {
		err := &InvokeExecError{
			ExitCode: 42,
		}

		assert.Equal(t, "plugin exited with error (exit code 42)", err.Error())
		assert.NoError(t, err.Unwrap())
	})

	t.Run("nil receiver", func(t *testing.T) {
		var err *InvokeExecError

		assert.Equal(t, "<nil>", err.Error())
		assert.NoError(t, err.Unwrap())
	})
}
