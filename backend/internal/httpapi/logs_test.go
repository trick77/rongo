package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/trick77/rongo/internal/auth"
	"github.com/trick77/rongo/internal/store/storetest"
)

const (
	testLogToken   = "log-0123456789abcdef0123456789abcdef"
	testAdminToken = "admin-0123456789abcdef0123456789abcd"
)

// fakeLogs answers 200 "logs" for whoever reaches it.
var fakeLogs = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte("logs"))
})

// logsServer is token mode, so no caller is admitted without credentials.
func logsServer(t *testing.T, logToken string) *Server {
	t.Helper()
	return NewServer(Deps{Auth: auth.NewService(storetest.Open(t, 4), "token", testAdminToken),
		Logs: fakeLogs, LogToken: logToken, Repos: fakeRepos{}})
}

func call(srv *Server, method, path, bearer string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestLogs_access(t *testing.T) {
	srv := logsServer(t, testLogToken)
	cases := []struct {
		name, method, path, bearer string
		want                       int
	}{
		{"log token reads the log", http.MethodGet, "/api/logs?level=warn", testLogToken, http.StatusOK},
		{"log token, HEAD", http.MethodHead, "/api/logs", testLogToken, http.StatusOK},
		{"admin reads the log", http.MethodGet, "/api/logs", testAdminToken, http.StatusOK},
		{"no credentials", http.MethodGet, "/api/logs", "", http.StatusUnauthorized},
		{"wrong token", http.MethodGet, "/api/logs", testLogToken + "x", http.StatusUnauthorized},
		{"log token opens nothing else", http.MethodGet, "/api/repos", testLogToken, http.StatusUnauthorized},
		{"log token never writes", http.MethodPost, "/api/repos/reindex", testLogToken, http.StatusUnauthorized},
		// The SPA's catch-all takes every other method.
		{"no write on the log route", http.MethodPost, "/api/logs", testLogToken, http.StatusNotFound},
	}
	for _, c := range cases {
		if rec := call(srv, c.method, c.path, c.bearer); rec.Code != c.want {
			t.Errorf("%s: %s %s = %d, want %d (%s)", c.name, c.method, c.path, rec.Code, c.want, rec.Body)
		}
	}
}

func TestLogs_withoutALogTokenNoBearerReads(t *testing.T) {
	srv := logsServer(t, "")
	if rec := call(srv, http.MethodGet, "/api/logs", testLogToken); rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
	if rec := call(srv, http.MethodGet, "/api/logs", testAdminToken); rec.Code != http.StatusOK {
		t.Errorf("admin: status = %d, want 200", rec.Code)
	}
}

func TestLogs_isTheAdminsToRead(t *testing.T) {
	srv := NewServer(Deps{Auth: devAuth(t), Logs: fakeLogs})
	for admin, want := range map[bool]int{false: http.StatusForbidden, true: http.StatusOK} {
		req := httptest.NewRequest(http.MethodGet, "/api/logs", nil)
		req = req.WithContext(auth.WithUser(req.Context(), auth.User{ID: 1, Subject: "someone", IsAdmin: admin}))
		rec := httptest.NewRecorder()
		// Straight at the handler: every header mode of the middleware admits
		// an admin, the handler's own gate is under test.
		srv.handleLogs(rec, req)
		if rec.Code != want {
			t.Errorf("admin=%v: status %d, want %d", admin, rec.Code, want)
		}
	}
}

func TestLogs_withoutAStoreAnswers503(t *testing.T) {
	srv := NewServer(Deps{Auth: auth.NewService(storetest.Open(t, 4), "token", testAdminToken),
		LogToken: testLogToken})
	if rec := call(srv, http.MethodGet, "/api/logs", testLogToken); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
}
