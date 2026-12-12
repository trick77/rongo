package retrieve

import "testing"

func TestIsDocPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"README.md", true},
		{"doc/architecture.adoc", true},
		{"CHANGELOG", true},
		{"ui/docs/examples.go", true},

		// Near misses: none of these is prose about the mechanism.
		{"backend/internal/llm/client.go", false},
		{"requirements.txt", false},
		// A prose stem on a source file is source. Without the extension in
		// the rule these read as documentation, and a question answered
		// entirely out of one of them would be told it had no code.
		{"pkg/license/license.go", false},
		{"src/main/java/com/example/Changelog.java", false},
	}
	for _, c := range cases {
		if got := IsDocPath(c.path); got != c.want {
			t.Errorf("IsDocPath(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}
