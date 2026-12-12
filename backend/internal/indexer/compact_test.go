package indexer

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/trick77/rongo/internal/store"
)

// churnVectors inserts n vectors and deletes all but the last keep, the way
// re-indexing does: vec0 clears a deleted row's validity bit and never frees
// its chunk, and inserts only append to the newest chunk.
func churnVectors(t *testing.T, db *sql.DB, n, keep int) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		if _, err := tx.Exec(`INSERT INTO chunks_vec (rowid, embedding) VALUES (?, ?)`,
			i, store.VecLiteral(vec(float32(i)))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(`DELETE FROM chunks_vec WHERE rowid <= ?`, n-keep); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func nearest(t *testing.T, db *sql.DB, marker float32, k int) []int64 {
	t.Helper()
	rows, err := db.Query(`SELECT rowid FROM chunks_vec WHERE embedding MATCH ? AND k = ? ORDER BY distance`,
		store.VecLiteral(vec(marker)), k)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func TestCompactVectors_dropsTheChunksDeletesLeftBehind(t *testing.T) {
	db := writeDB(t)
	churnVectors(t, db, 3000, 100)
	before := nearest(t, db, 2950, 10)

	got, err := CompactVectors(context.Background(), db)
	if err != nil {
		t.Fatalf("CompactVectors() err = %v", err)
	}

	want := VecCompaction{Compacted: true, Rows: 100, ChunksBefore: 3, ChunksAfter: 1}
	if got.Compacted != want.Compacted || got.Rows != want.Rows ||
		got.ChunksBefore != want.ChunksBefore || got.ChunksAfter != want.ChunksAfter {
		t.Errorf("CompactVectors() = %+v, want %+v", got, want)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_vec_chunks`); n != 1 {
		t.Errorf("chunks_vec_chunks = %d, want 1", n)
	}
	// Same rowids, same vectors: retrieval joins chunks_vec to chunks on rowid.
	if after := nearest(t, db, 2950, 10); !slices.Equal(after, before) {
		t.Errorf("nearest after compaction = %v, want %v", after, before)
	}
	if dim, err := store.BuiltDim(db); err != nil || dim != writeDim {
		t.Errorf("BuiltDim() = %d, %v, want %d", dim, err, writeDim)
	}
}

func TestCompactVectors_leavesAHealthyTableAlone(t *testing.T) {
	db := writeDB(t)
	churnVectors(t, db, 1500, 1400)

	got, err := CompactVectors(context.Background(), db)
	if err != nil {
		t.Fatalf("CompactVectors() err = %v", err)
	}
	if got.Compacted || got.ChunksBefore != 2 || got.Rows != 1400 {
		t.Errorf("CompactVectors() = %+v, want untouched with 2 chunks and 1400 rows", got)
	}
}

func TestCompactVectorsAndLog_aFailureIsAWarning(t *testing.T) {
	db := writeDB(t)
	churnVectors(t, db, 3000, 100)
	logs := &capture{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	CompactVectorsAndLog(ctx, db, slog.New(logs))

	r, ok := logs.find("compacting the vector index failed")
	if !ok || r.Level != slog.LevelWarn {
		t.Fatalf("want a warning, records = %v", logs.records)
	}
	// Nothing changed: the transaction rolled back whole.
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_vec_rowids`); n != 100 {
		t.Errorf("rows = %d, want 100", n)
	}
}

func TestWarnVectorBloat_warnsWithoutTouchingTheTable(t *testing.T) {
	db := writeDB(t)
	churnVectors(t, db, 3000, 100)
	logs := &capture{}

	WarnVectorBloat(context.Background(), db, slog.New(logs), "repo", "shop")

	r, ok := logs.find("vector index bloated, compacted at next boot")
	if !ok || r.Level != slog.LevelWarn {
		t.Fatalf("want a bloat warning, records = %v", logs.records)
	}
	attrs := map[string]string{}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	for k, v := range map[string]string{"repo": "shop", "rows": "100", "chunks": "3", "chunks_needed": "1"} {
		if attrs[k] != v {
			t.Errorf("attr %s = %q, want %q (all: %v)", k, attrs[k], v, attrs)
		}
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_vec_chunks`); n != 3 {
		t.Errorf("chunks_vec_chunks = %d, want 3 untouched", n)
	}
}

func TestLogVectorIndexAtBoot_compactsAndVacuumsABloatedTable(t *testing.T) {
	db := writeDB(t)
	churnVectors(t, db, 3000, 100)
	logs := &capture{}

	LogVectorIndexAtBoot(context.Background(), db, slog.New(logs))

	for _, msg := range []string{"vector index compacted", "database vacuumed"} {
		if _, ok := logs.find(msg); !ok {
			t.Errorf("no %q line, records = %v", msg, logs.records)
		}
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_vec_chunks`); n != 1 {
		t.Errorf("chunks_vec_chunks = %d, want 1", n)
	}
}

// A vacuum takes minutes on a production file and holds the boot: a healthy
// table must not pay for one.
func TestLogVectorIndexAtBoot_leavesAHealthyTableAlone(t *testing.T) {
	db := writeDB(t)
	churnVectors(t, db, 10, 10)
	logs := &capture{}

	LogVectorIndexAtBoot(context.Background(), db, slog.New(logs))

	if _, ok := logs.find("database vacuumed"); ok {
		t.Error("a healthy table was vacuumed")
	}
}

// A copy longer than one heartbeat says where it has got to while it runs.
func TestCompactVectorsAndLog_heartbeatReportsProgress(t *testing.T) {
	db := writeDB(t)
	churnVectors(t, db, 6000, 1000)
	defer func(d time.Duration, b int) { compactHeartbeat, compactBatch = d, b }(compactHeartbeat, compactBatch)
	compactHeartbeat, compactBatch = time.Millisecond, 64
	logs := &capture{}

	CompactVectorsAndLog(context.Background(), db, slog.New(logs), "reason", "boot")

	// The last heartbeat: the first may fire while the table is still being
	// measured, before any step has begun.
	var attrs map[string]string
	logs.mu.Lock()
	for _, r := range logs.records {
		if r.Message == "compacting the vector index, still running" {
			attrs = map[string]string{}
			r.Attrs(func(a slog.Attr) bool {
				attrs[a.Key] = a.Value.String()
				return true
			})
		}
	}
	logs.mu.Unlock()
	if attrs == nil {
		t.Fatalf("no heartbeat, records = %v", logs.records)
	}
	for _, k := range []string{"reason", "step", "done", "total", "elapsed"} {
		if attrs[k] == "" {
			t.Errorf("heartbeat lacks %s: %v", k, attrs)
		}
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_vec_rowids`); n != 1000 {
		t.Errorf("rows = %d, want 1000", n)
	}
	if got := nearest(t, db, 5999, 1); len(got) != 1 || got[0] != 5999 {
		t.Errorf("nearest = %v, want [5999]", got)
	}
}
