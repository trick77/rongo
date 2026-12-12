package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/threads"
)

func TestReader_noUserIs401(t *testing.T) {
	s := &Server{deps: Deps{Threads: &threads.Store{}}}
	rec := httptest.NewRecorder()

	if _, ok := s.reader(rec, httptest.NewRequest(http.MethodGet, "/", nil)); ok {
		t.Fatal("reader = ok with no user")
	}
	if rec.Code != http.StatusUnauthorized || strings.TrimSpace(rec.Body.String()) != `{"error":"unauthorized"}` {
		t.Errorf("got %d %q, want 401 unauthorized", rec.Code, rec.Body.String())
	}
}
