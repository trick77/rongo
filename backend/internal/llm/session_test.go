package llm

import (
	"context"
	"testing"
)

// TestWithThreadID: id 0 means "no thread", not thread number zero, so a turn
// that resolved no thread leaves the context unmarked.
func TestWithThreadID(t *testing.T) {
	if got := ThreadID(WithThreadID(context.Background(), 0)); got != "" {
		t.Errorf("ThreadID(0) = %q, want empty", got)
	}
	if got := ThreadID(WithThreadID(context.Background(), 42)); got != "42" {
		t.Errorf("ThreadID(42) = %q, want %q", got, "42")
	}
}
