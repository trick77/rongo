package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/trick77/rongo/internal/ask"
	"github.com/trick77/rongo/internal/memory"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
)

// memoryPage is what the Memory page reads: whether the deployment keeps
// memory at all, and the reader's rules when it does.
type memoryPage struct {
	Enabled  bool         `json:"enabled"`
	Memories []memory.Row `json:"memories"`
}

// handleMemory lists the reader's standing instructions, newest first.
func (s *Server) handleMemory(w http.ResponseWriter, r *http.Request) {
	u, ok := requireUser(w, r)
	if !ok {
		return
	}
	out := memoryPage{Memories: []memory.Row{}}
	if s.deps.Memory != nil {
		rows, err := s.deps.Memory.List(r.Context(), u.Subject)
		if err != nil {
			serverError(w, r, "list memories failed", err)
			return
		}
		out.Enabled, out.Memories = true, rows
	}
	writeJSON(w, out)
}

// handleForgetMemory deletes one rule: the page's ×, and the undo under the
// answer that saved it. Unknown and not-yours are one 404, as with threads.
func (s *Server) handleForgetMemory(w http.ResponseWriter, r *http.Request) {
	if s.deps.Memory == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "memory unavailable")
		return
	}
	u, ok := requireUser(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteError(w, http.StatusNotFound, "no such memory")
		return
	}
	found, err := s.deps.Memory.Remove(r.Context(), u.Subject, id)
	if err != nil {
		serverError(w, r, "forget memory failed", err)
		return
	}
	if !found {
		httpx.WriteError(w, http.StatusNotFound, "no such memory")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// memoryHolder reads the reader's rules for one turn onto the context. A
// deployment without memory attaches nothing, which is how the pipeline
// knows not to ask for a directive. A read that fails is returned, never read
// as a reader with no rules: the answer would ignore what they told rongo
// while looking like one written under it, and empty memory is the eval
// baseline, not a fallback.
func (s *Server) memoryHolder(ctx context.Context, subject string) (context.Context, error) {
	if s.deps.Memory == nil {
		return ctx, nil
	}
	rows, err := s.deps.Memory.List(ctx, subject)
	if err != nil {
		return ctx, err
	}
	return memory.With(ctx, memory.NewHolder(rows)), nil
}

// wireMemory is what Remember kept: the rule, what it replaced, what the
// reader forgot, and a scope the index did not carry.
type wireMemory struct {
	ID           int64    `json:"id,omitempty"`
	Text         string   `json:"text,omitempty"`
	Scope        string   `json:"scope,omitempty"`
	Replaced     []string `json:"replaced,omitempty"`
	Removed      []string `json:"removed,omitempty"`
	ScopeDropped string   `json:"scope_dropped,omitempty"`
}

// onProposal is the pipeline's OnProposal for one turn: store the offer on
// the turn, so the card survives a reload, and tell the browser. Nothing is
// kept here; handleAcceptMemory does that on the reader's word. record
// outlives the request, so the card is there even when the reader closed the
// tab before the answer. turn is the request's context, read only to tell a
// thread deleted mid-turn from a write that really failed (recordFailed).
//
// The scope is resolved first, against the index, the way Remember will
// store it; what comes back is the offer as the card shows it.
func (s *Server) onProposal(turn, record context.Context, messageID int64, send func(string, any)) func(memory.Proposal) (memory.Proposal, error) {
	if s.deps.Memory == nil {
		return nil
	}
	return func(p memory.Proposal) (memory.Proposal, error) {
		p, err := s.deps.Memory.ResolveScope(turn, p)
		if err != nil {
			return memory.Proposal{}, err
		}
		if err := s.deps.Threads.SetProposal(record, messageID, p); err != nil {
			recordFailed(turn, "record memory proposal failed", err)
			return memory.Proposal{}, err
		}
		send("memory_proposal", p)
		return p, nil
	}
}

// decidedMemory resolves the message a Remember or No names, or answers for
// the caller: 503 without memory, one 404 for nonsense, not-yours and a card
// already decided. The proposal is taken off the turn here, so a second
// click finds nothing.
func (s *Server) decidedMemory(w http.ResponseWriter, r *http.Request) (subject string, messageID int64, p memory.Proposal, ok bool) {
	if s.deps.Memory == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "memory unavailable")
		return "", 0, p, false
	}
	u, ok := requireUser(w, r)
	if !ok {
		return "", 0, p, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteError(w, http.StatusNotFound, "no such proposal")
		return "", 0, p, false
	}
	p, found, err := s.deps.Threads.TakeProposal(r.Context(), u.Subject, id)
	if err != nil {
		serverError(w, r, "take memory proposal failed", err)
		return "", 0, p, false
	}
	if !found {
		httpx.WriteError(w, http.StatusNotFound, "no such proposal")
		return "", 0, p, false
	}
	return u.Subject, id, p, true
}

// handleAcceptMemory is Remember on the card under a turn: the rule it
// offered is kept, linked to the turn for the chip and its undo, and
// answered as the chip draws it. A full memory is a 409 with the line that
// says so, in the turn's language; the card is put back, so the reader can
// delete a rule on the Memory page and say Remember again.
func (s *Server) handleAcceptMemory(w http.ResponseWriter, r *http.Request) {
	subject, messageID, p, ok := s.decidedMemory(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	added, err := s.deps.Memory.Add(ctx, subject, p.Directive(), messageID)
	if err != nil {
		if perr := s.deps.Threads.SetProposal(context.WithoutCancel(ctx), messageID, p); perr != nil {
			slog.Error("put memory proposal back failed", "message_id", messageID, logging.Err(perr))
		}
		if errors.Is(err, memory.ErrFull) {
			lang := ask.LanguageEN
			if m, found, merr := s.deps.Threads.Message(ctx, subject, messageID); merr == nil && found {
				lang = ask.ParseLanguage(m.Language)
			}
			httpx.WriteError(w, http.StatusConflict, ask.MemoryFull(lang))
			return
		}
		serverError(w, r, "keep memory failed", err)
		return
	}
	if added.Row.ID != 0 {
		if err := s.deps.Threads.SetMemory(ctx, messageID, added.Row.ID); err != nil {
			slog.Error("record memory link failed", "message_id", messageID, logging.Err(err))
		}
	}
	writeJSON(w, wireMemory{
		ID: added.Row.ID, Text: added.Row.Text, Scope: added.Row.Scope,
		Replaced: added.Replaced, Removed: added.Removed, ScopeDropped: added.ScopeDropped,
	})
}

// handleDeclineMemory is No on the card: the offer goes, nothing is kept.
// Asking a turn that was only the instruction as a question is the page's
// next request, an attempt of the same turn with no_memory set.
func (s *Server) handleDeclineMemory(w http.ResponseWriter, r *http.Request) {
	if _, _, _, ok := s.decidedMemory(w, r); !ok {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
