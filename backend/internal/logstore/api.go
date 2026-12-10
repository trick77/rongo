package logstore

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trick77/ship/kit/httpx"
)

// Page bounds of GET /api/logs; a limit outside them is clamped, not refused.
const (
	defaultLimit = 200
	maxLimit     = 500
)

// queryLevels maps the level param, lower-cased, to the stored level name;
// warning as kit's BACKEND_LOG_LEVEL reads it.
var queryLevels = map[string]string{"info": "INFO", "warn": "WARN", "warning": "WARN", "error": "ERROR"}

// PageRecord is one record as GET /api/logs answers it.
type PageRecord struct {
	ID    int64             `json:"id"`
	At    time.Time         `json:"at"`
	Level string            `json:"level"`
	Msg   string            `json:"msg"`
	Attrs map[string]string `json:"attrs"`
}

// Page is the body of GET /api/logs: Records is never nil, so an empty page
// reads as [] rather than null. What More means depends on the query (List).
type Page struct {
	Records []PageRecord `json:"records"`
	More    bool         `json:"more"`
}

// Page lists q as GET /api/logs answers it.
func (s *Store) Page(ctx context.Context, q Query) (Page, error) {
	recs, more, err := s.List(ctx, q)
	if err != nil {
		return Page{}, err
	}
	page := Page{Records: make([]PageRecord, 0, len(recs)), More: more}
	for _, rec := range recs {
		page.Records = append(page.Records, PageRecord(rec))
	}
	return page, nil
}

// ThreadPage is one thread's newest records, at most limit, oldest first so
// they read like the log; More means older ones were left out. thread is the
// row id as the thread attr carries it. Empty is an empty page: to List it
// would be no filter, and an empty thread must never read the whole log.
func (s *Store) ThreadPage(ctx context.Context, thread string, limit int) (Page, error) {
	if thread == "" {
		return Page{Records: []PageRecord{}}, nil
	}
	page, err := s.Page(ctx, Query{Thread: thread, Limit: limit})
	if err != nil {
		return Page{}, err
	}
	slices.Reverse(page.Records)
	return page, nil
}

// ServeHTTP answers GET /api/logs: a page of stored records, {records, more}.
// Params: before, after (record ids), limit, level (info, warn, error: that
// one and above), q (substring of the message or an attr value). Who may read
// is the caller's to decide.
func (s *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	v := r.URL.Query()
	var q Query
	var err error
	if q.Before, err = idParam(v.Get("before"), "before"); err == nil {
		q.After, err = idParam(v.Get("after"), "after")
		q.Forward = v.Has("after")
	}
	if err == nil {
		q.Limit, err = limitParam(v.Get("limit"))
	}
	if err == nil {
		if l := v.Get("level"); l != "" {
			name, ok := queryLevels[strings.ToLower(l)]
			if !ok {
				err = fmt.Errorf("level must be info, warn or error")
			}
			q.MinLevel = name
		}
	}
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	q.Q = v.Get("q")
	page, err := s.Page(r.Context(), q)
	if err != nil {
		httpx.ServerError(w, r, fmt.Errorf("listing log records: %w", err), "internal server error")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, page)
}

// idParam reads a record id param; empty is 0, anything but a non-negative
// integer is invalid.
func idParam(s, name string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a record id", name)
	}
	return n, nil
}

// limitParam reads the page size: empty is defaultLimit, an integer is
// clamped to 1..maxLimit, anything else is invalid.
func limitParam(s string) (int, error) {
	if s == "" {
		return defaultLimit, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("limit must be a number")
	}
	return int(min(max(n, 1), maxLimit)), nil
}
