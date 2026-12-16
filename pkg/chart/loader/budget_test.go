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

package loader

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBudgetedReaderCheckRemaining(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		max       int64
		remaining int64
		size      int64
		wantErr   string
	}{
		"size below remaining budget succeeds": {
			max:       10,
			remaining: 10,
			size:      9,
		},
		"size equal to remaining budget succeeds": {
			max:       10,
			remaining: 10,
			size:      10,
		},
		"size above remaining budget returns configured maximum": {
			max:       10,
			remaining: 4,
			size:      5,
			wantErr:   "chart exceeds maximum decompressed size of 10 bytes",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := &BudgetedReader{maxBytes: test.max, remainingBytes: test.remaining}

			err := r.checkRemainingBytes(test.size)

			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got: %v", err)
				}
			} else if err == nil || err.Error() != test.wantErr {
				t.Fatalf("expected error %q, got: %v", test.wantErr, err)
			}
			if r.remainingBytes != test.remaining {
				t.Errorf("expected remaining=%d, got %d", test.remaining, r.remainingBytes)
			}
		})
	}
}

func TestBudgetedReader_ExactFit(t *testing.T) {
	r := NewBudgetedReader(10, MaxChartTarEntryCount)
	data, err := r.ReadWithBudget(bytes.NewReader(bytes.Repeat([]byte("a"), 10)), 10)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if len(data) != 10 {
		t.Errorf("expected 10 bytes, got %d", len(data))
	}
	if r.remainingBytes != 0 {
		t.Errorf("expected 0 remaining, got %d", r.remainingBytes)
	}
}

func TestBudgetedReader_DeclaredSizeOverBudget(t *testing.T) {
	r := NewBudgetedReader(10, MaxChartTarEntryCount)
	_, err := r.ReadWithBudget(bytes.NewReader(bytes.Repeat([]byte("a"), 11)), 11)
	if err == nil {
		t.Fatal("expected an error for a declared size over budget")
	}
	if !strings.Contains(err.Error(), "maximum decompressed size") {
		t.Errorf("expected budget error, got: %v", err)
	}
	// Budget must be untouched when the read is rejected up front.
	if r.remainingBytes != 10 {
		t.Errorf("expected budget untouched at 10, got %d", r.remainingBytes)
	}
}

// A source that under-reports its size (e.g. a lying tar header) must still be
// caught by the actual-bytes check.
func TestBudgetedReader_LyingSize(t *testing.T) {
	r := NewBudgetedReader(10, MaxChartTarEntryCount)
	_, err := r.ReadWithBudget(bytes.NewReader(bytes.Repeat([]byte("a"), 20)), 5)
	if err == nil {
		t.Fatal("expected an error for a source that under-reports its size")
	}
	if !strings.Contains(err.Error(), "maximum decompressed size") {
		t.Errorf("expected budget error, got: %v", err)
	}
}

// The budget is cumulative across successive reads.
func TestBudgetedReader_CumulativeAcrossReads(t *testing.T) {
	r := NewBudgetedReader(10, MaxChartTarEntryCount)

	if _, err := r.ReadWithBudget(strings.NewReader("aaaaaa"), 6); err != nil { // 6 bytes, 4 remaining
		t.Fatalf("expected no error, got: %v", err)
	}
	if r.remainingBytes != 4 {
		t.Errorf("expected 4 remaining, got %d", r.remainingBytes)
	}

	if _, err := r.ReadWithBudget(strings.NewReader("bbb"), 3); err != nil { // 3 bytes, 1 remaining
		t.Fatalf("expected no error, got: %v", err)
	}
	if r.remainingBytes != 1 {
		t.Errorf("expected 1 remaining, got %d", r.remainingBytes)
	}

	_, err := r.ReadWithBudget(strings.NewReader("cc"), 2) // over the remaining budget
	if err == nil {
		t.Fatal("expected an error once the cumulative budget is exhausted")
	}
	if !strings.Contains(err.Error(), "maximum decompressed size") {
		t.Errorf("expected budget error, got: %v", err)
	}
}

