package logstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/waittest"

	"github.com/trick77/rongo/internal/store/storetest"
)

// fixed is the clock every store under test reads.
var fixed = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func newStore(o Options) *Store {
	if o.Now == nil {
		o.Now = func() time.Time { return fixed }
	}
	return New(o)
}

// logger is a logger whose stderr side is buf at level, teed into s.
func logger(s *Store, buf *bytes.Buffer, level slog.Level) *slog.Logger {
	return slog.New(s.Handler(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: level})))
}

// stored is every record in db, oldest first.
func stored(t *testing.T, s *Store) []Record {
	t.Helper()
	recs, _, err := s.List(context.Background(), Query{After: 0, Limit: 10000})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	// List without After is newest first.
	for i, j := 0, len(recs)-1; i < j; i, j = i+1, j-1 {
		recs[i], recs[j] = recs[j], recs[i]
	}
	return recs
}

func count(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM log_records`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

func TestHandler_storesInfoUpAndPassesEverythingOn(t *testing.T) {
	db := storetest.Open(t, 4)
	s := newStore(Options{})
	var buf bytes.Buffer
	log := logger(s, &buf, slog.LevelWarn)
	log.Debug("debug line")
	log.Info("info line", "repo", "acme")
	log.Warn("warn line")
	log.Error("error line", "err", errors.New("boom"))
	log.Info("http_request", "status", 200)
	log.Warn("http_request", "status", 503)
	s.Attach(context.Background(), db)
	s.Close()

	var got []string
	for _, r := range stored(t, s) {
		got = append(got, r.Level+" "+r.Msg)
	}
	want := []string{"INFO info line", "WARN warn line", "ERROR error line", "WARN http_request"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("stored %q, want %q", got, want)
	}
	// stderr keeps its own level: info is stored but not printed at warn.
	if out := buf.String(); strings.Contains(out, "info line") || !strings.Contains(out, "warn line") {
		t.Errorf("stderr side = %q", out)
	}
}

func TestHandler_attrsFlattenedBoundAndRedacted(t *testing.T) {
	db := storetest.Open(t, 4)
	s := newStore(Options{Secrets: []string{"the-log-token-value"}})
	var buf bytes.Buffer
	log := logger(s, &buf, slog.LevelInfo).With("repo", "acme").WithGroup("poll")
	ctx := logging.With(context.Background(), "request_id", "r1")
	log.InfoContext(ctx, "clone failed for https://svc:hunter2@git.example.invalid/a.git",
		"err", errors.New("token the-log-token-value refused"), slog.Group("http", "status", 401),
		"long", strings.Repeat("x", maxValue+10))
	s.Attach(context.Background(), db)
	s.Close()

	recs := stored(t, s)
	if len(recs) != 1 {
		t.Fatalf("stored %d records, want 1", len(recs))
	}
	r := recs[0]
	if r.Msg != "clone failed for https://<redacted>@git.example.invalid/a.git" {
		t.Errorf("msg = %q", r.Msg)
	}
	want := map[string]string{"repo": "acme", "request_id": "r1", "poll.err": "token <redacted> refused",
		"poll.http.status": "401"}
	for k, v := range want {
		if r.Attrs[k] != v {
			t.Errorf("attrs[%q] = %q, want %q (all: %v)", k, r.Attrs[k], v, r.Attrs)
		}
	}
	if n := len(r.Attrs["poll.long"]); n != maxValue {
		t.Errorf("long value stored at %d bytes, want %d", n, maxValue)
	}
	if !r.At.Equal(r.At.UTC()) || r.At.IsZero() {
		t.Errorf("at = %v", r.At)
	}
}

func TestStore_tickFlushesWithoutClose(t *testing.T) {
	db := storetest.Open(t, 4)
	s := newStore(Options{})
	t.Cleanup(s.Close)
	s.Attach(context.Background(), db)
	logger(s, &bytes.Buffer{}, slog.LevelInfo).Info("one")
	waittest.For(t, "the tick to store the record", func() bool { return count(t, db) >= 1 })
	if n := count(t, db); n != 1 {
		t.Errorf("stored %d, want 1", n)
	}
}

func TestStore_fullQueueDropsAndSaysSo(t *testing.T) {
	db := storetest.Open(t, 4)
	s := newStore(Options{})
	log := logger(s, &bytes.Buffer{}, slog.LevelError)
	for i := range queueSize + 3 {
		log.Info("line", "i", i)
	}
	s.Attach(context.Background(), db)
	s.Close()
	recs := stored(t, s)
	if len(recs) != queueSize+1 {
		t.Fatalf("stored %d, want %d", len(recs), queueSize+1)
	}
	var drops []Record
	for _, r := range recs {
		if r.Msg == "log records dropped" {
			drops = append(drops, r)
		}
	}
	if len(drops) != 1 || drops[0].Level != "WARN" || drops[0].Attrs["count"] != "3" {
		t.Errorf("drop records = %+v", drops)
	}
}

func TestStore_failedInsertGoesToStderrNotTheLog(t *testing.T) {
	var out bytes.Buffer
	errOut = &out
	t.Cleanup(func() { errOut = defaultErrOut })
	db := storetest.Open(t, 4)
	if _, err := db.Exec(`DROP TABLE log_records`); err != nil {
		t.Fatal(err)
	}
	s := newStore(Options{})
	logger(s, &bytes.Buffer{}, slog.LevelInfo).Info("lost")
	s.Attach(context.Background(), db)
	s.Close()
	if !strings.Contains(out.String(), "1 log records not stored") {
		t.Errorf("stderr = %q", out.String())
	}
	// Counted, so the next flush that succeeds records the gap.
	if n := s.dropped.Load(); n != 1 {
		t.Errorf("dropped = %d, want 1", n)
	}
}

func TestStore_pruneByAgeThenCount(t *testing.T) {
	db := storetest.Open(t, 4)
	s := newStore(Options{Keep: time.Hour, MaxRows: 2})
	for i, age := range []time.Duration{3 * time.Hour, 30 * time.Minute, 20 * time.Minute, 10 * time.Minute} {
		if _, err := db.Exec(`INSERT INTO log_records (at, level, msg) VALUES (?, 'INFO', ?)`,
			format(fixed.Add(-age)), fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	s.prune(context.Background(), db)
	s.Attach(context.Background(), db)
	var got []string
	for _, r := range stored(t, s) {
		got = append(got, r.Msg)
	}
	s.Close()
	if strings.Join(got, ",") != "2,3" {
		t.Errorf("kept %v, want [2 3]", got)
	}
}

func TestStore_rowCapHoldsBetweenHourlyPrunes(t *testing.T) {
	db := storetest.Open(t, 4)
	s := newStore(Options{MaxRows: 10})
	log := logger(s, &bytes.Buffer{}, slog.LevelError)
	for i := range 300 {
		log.Info("line", "i", i)
	}
	s.Attach(context.Background(), db)
	s.Close()
	if n := count(t, db); n != 10 {
		t.Errorf("stored %d, want the cap of 10", n)
	}
}

func TestStore_idsNeverReusedAfterThePruneEmptiesTheTable(t *testing.T) {
	db := storetest.Open(t, 4)
	if _, err := db.Exec(`INSERT INTO log_records (at, level, msg) VALUES (?, 'INFO', 'old')`,
		format(fixed.Add(-30*24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	s := newStore(Options{})
	logger(s, &bytes.Buffer{}, slog.LevelError).Info("new")
	s.Attach(context.Background(), db)
	s.Close()
	recs := stored(t, s)
	if len(recs) != 1 || recs[0].Msg != "new" || recs[0].ID != 2 {
		t.Errorf("stored %+v, want only new at id 2", recs)
	}
}

func TestNew_shortSecretsAreNotMasked(t *testing.T) {
	s := newStore(Options{Secrets: []string{"rongo", "", "s3cr3t-rongo"}})
	if got := s.clean("rongo token s3cr3t-rongo"); got != "rongo token <redacted>" {
		t.Errorf("clean = %q", got)
	}
}

func TestClean_secretsBeforeShapes(t *testing.T) {
	// A shape eating part of the token would leave the rest unmatched.
	secret := "tok-AKIA" + strings.Repeat("ABCD", 4) + "-tail"
	s := newStore(Options{Secrets: []string{secret}})
	if got := s.clean("refused " + secret); got != "refused <redacted>" {
		t.Errorf("clean = %q", got)
	}
}

type nilErr struct{ msg *string }

func (e *nilErr) Error() string { return *e.msg }

func TestHandler_secretKeysTypedNilErrors(t *testing.T) {
	db := storetest.Open(t, 4)
	s := newStore(Options{})
	var typedNil *nilErr
	logger(s, &bytes.Buffer{}, slog.LevelInfo).Info("x", "token", "plain-value", "max_tokens", 4096,
		slog.Group("db", "password", "pw"), "err", error(typedNil))
	s.Attach(context.Background(), db)
	s.Close()
	recs := stored(t, s)
	if len(recs) != 1 {
		t.Fatalf("stored %d", len(recs))
	}
	want := map[string]string{"token": "<redacted>", "max_tokens": "4096", "db.password": "<redacted>",
		"err": "<nil>"}
	for k, v := range want {
		if recs[0].Attrs[k] != v {
			t.Errorf("attrs[%q] = %q, want %q", k, recs[0].Attrs[k], v)
		}
	}
}

func TestStore_closeWithoutAttachReturns(t *testing.T) {
	s := newStore(Options{})
	s.Close()
	s.Close()
	recs, more, err := s.List(context.Background(), Query{Limit: 5})
	if err != nil || more || len(recs) != 0 {
		t.Errorf("List before Attach = %v, %v, %v", recs, more, err)
	}
}

func TestStore_attachTwiceStartsOneWriter(t *testing.T) {
	db := storetest.Open(t, 4)
	s := newStore(Options{})
	s.Attach(context.Background(), db)
	s.Attach(context.Background(), db)
	logger(s, &bytes.Buffer{}, slog.LevelInfo).Info("once")
	s.Close()
	if n := count(t, db); n != 1 {
		t.Errorf("stored %d, want 1", n)
	}
}

func TestLevelName(t *testing.T) {
	for l, want := range map[slog.Level]string{slog.LevelInfo: "INFO", slog.LevelInfo + 2: "INFO",
		slog.LevelWarn: "WARN", slog.LevelError: "ERROR", slog.LevelError + 4: "ERROR"} {
		if got := levelName(l); got != want {
			t.Errorf("levelName(%v) = %q, want %q", l, got, want)
		}
	}
}
