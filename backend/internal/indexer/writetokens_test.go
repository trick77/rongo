package indexer

import (
	"context"
	"testing"

	"github.com/trick77/rongo/internal/edges"
)

// A token belongs to the version of the file it was read from. Re-indexing has
// to replace them with the chunks, or an edge outlives the line that declared
// it and retrieval crosses a boundary the code no longer has.
func TestReplaceFile_replacesIntegrationTokensWithTheFile(t *testing.T) {
	// Given: a file indexed with one destination.
	db := writeDB(t)
	testee := NewWriter(db)
	if err := testee.ReplaceFile(context.Background(), "shop", "src/A.java", "sha1", "java", 10,
		sampleChunks(), [][]float32{vec(1), vec(2)}, nil,
		[]edges.Token{{Kind: edges.KindDestination, Value: "old-queue", Line: 1}}); err != nil {
		t.Fatalf("first ReplaceFile: %v", err)
	}

	// When: the same path is indexed again, the queue renamed and a route added.
	if err := testee.ReplaceFile(context.Background(), "shop", "src/A.java", "sha2", "java", 10,
		sampleChunks(), [][]float32{vec(1), vec(2)}, nil,
		[]edges.Token{
			{Kind: edges.KindDestination, Value: "new-queue", Line: 18},
			{Kind: edges.KindRoute, Value: "/orders", Line: 50},
		}); err != nil {
		t.Fatalf("second ReplaceFile: %v", err)
	}

	// Then: only the new ones are left, as written.
	var kind string
	var line int
	if err := db.QueryRow(`
		SELECT t.kind, t.line FROM integration_tokens t
		JOIN files f ON f.id = t.file_id
		WHERE f.repo = 'shop' AND t.value = 'new-queue'`).Scan(&kind, &line); err != nil {
		t.Fatalf("read the token back: %v", err)
	}
	if kind != string(edges.KindDestination) || line != 18 {
		t.Errorf("stored %s at line %d, want a destination at 18", kind, line)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM integration_tokens`); n != 2 {
		t.Errorf("tokens after re-index = %d, want the 2 new ones", n)
	}
}
