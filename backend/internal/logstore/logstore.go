// Package logstore keeps the server's own log readable from outside: every
// slog record from info up, redacted, in the log_records table (bounded by age
// and row count), paged by GET /api/logs. Logging never waits on it: records
// queue, one writer inserts them in batches, a full queue drops and counts.
package logstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/trick77/ship/kit/logging"
)

// Defaults for zero Options fields.
const (
	DefaultKeep    = 14 * 24 * time.Hour
	DefaultMaxRows = 50000
)

const (
	// queueSize bounds the records waiting for the writer; past it they are
	// dropped and counted.
	queueSize = 4096
	// batchSize records queued make the writer insert before its tick.
	batchSize = 256
	// flushEvery is the writer's tick.
	flushEvery = time.Second
	// pruneEvery is how often the writer applies Keep and MaxRows after its
	// start.
	pruneEvery = time.Hour
	// closeTimeout bounds the final flush at Close.
	closeTimeout = 10 * time.Second
	// timeFormat is at as stored: UTC at a fixed width, so text order is time
	// order and the age prune is a string comparison.
	timeFormat = "2006-01-02T15:04:05.000000000Z"
	// minSecret is the shortest Options.Secrets value masked: a shorter one
	// (an OIDC client secret "rongo") would mask ordinary words.
	minSecret = 8
	// opTimeout bounds one insert or prune, so Close never waits on a
	// statement stuck behind a lock.
	opTimeout = 10 * time.Second
)

// Options configures a Store.
type Options struct {
	// Keep is how long a stored record is kept.
	Keep time.Duration
	// MaxRows bounds the stored records; the oldest go first.
	MaxRows int
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Secrets are values masked wherever they stand, on top of the shapes
	// redact.Text knows: the process's own tokens, which have no shape.
	// Empty ones and ones under minSecret bytes are ignored.
	Secrets []string
}

// Store queues records from its Handler and, once attached to the database,
// writes them in batches.
type Store struct {
	o       Options
	queue   chan pending
	dropped atomic.Int64
	// db is the database once attached; nil before Attach.
	db atomic.Pointer[sql.DB]
	// direct is where the writer's own failures go: past the tee, whose
	// records would come back through the writer. Handler points it at the
	// handler it wraps.
	direct atomic.Pointer[slog.Logger]

	once sync.Once
	stop chan struct{}
	done chan struct{}
	// attached is set by Attach; Close waits for the writer only then.
	attached atomic.Bool
	// sincePrune counts the records inserted since the last prune; the writer
	// goroutine's alone.
	sincePrune int
}

// pending is a record waiting for the writer.
type pending = Record

