package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/trick77/rongo/internal/logstore"
	"github.com/trick77/rongo/internal/threads"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/secret"
)

// handleLogs is GET /api/logs, for the bearer of BACKEND_LOG_TOKEN alone: an
// agent reading the remote instance has no session. No session reads it, not
// even an admin's: the authenticating proxy in front has to let this path
// through without its login for the bearer to arrive, and on such a path
// X-Forwarded-User is whatever the client sent. The token is compared for
// this route and handleLogThread and no other (logTokenPresented): it reads
// the log and, one at a time by its address, a thread in full, so an
// operator's agent can diagnose a thread its reader rated.
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if !s.logTokenPresented(r) {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	s.serveLogs(w, r)
}

// logTokenPresented reports whether r carries BACKEND_LOG_TOKEN as its
// bearer. No token configured admits nobody.
func (s *Server) logTokenPresented(r *http.Request) bool {
	if s.deps.LogToken == "" {
		return false
	}
	t, ok := httpx.Bearer(r)
	return ok && secret.Match(t, s.deps.LogToken)
}

// threadLogs is the log store's per-thread read; *logstore.Store has it.
type threadLogs interface {
	ThreadPage(ctx context.Context, thread string, limit int) (logstore.Page, error)
}

// threadLogLimit is how many of a thread's newest log records the thread read
// carries.
const threadLogLimit = 500

// threadLog is GET /api/logs/threads/{id}: one thread as its owner sees it,
// their verdict on it, and the log lines its turns wrote. Texts verbatim: the
// reader's words are what a diagnosis needs. The owner's subject stays out,
// and no field carries the row id; each log record keeps its thread attr,
// though, the same row number GET /api/logs already shows an operator.
type threadLog struct {
	Thread   threads.Thread    `json:"thread"`
	Messages []threads.Message `json:"messages"`
	Feedback *threads.Feedback `json:"feedback"`
	Logs     logstore.Page     `json:"logs"`
}

// handleLogThread answers the log token alone: no session, not even an
// admin's, reads a thread it does not own through here.
func (s *Server) handleLogThread(w http.ResponseWriter, r *http.Request) {
	if !s.logTokenPresented(r) {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if s.deps.Threads == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "threads unavailable")
		return
	}
	ctx := r.Context()
	id, found, err := s.deps.Threads.Resolve(ctx, r.PathValue("id"))
	if err != nil {
		serverError(w, r, "resolve thread failed", err)
		return
	}
	var subject string
	if found {
		subject, found, err = s.deps.Threads.Owner(ctx, id)
		if err != nil {
			serverError(w, r, "read thread owner failed", err)
			return
		}
	}
	var out threadLog
	if found {
		out.Thread, found, err = s.deps.Threads.Get(ctx, subject, id)
		if err != nil {
			serverError(w, r, "read thread failed", err)
			return
		}
	}
	if !found {
		httpx.WriteError(w, http.StatusNotFound, "no such thread")
		return
	}
	if out.Messages, err = s.deps.Threads.Messages(ctx, subject, id); err != nil {
		serverError(w, r, "read thread failed", err)
		return
	}
	priceUsage(out.Messages)
	fb, rated, err := s.deps.Threads.Feedback(ctx, subject, id)
	if err != nil {
		serverError(w, r, "read feedback failed", err)
		return
	}
	if rated {
		out.Feedback = &fb
	}
	out.Logs = logstore.Page{Records: []logstore.PageRecord{}}
	if l, ok := s.deps.Logs.(threadLogs); ok {
		if out.Logs, err = l.ThreadPage(ctx, strconv.FormatInt(id, 10), threadLogLimit); err != nil {
			serverError(w, r, "read thread log failed", err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

func (s *Server) serveLogs(w http.ResponseWriter, r *http.Request) {
	if s.deps.Logs == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "server log unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.deps.Logs.ServeHTTP(w, r)
}
