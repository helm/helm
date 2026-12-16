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

package getter

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMaxResponseBytesReader(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		body      string
		limit     uint64
		wantBody  string
		wantError bool
		wantLimit uint64
	}{
		"body below limit succeeds": {
			body:     "abc",
			limit:    4,
			wantBody: "abc",
		},
		"body at limit succeeds": {
			body:     "abcd",
			limit:    4,
			wantBody: "abcd",
		},
		"body over limit returns limited bytes and error": {
			body:      "abcde",
			limit:     4,
			wantBody:  "abcd",
			wantError: true,
			wantLimit: 4,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := newMaxResponseBytesReader(io.NopCloser(strings.NewReader(test.body)), test.limit)
			defer r.Close()

			got, err := io.ReadAll(r)

			assert.Equal(t, test.wantBody, string(got))
			if !test.wantError {
				require.NoError(t, err)
				return
			}

			var maxErr *maxResponseBytesError
			require.ErrorAs(t, err, &maxErr)
			assert.Equal(t, test.wantLimit, maxErr.Limit)
		})
	}
}

func TestMaxResponseBytesReaderErrorReadBoundary(t *testing.T) {
	t.Parallel()

	r := newMaxResponseBytesReader(io.NopCloser(strings.NewReader("abcde")), 4)
	defer r.Close()

	{
		buf := make([]byte, 4)
		n, err := r.Read(buf)
		require.NoError(t, err)
		assert.Equal(t, 4, n)
		assert.Equal(t, []byte("abcd"), buf)
	}

	{
		buf := make([]byte, 1)
		n, err := r.Read(buf)
		assert.Zero(t, n)
		var maxErr *maxResponseBytesError
		require.ErrorAs(t, err, &maxErr)
		assert.Equal(t, maxResponseBytesError{Limit: 4}, *maxErr)
	}
}

func TestMaxResponseBytesReaderErrorIsSticky(t *testing.T) {
	t.Parallel()

	r := newMaxResponseBytesReader(io.NopCloser(strings.NewReader("abcde")), 4)
	defer r.Close()

	_, firstErr := io.ReadAll(r)
	require.Error(t, firstErr)

	buf := make([]byte, 1)
	n, secondErr := r.Read(buf)

	assert.Zero(t, n)
	assert.ErrorIs(t, secondErr, firstErr)
}

func TestMaxResponseBytesReaderCloseClosesUnderlyingReader(t *testing.T) {
	t.Parallel()

	underlying := &closeTrackingReader{Reader: bytes.NewReader(nil)}
	r := newMaxResponseBytesReader(underlying, 1)
	defer r.Close()

	require.NoError(t, r.Close())
	assert.True(t, underlying.closed)
}

type closeTrackingReader struct {
	io.Reader
	closed bool
}

func (r *closeTrackingReader) Close() error {
	r.closed = true
	return nil
}