// New is a store with o's bounds (zero fields take the defaults). Its handler
// queues from the start; nothing is written before Attach.
func New(o Options) *Store {
	if o.Keep <= 0 {
		o.Keep = DefaultKeep
	}
	if o.MaxRows <= 0 {
		o.MaxRows = DefaultMaxRows
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	var secrets []string
	for _, s := range o.Secrets {
		if len(s) >= minSecret {
			secrets = append(secrets, s)
		}
	}
	o.Secrets = secrets
	s := &Store{o: o, queue: make(chan pending, queueSize), stop: make(chan struct{}), done: make(chan struct{})}
	s.setDirect(slog.NewTextHandler(os.Stderr, nil))
	return s
}

func (s *Store) setDirect(h slog.Handler) { s.direct.Store(slog.New(h).With("area", "logstore")) }

func (s *Store) now() time.Time { return s.o.Now() }

// enqueue queues p without ever blocking: with the queue full it is dropped
// and counted.
func (s *Store) enqueue(p pending) {
	select {
	case s.queue <- p:
	default:
		s.dropped.Add(1)
	}
}

// Attach starts the single writer on db: it prunes, then inserts the queued
// records every second or every batchSize records, and prunes hourly. A
// second call does nothing. The writer ends at Close, not with ctx: records
// logged during the shutdown still reach the database.
func (s *Store) Attach(ctx context.Context, db *sql.DB) {
	if !s.attached.CompareAndSwap(false, true) {
		return
	}
	s.db.Store(db)
	go s.run(context.WithoutCancel(ctx), db)
}

// Close stops the writer after a final flush of what is queued and waits for
// it; call it before the database closes. Without Attach it does nothing.
// A record logged after Close stays on stderr only: a handler still running
// past the shutdown limit has no database left to write to.
func (s *Store) Close() {
	s.once.Do(func() { close(s.stop) })
	if s.attached.Load() {
		<-s.done
	}
}

func (s *Store) run(ctx context.Context, db *sql.DB) {
	defer close(s.done)
	s.prune(ctx, db)
	tick := time.NewTicker(flushEvery)
	defer tick.Stop()
	prune := time.NewTicker(pruneEvery)
	defer prune.Stop()
	batch := make([]pending, 0, batchSize)
	for {
		select {
		case p := <-s.queue:
			batch = append(batch, p)
			if len(batch) >= batchSize {
				batch = s.flush(ctx, db, batch)
			}
		case <-tick.C:
			batch = s.flush(ctx, db, batch)
		case <-prune.C:
			batch = s.flush(ctx, db, batch)
			s.prune(ctx, db)
		case <-s.stop:
			ctx, cancel := context.WithTimeout(ctx, closeTimeout)
			defer cancel()
			s.drain(ctx, db, batch)
			return
		}
	}
}

// drain is the final flush: batch and everything still queued.
func (s *Store) drain(ctx context.Context, db *sql.DB, batch []pending) {
	for {
		select {
		case p := <-s.queue:
			batch = append(batch, p)
			if len(batch) >= batchSize {
				batch = s.flush(ctx, db, batch)
			}
		default:
			s.flush(ctx, db, batch)
			return
		}
	}
}

// flush inserts batch, plus a record of the drops since the last flush, in
// one transaction; returns batch emptied for reuse. A failed insert loses the
// batch and says so on stderr; it counts as dropped with the drops before it,
// so the next flush that succeeds reports the gap.
func (s *Store) flush(ctx context.Context, db *sql.DB, batch []pending) []pending {
	n := s.dropped.Swap(0)
	logged := int64(len(batch))
	if n > 0 {
		batch = append(batch, Record{At: s.now(), Level: levelName(slog.LevelWarn), Msg: "log records dropped",
			Attrs: map[string]string{"count": fmt.Sprint(n)}})
	}
	if len(batch) == 0 {
		return batch
	}
	if err := insert(ctx, db, batch); err != nil {
		s.direct.Load().Error("log records not stored", "count", len(batch), logging.Err(err))
		s.dropped.Add(n + logged)
	} else {
		s.sincePrune += len(batch)
		// A storm between the hourly prunes would grow the table past
		// MaxRows by up to queueSize records a second.
		if s.sincePrune >= max(s.o.MaxRows/10, 1) {
			s.prune(ctx, db)
		}
	}
	clear(batch)
	return batch[:0]
}

// insert writes batch in one transaction.
func insert(ctx context.Context, db *sql.DB, batch []pending) (err error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO log_records (at, level, msg, attrs) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for _, r := range batch {
		attrs, err := marshalAttrs(r.Attrs)
		if err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx, format(r.At), r.Level, r.Msg, attrs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// marshalAttrs is attrs as stored JSON, without the HTML escaping of <, > and
// &: the stored text stays readable as logged.
func marshalAttrs(attrs map[string]string) (string, error) {
	if len(attrs) == 0 {
		return "{}", nil
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(attrs); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

func format(t time.Time) string { return t.UTC().Format(timeFormat) }

// prune drops the records older than Keep, then all but the newest MaxRows.
// A failure says so on stderr.
func (s *Store) prune(ctx context.Context, db *sql.DB) {
	s.sincePrune = 0
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	if _, err := db.ExecContext(ctx, `DELETE FROM log_records WHERE at < ?`,
		format(s.now().Add(-s.o.Keep))); err != nil {
		s.direct.Load().Error("pruning log records by age failed", logging.Err(err))
		return
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM log_records WHERE id <= (SELECT id FROM log_records
		ORDER BY id DESC LIMIT 1 OFFSET ?)`, s.o.MaxRows); err != nil {
		s.direct.Load().Error("pruning log records by count failed", logging.Err(err))
	}
}
