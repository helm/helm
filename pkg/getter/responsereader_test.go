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
	"errors"
	"io"
	"strings"
	"testing"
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

			if string(got) != test.wantBody {
				t.Errorf("got body %q, want %q", got, test.wantBody)
			}
			if !test.wantError {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}

			var maxErr *maxResponseBytesError
			if !errors.As(err, &maxErr) {
				t.Fatalf("expected *maxResponseBytesError, got %v", err)
			}
			if maxErr.Limit != test.wantLimit {
				t.Errorf("got limit %d, want %d", maxErr.Limit, test.wantLimit)
			}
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
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != 4 || !bytes.Equal(buf, []byte("abcd")) {
			t.Fatalf("got n=%d buf=%q, want n=4 buf=%q", n, buf, "abcd")
		}
	}

	{
		buf := make([]byte, 1)
		n, err := r.Read(buf)
		if n != 0 {
			t.Errorf("got n=%d, want 0", n)
		}
		var maxErr *maxResponseBytesError
		if !errors.As(err, &maxErr) {
			t.Fatalf("expected *maxResponseBytesError, got %v", err)
		}
		if *maxErr != (maxResponseBytesError{Limit: 4}) {
			t.Errorf("got %+v, want Limit 4", *maxErr)
		}
	}
}

func TestMaxResponseBytesReaderErrorIsSticky(t *testing.T) {
	t.Parallel()

	r := newMaxResponseBytesReader(io.NopCloser(strings.NewReader("abcde")), 4)
	defer r.Close()

	_, firstErr := io.ReadAll(r)
	if firstErr == nil {
		t.Fatal("expected an error reading past the limit")
	}

	buf := make([]byte, 1)
	n, secondErr := r.Read(buf)

	if n != 0 {
		t.Errorf("got n=%d, want 0", n)
	}
	if !errors.Is(secondErr, firstErr) {
		t.Errorf("second read error %v is not the first error %v", secondErr, firstErr)
	}
}

func TestMaxResponseBytesReaderCloseClosesUnderlyingReader(t *testing.T) {
	t.Parallel()

	underlying := &closeTrackingReader{Reader: bytes.NewReader(nil)}
	r := newMaxResponseBytesReader(underlying, 1)
	defer r.Close()

	if err := r.Close(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !underlying.closed {
		t.Error("underlying reader was not closed")
	}
}

type closeTrackingReader struct {
	io.Reader
	closed bool
}

func (r *closeTrackingReader) Close() error {
	r.closed = true
	return nil
}
