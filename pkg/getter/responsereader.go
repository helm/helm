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

import "io"

// newMaxResponseBytesReader is similar to io.LimitReader but is intended for
// limiting the size of HTTP response bodies. Its result is a ReadCloser,
// returns a non-nil error of type *maxResponseBytesError for a Read beyond the
// limit, and closes the underlying reader when its Close method is called.
//
// (adapted from http.MaxBytesReader in the Go standard library for client response bodies).
func newMaxResponseBytesReader(r io.ReadCloser, maxBytes uint64) io.ReadCloser {
	return &maxResponseBytesReader{r: r, remainingBytes: maxBytes, maxBytes: maxBytes}
}

// maxResponseBytesError is returned by newMaxResponseBytesReader when its read
// limit is exceeded.
type maxResponseBytesError struct {
	Limit uint64
}

func (e *maxResponseBytesError) Error() string {
	return "response body too large"
}

type maxResponseBytesReader struct {
	r              io.ReadCloser // underlying reader
	remainingBytes uint64        // max bytes initially, for maxResponseBytesError
	maxBytes       uint64        // max bytes remaining
	err            error         // sticky error
}

func (l *maxResponseBytesReader) Read(p []byte) (n int, err error) {
	if l.err != nil {
		return 0, l.err
	}
	if len(p) == 0 {
		return 0, nil
	}
	// A 32KB byte read with only 5 bytes remaining does not need to
	// read 32KB. 6 bytes will answer the question of whether we hit the limit or go past it.
	// 0 < len(p) < 2^64 - 1
	if uint64(len(p))-1 > l.remainingBytes {
		p = p[:l.remainingBytes+1]
	}
	n, err = l.r.Read(p)

	if uint64(n) <= l.remainingBytes {
		l.remainingBytes -= uint64(n)
		l.err = err
		return n, err
	}

	n = int(l.remainingBytes)
	l.remainingBytes = 0
	l.err = &maxResponseBytesError{Limit: l.maxBytes}
	return n, l.err
}

func (l *maxResponseBytesReader) Close() error {
	return l.r.Close()
}
