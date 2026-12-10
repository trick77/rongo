package httpapi

import (
	"context"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/trick77/rongo/internal/threads"
	"github.com/trick77/ship/kit/httpx"
)

// feedbackRequest is the verdict the reader clicked and, with a thumbs down,
// what the answer should have done instead. The answers it covers are not
// part of it: the server pins the verdict to the newest finished answer,
// whatever the browser had loaded.
type feedbackRequest struct {
	Verdict  int    `json:"verdict"`
	Expected string `json:"expected"`
}

// maxExpectedRunes caps the thumbs-down text in characters, not bytes, so a
// reader writing in a multi-byte script gets the same room.
const maxExpectedRunes = 2000

// handleGetFeedback answers the reader's verdict on their thread, or null when
// none was given. Not the reader's → 404, like every other read by address.
func (s *Server) handleGetFeedback(w http.ResponseWriter, r *http.Request) {
	u, id, ok := s.ownedThread(w, r)
	if !ok {
		return
	}
	fb, found, err := s.deps.Threads.Feedback(r.Context(), u.Subject, id)
	if err != nil {
		serverError(w, r, "read feedback failed", err)
		return
	}
	var body *threads.Feedback
	if found {
		body = &fb
	}
	writeJSON(w, body)
}

// handlePutFeedback stores the verdict, replacing any earlier one. A thumbs
// down must say what was expected, a thumbs up says nothing; the text is
// stored trimmed. A thread with no finished answer has nothing to judge and
// answers 404 with the ones that are not the reader's.
func (s *Server) handlePutFeedback(w http.ResponseWriter, r *http.Request) {
	u, id, ok := s.threadTarget(w, r)
	if !ok {
		return
	}
	var req feedbackRequest
	if !httpx.DecodeJSON(w, r, &req, maxBody) {
		return
	}
	if req.Verdict != 1 && req.Verdict != -1 {
		httpx.WriteError(w, http.StatusBadRequest, "verdict must be 1 or -1")
		return
	}
	expected := strings.TrimSpace(req.Expected)
	switch {
	case req.Verdict == 1 && expected != "":
		httpx.WriteError(w, http.StatusBadRequest, "a thumbs up takes no text")
		return
	case req.Verdict == -1 && expected == "":
		httpx.WriteError(w, http.StatusBadRequest, "say what the answer should have done")
		return
	case utf8.RuneCountInString(expected) > maxExpectedRunes:
		httpx.WriteError(w, http.StatusBadRequest, "the text is too long")
		return
	}
	found, err := s.deps.Threads.SetFeedback(r.Context(), u.Subject, id, req.Verdict, expected)
	if err != nil {
		serverError(w, r, "set feedback failed", err)
		return
	}
	if !found {
		httpx.WriteError(w, http.StatusNotFound, "no such thread")
		return
	}
	fb, _, err := s.deps.Threads.Feedback(r.Context(), u.Subject, id)
	if err != nil {
		serverError(w, r, "read feedback failed", err)
		return
	}
	writeJSON(w, fb)
}

// handleDeleteFeedback takes the verdict back.
func (s *Server) handleDeleteFeedback(w http.ResponseWriter, r *http.Request) {
	s.threadAction(w, r, "clear feedback failed", "no such thread", func(ctx context.Context, subject string, id int64) (bool, error) {
		return s.deps.Threads.ClearFeedback(ctx, subject, id)
	})
}
