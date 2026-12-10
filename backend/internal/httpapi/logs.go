package httpapi

import (
	"net/http"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/secret"
)

// logsRoute serves GET /api/logs to two callers: the bearer of
// BACKEND_LOG_TOKEN, straight to the log and past the session gate (an agent
// reading the remote instance has no session), and an admin's session through
// requireAuth. The token is compared here and on no other route, so it reads
// the log and nothing else.
func (s *Server) logsRoute() http.Handler {
	session := s.requireAuth(http.HandlerFunc(s.handleLogs))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.deps.LogToken != "" {
			if t, ok := httpx.Bearer(r); ok && secret.Match(t, s.deps.LogToken) {
				s.serveLogs(w, r)
				return
			}
		}
		session.ServeHTTP(w, r)
	})
}

// handleLogs is the session side of logsRoute: the server log is an
// operator's, it shows every reader's questions and errors.
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	u, ok := requireUser(w, r)
	if !ok {
		return
	}
	if !u.IsAdmin {
		httpx.WriteError(w, http.StatusForbidden, "the server log is for an administrator")
		return
	}
	s.serveLogs(w, r)
}

func (s *Server) serveLogs(w http.ResponseWriter, r *http.Request) {
	if s.deps.Logs == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "server log unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.deps.Logs.ServeHTTP(w, r)
}
