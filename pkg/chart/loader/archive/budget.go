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

package archive

import (
	"fmt"
	"io"
	"math"
	"os"
)

// BudgetedReader tracks a shared size and entry budgets across a chart load from a tar archive.
//
// A single BudgetedReader is threaded through the loading of an entire chart
// tree — the top-level archive and every nested subchart archive/directory —
// so that the maximum decompressed size applies cumulatively to the whole tree
// rather than being reset for each archive. This prevents an attacker from
// spreading memory pressure across many small archives (deeply nested or wide)
// to bypass a per-archive limit.
type BudgetedReader struct {
	maxBytes         int64
	remainingBytes   int64
	maxEntries       int
	remainingEntries int
}

// NewBudgetedReader returns a BudgetedReader that permits up to limit bytes and entries to
// be read in total across all calls.
func NewBudgetedReader(limitBytes int64, limitEntries int) *BudgetedReader {
	return &BudgetedReader{maxBytes: limitBytes, remainingBytes: limitBytes, maxEntries: limitEntries, remainingEntries: limitEntries}
}

// countTarEntry records one more tar entry read, failing once the total across
// the chart tree exceeds the tar entry limit.
func (r *BudgetedReader) countTarEntry() error {
	r.remainingEntries--
	if r.remainingEntries < 0 {
		return fmt.Errorf("chart contains more than %d tar entries", r.maxEntries)
	}
	return nil
}

// checkRemaining checks if size will exceed remaining budget and returns an error if so
func (r *BudgetedReader) checkRemainingBytes(size int64) error {
	if size > r.remainingBytes {
		return fmt.Errorf("chart exceeds maximum decompressed size of %d bytes", r.maxBytes)
	}

	return nil
}

// ReadFileWithBudget reads a file and decrements the remaining budget by the bytes read.
// It returns an error if the total would exceed the configured maximum.
// The read is capped so a file that grows between stat and read cannot cause
// unbounded memory allocation.
func (r *BudgetedReader) ReadFileWithBudget(path string, size int64) ([]byte, error) {
	if err := r.checkRemainingBytes(size); err != nil {
		return nil, err
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	return r.ReadWithBudget(f, size)
}

// ReadWithBudget reads from src, charging the bytes read against the shared
// budget. size is the declared (expected) size of the content, used as an early
// check. The actual number of bytes read is verified against the remaining
// budget so a source that lies about its size (e.g. a tar header claiming a
// smaller size than the payload) cannot exceed the limit.
func (r *BudgetedReader) ReadWithBudget(src io.Reader, size int64) ([]byte, error) {
	if err := r.checkRemainingBytes(size); err != nil {
		return nil, err
	}

	// Read one byte past the remaining budget so we can detect a source whose
	// real length exceeds what it declared.
	// Clamp to avoid int64 overflow when r.remaining is near math.MaxInt64.
	limit := r.remainingBytes
	if limit < math.MaxInt64 {
		limit++
	}

	data, err := io.ReadAll(io.LimitReader(src, limit))
	if err != nil {
		return nil, err
	}

	if int64(len(data)) > r.remainingBytes {
		return nil, fmt.Errorf("chart exceeds maximum decompressed size of %d bytes", r.maxBytes)
	}

	r.remainingBytes -= int64(len(data))
	return data, nil
}