func TestReadFileWithBudget(t *testing.T) {
	dir := t.TempDir()

	writeFile := func(t *testing.T, name string, size int) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	tcs := []struct {
		name  string
		check func(t *testing.T)
	}{
		{
			name: "reads file and decrements budget",
			check: func(t *testing.T) {
				t.Helper()
				p := writeFile(t, "small.txt", 100)
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatalf("failed to stat %s: %v", p, err)
				}
				limit := int64(1000)

				br := NewBudgetedReader(limit, MaxChartTarEntryCount)
				data, err := br.ReadFileWithBudget(p, fi.Size())
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if len(data) != 100 {
					t.Fatalf("expected 100 bytes, got %d", len(data))
				}
				if br.remainingBytes != 900 {
					t.Fatalf("expected remaining=900, got %d", br.remainingBytes)
				}
			},
		},
		{
			name: "rejects file exceeding budget",
			check: func(t *testing.T) {
				t.Helper()
				p := writeFile(t, "big.txt", 500)
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatalf("failed to stat %s: %v", p, err)
				}
				limit := int64(100)

				br := NewBudgetedReader(limit, MaxChartTarEntryCount)
				_, err = br.ReadFileWithBudget(p, fi.Size())
				if err == nil {
					t.Fatal("expected error for file exceeding budget")
				}
				expectedErr := fmt.Sprintf("chart exceeds maximum decompressed size of %d bytes", limit)
				if err.Error() != expectedErr {
					t.Fatalf("expected %q, got %q", expectedErr, err.Error())
				}
				if br.remainingBytes != 100 {
					t.Fatalf("budget should not change on rejection, got %d", br.remainingBytes)
				}
			},
		},
		{
			name: "tracks budget across multiple reads",
			check: func(t *testing.T) {
				t.Helper()
				remaining := int64(250)

				br := NewBudgetedReader(remaining, MaxChartTarEntryCount)
				for i := range 3 {
					p := writeFile(t, fmt.Sprintf("f%d.txt", i), 80)
					fi, err := os.Stat(p)
					if err != nil {
						t.Fatalf("failed to stat %s: %v", p, err)
					}
					if _, err := br.ReadFileWithBudget(p, fi.Size()); err != nil {
						t.Fatalf("read %d: unexpected error: %v", i, err)
					}
				}
				if br.remainingBytes != 10 {
					t.Fatalf("expected remaining=10, got %d", br.remainingBytes)
				}

				p := writeFile(t, "over.txt", 20)
				fi, err := os.Stat(p)
				if err != nil {
					t.Fatalf("failed to stat %s: %v", p, err)
				}
				_, err = br.ReadFileWithBudget(p, fi.Size())
				if err == nil {
					t.Fatal("expected error when cumulative reads exceed budget")
				}
			},
		},
	}

	for _, tc := range tcs {
		t.Run(tc.name, tc.check)
	}
}

// The tar entry count may reach the limit, and fails one entry past it.
func TestBudgetedReader_TarEntryCountCap(t *testing.T) {
	r := NewBudgetedReader(1024, 2)
	for i := 0; i < 2; i++ {
		if err := r.countTarEntry(); err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
	}

	err := r.countTarEntry()
	if err == nil {
		t.Fatal("expected an error past the tar entry limit")
	}
	if !strings.Contains(err.Error(), "more than 2 tar entries") {
		t.Errorf("expected tar entry error, got: %v", err)
	}
}

// Counting tar entries is separate from the size budget and must not draw it
// down.
func TestBudgetedReader_TarEntryCountLeavesSizeBudget(t *testing.T) {
	r := NewBudgetedReader(1024, 10)
	for i := 0; i < 10; i++ {
		if err := r.countTarEntry(); err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
	}
	if r.remainingBytes != 1024 {
		t.Errorf("expected the size budget untouched at 1024, got %d", r.remainingBytes)
	}
}
