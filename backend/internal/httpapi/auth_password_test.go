package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trick77/rongo/internal/auth"
	"github.com/trick77/rongo/internal/store/storetest"
	"golang.org/x/crypto/bcrypt"
)

func passwordAuth(t *testing.T) *auth.Service {
	t.Helper()
	svc := auth.NewService(storetest.Open(t, 4), "password", "")
	hash, err := bcrypt.GenerateFromPassword([]byte("hunter2"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if err := svc.SetPasswordAccount("admin", string(hash)); err != nil {
		t.Fatalf("SetPasswordAccount: %v", err)
	}
	return svc
}

// passwordServer is a server in password mode with kit's sessions.
func passwordServer(t *testing.T) *Server {
	t.Helper()
	svc := passwordAuth(t)
	return NewServer(Deps{Auth: svc, Sessions: testSessions(t, svc, "")})
}

func postPassword(srv *Server, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/auth/password", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return do(srv, req)
}

func TestAuthPassword_setsTheSessionCookie(t *testing.T) {
	srv := passwordServer(t)

	rec := postPassword(srv, `{"username":"admin","password":"hunter2"}`)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	c := cookie(t, rec, auth.SessionCookie)
	if !c.Secure || !c.HttpOnly {
		t.Errorf("cookie = %+v, want Secure and HttpOnly", c)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.AddCookie(c)
	if me := do(srv, req); me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"is_admin":true`) {
		t.Errorf("/api/me with the cookie = %d %s, want the admin account", me.Code, me.Body.String())
	}
}

func TestAuthPassword_answersOneGeneric401(t *testing.T) {
	srv := passwordServer(t)
	for name, body := range map[string]string{
		"wrong user":     `{"username":"root","password":"hunter2"}`,
		"wrong password": `{"username":"admin","password":"hunter3"}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := postPassword(srv, body)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			if cs := rec.Result().Cookies(); len(cs) != 0 {
				t.Errorf("a rejected login set cookies: %+v", cs)
			}
			// The brake between attempts; the gap is short, not zero.
			time.Sleep(loginGap)
		})
	}
}

func TestAuthLogin_passwordModeRedirectsToTheForm(t *testing.T) {
	srv := passwordServer(t)

	rec := do(srv, httptest.NewRequest(http.MethodGet, "/api/auth/login", nil))

	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/?login=password" {
		t.Fatalf("response = %d %q, want 302 to /?login=password", rec.Code, rec.Header().Get("Location"))
	}
}
