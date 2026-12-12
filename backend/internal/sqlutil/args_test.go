package sqlutil

import "testing"

func TestArgs(t *testing.T) {
	got := Args([]string{"a", "b"})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("Args = %v", got)
	}
}
