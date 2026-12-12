package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trick77/rongo/web"
)

func TestSPA_fallsBackForClientRoutes(t *testing.T) {
	// Given: the SPA owns its own routing, so the paths it has a page for must
	// return index.html rather than 404 — including a thread address, which is
	// checked by shape here because this handler has no session and no
	// database, and answering "no such thread" would tell anyone which
	// addresses are real.
	srv := NewServer(Deps{})

	for _, path := range []string{"/new", "/threads", "/projects", "/shared", "/memory", "/thread/v76BBy2b1nMYOFl2Lnm9JQ", "/share/kd8Qw1rZx3Yv9pLmN0aB_c"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		// Unbuilt, kit answers an app route with the placeholder as a 503; a
		// share page is rongo's own answer and stays 200.
		want := http.StatusOK
		if !web.HasBuiltIndex() && !strings.HasPrefix(path, "/share/") {
			want = http.StatusServiceUnavailable
		}
		if rec.Code != want {
			t.Errorf("%s: status = %d, want %d", path, rec.Code, want)
		}
	}
}

// A path the app has no page for is a real 404, not 200 and a shell that
// quietly renders the unasked question. A soft 404 tells the reader, a crawler
// and a monitor that the link worked.
//
// "/thread/19" is on this list for good: threads were addressed by row number
// for one release, and those URLs are not redirected — a redirect would keep
// the counter reachable for ever.
func TestSPA_aPathTheAppHasNoPageForIsNotFound(t *testing.T) {
	srv := NewServer(Deps{})

	for _, path := range []string{
		"/threads/42", "/nope", "/thread/", "/thread/19", "/thread/abc",
		"/thread/v76BBy2b1nMYOFl2Lnm9JQx", "/thread/v76BBy2b1nMYOFl2Lnm9J.", "/share/", "/share/kd8Qw1rZ",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want %d", path, rec.Code, http.StatusNotFound)
		}
	}
}
