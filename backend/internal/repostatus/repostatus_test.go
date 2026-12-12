package repostatus

import (
	"context"
	"database/sql"
	"testing"

	"github.com/trick77/rongo/internal/indexer"
	"github.com/trick77/rongo/internal/modules"
	"github.com/trick77/rongo/internal/repos"
	"github.com/trick77/rongo/internal/store/storetest"
)

func seedIndexed(t *testing.T, db *sql.DB, path string) {
	t.Helper()
	res, err := db.Exec(`INSERT INTO files (repo, path, sha) VALUES ('peeq', ?, 'sha')`, path)
	if err != nil {
		t.Fatalf("seed file: %v", err)
	}
	id, _ := res.LastInsertId()
	for i := 0; i < 5; i++ {
		if _, err := db.Exec(
			`INSERT INTO chunks (file_id, ordinal, start_line, end_line, raw_text, content_hash)
			 VALUES (?, ?, 1, 2, 'r', ?)`, id, i, path+string(rune('a'+i))); err != nil {
			t.Fatalf("seed chunk: %v", err)
		}
	}
}

func TestRepoStatus_countsModulesFromTheIndex(t *testing.T) {
	// Given: two packages large enough to stand on their own.
	db := storetest.Open(t, 4)
	state := indexer.NewStateStore(db)
	ctx := context.Background()
	if _, err := state.SyncSpecs(ctx, []repos.Spec{{Name: "peeq", CloneURL: "file:///x", Enabled: true,
		Image: "registry.example.invalid/acme/peeq"},
		// A snapshot's last_sha never moves on its own, so without the flag a
		// correct one-off index reads exactly like a poller that quietly stopped.
		{Name: "acme-core", Snapshot: true, Enabled: true}}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	seedIndexed(t, db, "backend/internal/download/run.go")
	seedIndexed(t, db, "backend/internal/cookie/netscape.go")

	// When
	got, err := New(db, modules.Opts{MinChunks: 3, MaxChunks: 100}).RepoStatus(ctx)
	if err != nil {
		t.Fatalf("RepoStatus: %v", err)
	}

	// Then
	by := map[string]int{}
	for i, st := range got {
		by[st.Name] = i
	}
	if len(got) != 2 {
		t.Fatalf("got %d repositories, want 2", len(got))
	}
	peeq, snap := got[by["peeq"]], got[by["acme-core"]]
	if peeq.Modules != 2 {
		t.Errorf("Modules = %d, want 2", peeq.Modules)
	}
	if !peeq.Enabled || peeq.Snapshot || peeq.Image != "registry.example.invalid/acme/peeq" {
		t.Errorf("status = %+v, want the active peeq row with its image", peeq)
	}
	if !snap.Snapshot {
		t.Errorf("acme-core = %+v, want Snapshot", snap)
	}
}

func TestRepoStatus_aParkedRepositoryKeepsItsIndexAndLeavesThePage(t *testing.T) {
	// Given: peeq indexed, then marked `enabled: false` in the YAML. That is a
	// repository being parked, not retired: its index and its row stay for
	// the citations already made, but it is not polled, not retrieved and
	// not on the Repos page.
	db := storetest.Open(t, 4)
	state := indexer.NewStateStore(db)
	ctx := context.Background()
	if _, err := state.SyncSpecs(ctx, []repos.Spec{{Name: "peeq", CloneURL: "file:///x", Enabled: true}}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	seedIndexed(t, db, "backend/internal/download/run.go")
	if _, err := state.SyncSpecs(ctx, []repos.Spec{{Name: "peeq", CloneURL: "file:///x", Enabled: false}}); err != nil {
		t.Fatalf("resync with peeq disabled: %v", err)
	}

	// When
	got, err := New(db, modules.Opts{MinChunks: 3, MaxChunks: 100}).RepoStatus(ctx)
	if err != nil {
		t.Fatalf("RepoStatus: %v", err)
	}

	// Then
	if len(got) != 0 {
		t.Errorf("got %+v, want the parked repository off the page", got)
	}
	var files int
	if err := db.QueryRow(`SELECT COUNT(*) FROM files WHERE repo = 'peeq'`).Scan(&files); err != nil {
		t.Fatal(err)
	}
	if files != 1 {
		t.Errorf("files = %d, want the index kept while parked", files)
	}
}

func TestRepoStatus_clustersOnceUntilTheIndexMoves(t *testing.T) {
	// The page is read on every turn and the clustering scans every file
	// and chunk, so the numbers are kept until the index state they were
	// read at changes.
	db := storetest.Open(t, 4)
	state := indexer.NewStateStore(db)
	ctx := context.Background()
	if _, err := state.SyncSpecs(ctx, []repos.Spec{{Name: "peeq", CloneURL: "file:///x", Enabled: true}}); err != nil {
		t.Fatalf("sync: %v", err)
	}
	seedIndexed(t, db, "backend/internal/download/run.go")
	s := New(db, modules.Opts{MinChunks: 3, MaxChunks: 100})

	for i := 0; i < 3; i++ {
		if _, err := s.RepoStatus(ctx); err != nil {
			t.Fatalf("RepoStatus %d: %v", i, err)
		}
	}
	if s.clusters != 1 {
		t.Errorf("clustered %d times over three reads of an unchanged index, want 1", s.clusters)
	}

	// The index moved: the totals changed.
	if err := state.SetCounts(ctx, "peeq", indexer.Counts{Files: 2, Chunks: 9}); err != nil {
		t.Fatalf("SetCounts: %v", err)
	}
	if _, err := s.RepoStatus(ctx); err != nil {
		t.Fatalf("RepoStatus: %v", err)
	}
	if s.clusters != 2 {
		t.Errorf("clustered %d times after the index moved, want 2", s.clusters)
	}
}
