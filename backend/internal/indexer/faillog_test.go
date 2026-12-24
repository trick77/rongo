package indexer

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/trick77/ship/kit/waittest"

	"github.com/trick77/rongo/internal/repos"
	"github.com/trick77/rongo/internal/store/storetest"
)

// closedDB is a database every statement fails on.
func closedDB(t *testing.T) *sql.DB {
	t.Helper()
	db := storetest.Open(t, 4)
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	return db
}

// TestIndexer_aFailureThatIsNotFatalIsLogged: every step here swallows its
// error on purpose, so the log line with its cause is all that is left of it.
func TestIndexer_aFailureThatIsNotFatalIsLogged(t *testing.T) {
	ctx := context.Background()
	st := RepoState{Name: "shop", Enabled: true}
	for name, tc := range map[string]struct {
		run  func(db *sql.DB, log *slog.Logger)
		want string
	}{
		"prune": {func(db *sql.DB, log *slog.Logger) {
			PruneEmbedCacheAndLog(ctx, db, log, "repo", "shop")
		}, "pruning the embedding cache failed"},
		"bloat": {func(db *sql.DB, log *slog.Logger) {
			WarnVectorBloat(ctx, db, log, "repo", "shop")
		}, "measuring the vector index failed"},
		"vacuum": {func(db *sql.DB, log *slog.Logger) {
			VacuumAndLog(ctx, db, log)
		}, "vacuuming the database failed"},
		"inventory": {func(db *sql.DB, log *slog.Logger) {
			LogInventory(ctx, NewStateStore(db), log, "/conf/repos.yaml", true)
		}, "repository inventory unavailable"},
		"sweep": {func(db *sql.DB, log *slog.Logger) {
			New(Deps{DB: db, Logger: log}).SweepAll(ctx, NewStateStore(db))
		}, "exclusion sweep skipped; repository list unreadable"},
		"re-included": {func(db *sql.DB, log *slog.Logger) {
			New(Deps{DB: db, Logger: log}).requestIfReincluded(ctx, NewStateStore(db), "shop")
		}, "checking for re-included files failed"},
		"repo_deps": {func(db *sql.DB, log *slog.Logger) {
			New(Deps{DB: db, Logger: log}).linkUnits(ctx, st, structure{scanned: true})
		}, "sync repo_deps failed"},
		"units": {func(db *sql.DB, log *slog.Logger) {
			New(Deps{DB: db, Logger: log}).linkUnits(ctx, st, structure{scanned: true})
		}, "sync units failed"},
		"stages": {func(db *sql.DB, log *slog.Logger) {
			NewPoller(PollerDeps{State: NewStateStore(db), Logger: log}).warnEmptyStages(ctx, "shop")
		}, "checking declared stages failed"},
	} {
		t.Run(name, func(t *testing.T) {
			logs := &capture{}
			tc.run(closedDB(t), slog.New(logs))
			wantFailure(t, logs, tc.want, slog.LevelWarn)
		})
	}
}

// wantFailure is a line with msg at level that carries its cause.
func wantFailure(t *testing.T, logs *capture, msg string, level slog.Level) {
	t.Helper()
	r, ok := logs.find(msg)
	if !ok {
		t.Fatalf("no %q line; logged %v", msg, logs.messages())
	}
	if r.Level != level {
		t.Errorf("level = %v, want %v", r.Level, level)
	}
	if cause, ok := attr(r, "err"); !ok || cause.String() == "" {
		t.Errorf("%q carries no err", msg)
	}
}

// A repository whose rows cannot be swept is named and passed over.
func TestSweepAll_namesTheRepositoryItCouldNotSweep(t *testing.T) {
	db := storetest.Open(t, 4)
	state := NewStateStore(db)
	if _, err := state.SyncSpecs(context.Background(), []repos.Spec{snapshotSpec("acme-core")}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	if _, err := db.Exec(`ALTER TABLE files RENAME COLUMN skip_reason TO gone`); err != nil {
		t.Fatalf("break the files table: %v", err)
	}
	logs := &capture{}

	swept := New(Deps{DB: db, Logger: slog.New(logs)}).SweepAll(context.Background(), state)

	if len(swept) != 0 {
		t.Errorf("SweepAll() = %v, want nothing swept", swept)
	}
	wantFailure(t, logs, "exclusion sweep failed", slog.LevelWarn)
	r, _ := logs.find("exclusion sweep failed")
	if got, _ := attr(r, "repo"); got.String() != "acme-core" {
		t.Errorf("repo = %v, want acme-core", got)
	}
}

// pathsGit lists paths, or fails to.
type pathsGit struct {
	GitClient
	paths []string
	err   error
}

func (g pathsGit) ListPaths(context.Context, repos.Spec, string) ([]string, error) {
	return g.paths, g.err
}

func TestSyncStructure_logsWhatItCouldNotRead(t *testing.T) {
	ctx := context.Background()
	st := RepoState{Name: "shop"}
	unreadable := func(context.Context, repos.Spec, string, string, int64) ([]byte, error) {
		return nil, errors.New("git is gone")
	}

	// Given a tree git cannot list
	logs := &capture{}
	ix := New(Deps{Git: pathsGit{err: errors.New("git is gone")}, Logger: slog.New(logs)})
	if s := ix.syncStructure(ctx, repos.Spec{Name: "shop"}, st, "abc", unreadable); s.scanned {
		t.Error("an unlisted tree counts as scanned: its units would be cleared")
	}
	wantFailure(t, logs, "list paths for repo_deps failed", slog.LevelWarn)

	// Given a go.mod that cannot be read
	logs = &capture{}
	ix = New(Deps{Git: pathsGit{paths: []string{"api/go.mod"}}, Logger: slog.New(logs)})
	if s := ix.syncStructure(ctx, repos.Spec{Name: "shop"}, st, "abc", unreadable); !s.unread {
		t.Error("an unreadable manifest is not noted: its coordinates would be dropped")
	}
	wantFailure(t, logs, "read go.mod failed", slog.LevelWarn)
	r, _ := logs.find("read go.mod failed")
	if got, _ := attr(r, "path"); got.String() != "api/go.mod" {
		t.Errorf("path = %v, want api/go.mod", got)
	}
}

func TestRun_aCycleThatCannotStartIsAnError(t *testing.T) {
	logs := &capture{}
	p := NewPoller(PollerDeps{State: NewStateStore(closedDB(t)), Logger: slog.New(logs),
		Interval: time.Hour, FirstDelay: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()

	waittest.For(t, "the failed cycle's line", func() bool {
		return slices.Contains(logs.messages(), "poll cycle failed")
	})
	cancel()
	waittest.Done(t, "Run() returning", done)

	wantFailure(t, logs, "poll cycle failed", slog.LevelError)
	r, _ := logs.find("indexing scheduled")
	if got, _ := attr(r, "interval"); got.Kind() != slog.KindDuration {
		t.Errorf("interval = %v (%v), want a time.Duration", got, got.Kind())
	}
}
