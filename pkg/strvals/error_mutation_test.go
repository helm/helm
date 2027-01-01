package strvals

import (
	"errors"
	"testing"
)

func TestParseIntoFileDoesNotClobberExistingKeyOnReaderError(t *testing.T) {
	dest := map[string]any{"secret": "original"}
	err := ParseIntoFile("secret=missing.txt", dest, func(_ []rune) (any, error) {
		return nil, errors.New("file not found")
	})
	if err == nil {
		t.Fatal("expected reader error, got nil")
	}
	if dest["secret"] != "original" {
		t.Fatalf("expected secret to remain original, got %#v", dest["secret"])
	}
}

func TestParseIntoDoesNotClobberListElementOnNestedKeyError(t *testing.T) {
	dest := map[string]any{"list": []any{"keep"}}
	err := ParseInto("list[0].broken", dest)
	if err == nil {
		t.Fatal("expected parse error, got nil")
	}
	got := dest["list"].([]any)[0]
	if got != "keep" {
		t.Fatalf("expected list element to remain %q, got %#v", "keep", got)
	}
}

func TestParseIntoDoesNotInsertListOnIndexError(t *testing.T) {
	dest := map[string]any{}
	err := ParseInto("list[-1]=foo", dest)
	if err == nil {
		t.Fatal("expected negative index error, got nil")
	}
	if _, exists := dest["list"]; exists {
		t.Fatalf("expected no list key after failed parse, got %#v", dest["list"])
	}
}
