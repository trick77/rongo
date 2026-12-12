package retrieve

import "testing"

func TestIsTestPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"backend/internal/llm/client_test.go", true},
		{"src/main/java/com/example/SessionHeaderTest.java", true},
		{"api/Handlers/OrderTests.cs", true},
		{"app/models/user_spec.rb", true},
		{"ui/src/Clarify.test.tsx", true},
		{"svc/test_handler.py", true},
		{"backend/internal/store/testdata/seed.sql", true},
		{"src/test/java/com/example/Thing.java", true},
		{"ui/__tests__/render.js", true},

		// Near misses: none of these is test code.
		{"backend/internal/retrieve/latest.go", false},
		{"backend/internal/ask/contest.go", false},
		{"spec/openapi.yaml", false},
		{"api/openapi.spec.yaml", false},
	}
	for _, c := range cases {
		if got := IsTestPath(c.path); got != c.want {
			t.Errorf("IsTestPath(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}
