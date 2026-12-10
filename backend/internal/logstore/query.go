package logstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Query selects a page of stored records. Zero fields do not filter.
type Query struct {
	// Before and After bound the ids, exclusive.
	Before, After int64
	// Forward pages oldest first, past After; set by an After above 0 too.
	// after=0 follows the log from its start.
	Forward bool
	// Limit is the page size; at least 1.
	Limit int
	// MinLevel is a stored level name (INFO, WARN, ERROR): that one and above.
	MinLevel string
	// Q is a substring of the message or an attr value, any case.
	Q string
	// Thread is a thread's row id as its records carry it in the thread attr:
	// only that thread's records, matched whole (12 is not 120).
	Thread string
}

// levels are the stored level names, lowest first.
var levels = []string{"INFO", "WARN", "ERROR"}

// List returns the records q selects, at most q.Limit, and whether more exist
// beyond them. Otherwise the page is the newest records, newest first,
// and more means older ones exist. Forward (or an After) it is the oldest
// records past After, oldest first, and more means newer ones remain: a reader catching up
// pages forward from the last id it got until more is false, and skips no
// record in a gap larger than Limit. Before Attach the page is empty.
func (s *Store) List(ctx context.Context, q Query) ([]Record, bool, error) {
	db := s.db.Load()
	if db == nil {
		return nil, false, nil
	}
	limit := max(q.Limit, 1)
	var where []string
	var args []any
	add := func(cond string, a ...any) {
		where = append(where, cond)
		args = append(args, a...)
	}
	if q.Before > 0 {
		add("id < ?", q.Before)
	}
	if q.After > 0 {
		add("id > ?", q.After)
	}
	if q.MinLevel != "" {
		i := 0
		for i < len(levels) && levels[i] != q.MinLevel {
			i++
		}
		if i == len(levels) {
			return nil, false, fmt.Errorf("logstore: unknown level %q", q.MinLevel)
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(levels)-i), ",")
		a := make([]any, 0, len(levels)-i)
		for _, l := range levels[i:] {
			a = append(a, l)
		}
		add("level IN ("+marks+")", a...)
	}
	if q.Q != "" {
		// The attr values as json_each decodes them: the stored JSON text
		// escapes quotes and backslashes, which a match on it would miss.
		add(`(instr(lower(msg), lower(?)) > 0 OR EXISTS (SELECT 1 FROM json_each(attrs)
			WHERE instr(lower(value), lower(?)) > 0))`, q.Q, q.Q)
	}
	if q.Thread != "" {
		add("json_extract(attrs, '$.thread') = ?", q.Thread)
	}
	query := `SELECT id, at, level, msg, attrs FROM log_records`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ") //nolint:gosec // G202: fixed clauses, values are ? args
	}
	if q.Forward || q.After > 0 {
		query += " ORDER BY id ASC LIMIT ?"
	} else {
		query += " ORDER BY id DESC LIMIT ?"
	}
	args = append(args, limit+1)
	rs, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rs.Close() }()
	out := make([]Record, 0, min(limit+1, 64))
	for rs.Next() {
		var r Record
		var at, attrs string
		if err := rs.Scan(&r.ID, &at, &r.Level, &r.Msg, &attrs); err != nil {
			return nil, false, err
		}
		if r.At, err = time.Parse(timeFormat, at); err != nil {
			return nil, false, fmt.Errorf("logstore: record %d at: %w", r.ID, err)
		}
		r.Attrs = map[string]string{}
		if err := json.Unmarshal([]byte(attrs), &r.Attrs); err != nil {
			return nil, false, fmt.Errorf("logstore: record %d attrs: %w", r.ID, err)
		}
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}
