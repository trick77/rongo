package indexer

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/store/storetest"
	"github.com/trick77/rongo/internal/symbols"
)

const writeDim = 4

// writeDB opens a migrated database holding one repository row, because files
// reference repo_state.
func writeDB(t *testing.T) *sql.DB {
	t.Helper()
	db := storetest.Open(t, writeDim)
	if _, err := db.Exec(`INSERT INTO repo_state (name, clone_url, branch) VALUES ('shop', 'file:///x', 'master')`); err != nil {
		t.Fatalf("seed repo_state: %v", err)
	}
	return db
}

func vec(marker float32) []float32 {
	v := make([]float32, writeDim)
	for i := range v {
		v[i] = marker
	}
	return v
}

func sampleChunks() []Chunk {
	return []Chunk{
		{Ordinal: 0, StartLine: 1, EndLine: 4, Symbol: "run", Text: "enriched one",
			RawText: "public void run() {}", SearchText: "public void run() {}", ContentHash: "h1"},
		{Ordinal: 1, StartLine: 5, EndLine: 9, Symbol: "seen", Text: "enriched two",
			RawText: "public int seen() { return 0; }", SearchText: "public int seen() { return 0; }", ContentHash: "h2"},
	}
}

func TestReplaceFile_keywordLaneIndexesSearchTextNotTheComment(t *testing.T) {
	// Given: a chunk whose comment was stripped. RawText keeps the comment for
	// citations; the keyword lane must not be able to match on it, or the
	// principle holds only for the vector lane and the full-text lane quietly
	// answers from prose.
	db := writeDB(t)
	w := NewWriter(db)
	chunks := []Chunk{{
		Ordinal: 0, StartLine: 1, EndLine: 3, Symbol: "run",
		RawText:     "// sends the teaser mail\nvoid run() { sender.send(); }",
		SearchText:  "void run() { sender.send(); }",
		Text:        "enriched",
		ContentHash: "h1",
	}}
	if err := w.ReplaceFile(context.Background(), "shop", "src/A.java", "sha", "java", 10,
		chunks, [][]float32{vec(1)}, nil, nil); err != nil {
		t.Fatalf("ReplaceFile: %v", err)
	}

	// Then
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH 'teaser'`); n != 0 {
		t.Errorf("keyword lane matched the stripped comment %d times, want 0", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH 'sender'`); n != 1 {
		t.Errorf("keyword lane matched the code %d times, want 1", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks WHERE raw_text LIKE '%teaser%'`); n != 1 {
		t.Errorf("chunks.raw_text lost the comment (%d rows) — a citation must quote the real file", n)
	}
}

func countOf(t testing.TB, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func TestReplaceFile_isAtomic(t *testing.T) {
	// Given: the second vector has the wrong width, so the write fails partway.
	// A half-written file leaves the vector lane and the keyword lane disagreeing
	// about what exists, and every later result set is quietly wrong.
	db := writeDB(t)
	testee := NewWriter(db)

	// When
	err := testee.ReplaceFile(context.Background(), "shop", "src/A.java", "abc123", "java", 64,
		sampleChunks(), [][]float32{vec(1), {1, 2}}, nil, nil)

	// Then
	if err == nil {
		t.Fatal("ReplaceFile() err = nil, want the dimension rejected")
	}
	// The rejection must come from vec0 DURING the transaction, not from a
	// pre-flight guard: only then does this exercise the rollback at all. The
	// count guard cannot fire here — a wrong WIDTH is not a wrong COUNT.
	if !strings.Contains(err.Error(), "chunk 1") {
		t.Errorf("error = %q, want the failure to name the chunk it died on, i.e. to have happened mid-transaction", err)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM files`,
		`SELECT COUNT(*) FROM chunks`,
		`SELECT COUNT(*) FROM chunks_vec`,
		`SELECT COUNT(*) FROM chunks_fts`,
	} {
		if n := countOf(t, db, q); n != 0 {
			t.Errorf("%s = %d after a failed write, want 0 — the transaction did not roll back", q, n)
		}
	}
}

func TestReplaceFile_replacesRatherThanAccumulates(t *testing.T) {
	// Given: the same path indexed twice, as every re-index does. vec0 cannot
	// take part in triggers or FK cascades, so the 1:1 bridge to chunks is
	// maintained by hand, and it is exactly the thing that rots silently.
	db := writeDB(t)
	testee := NewWriter(db)
	ctx := context.Background()
	write := func() {
		t.Helper()
		if err := testee.ReplaceFile(ctx, "shop", "src/A.java", "abc123", "java", 64,
			sampleChunks(), [][]float32{vec(1), vec(2)},
			[]symbols.Symbol{{Name: "run", Kind: "method", Line: 1}}, nil); err != nil {
			t.Fatalf("ReplaceFile() err = %v", err)
		}
	}
	write()

	// When
	write()

	// Then
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks`); n != 2 {
		t.Errorf("chunks = %d after two runs, want 2", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_vec`); n != 2 {
		t.Errorf("chunks_vec = %d after two runs, want 2", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_fts`); n != 2 {
		t.Errorf("chunks_fts = %d after two runs, want 2", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM symbols`); n != 1 {
		t.Errorf("symbols = %d after two runs, want 1", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM files`); n != 1 {
		t.Errorf("files = %d after two runs, want 1", n)
	}
	joined := countOf(t, db, `
		SELECT COUNT(*) FROM chunks c
		JOIN chunks_vec v ON v.rowid = c.id
		JOIN chunks_fts f ON f.rowid = c.id`)
	if joined != 2 {
		t.Errorf("only %d of 2 chunks have a matching vector AND keyword row", joined)
	}
}

func TestDeleteFile_clearsAllThreeChunkTables(t *testing.T) {
	// Given
	db := writeDB(t)
	testee := NewWriter(db)
	ctx := context.Background()
	if err := testee.ReplaceFile(ctx, "shop", "src/A.java", "abc123", "java", 64,
		sampleChunks(), [][]float32{vec(1), vec(2)}, nil, nil); err != nil {
		t.Fatalf("ReplaceFile() err = %v", err)
	}

	// When
	if err := testee.DeleteFile(ctx, "shop", "src/A.java"); err != nil {
		t.Fatalf("DeleteFile() err = %v", err)
	}

	// Then: an orphaned vector row would keep answering questions about code
	// that is gone, which is the "never invent" invariant violated by omission.
	for _, q := range []string{
		`SELECT COUNT(*) FROM files`,
		`SELECT COUNT(*) FROM chunks`,
		`SELECT COUNT(*) FROM chunks_vec`,
		`SELECT COUNT(*) FROM chunks_fts`,
	} {
		if n := countOf(t, db, q); n != 0 {
			t.Errorf("%s = %d after DeleteFile, want 0", q, n)
		}
	}
	// Row count zero and index clean are not the same claim for fts5: the
	// tokens live in a separate b-tree, and a term left behind there keeps
	// answering searches about code that is gone.
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_fts WHERE raw_text MATCH ?`, `"seen"`); n != 0 {
		t.Errorf("a term from the deleted chunk still matches (%d hits); the fts5 index was not cleared", n)
	}
}

func TestDeleteFile_onAnUnknownPathIsNotAnError(t *testing.T) {
	// Given: a diff can name a path that was never indexed (it was skipped, or
	// added and deleted between two polls).
	db := writeDB(t)

	// When
	err := NewWriter(db).DeleteFile(context.Background(), "shop", "never/seen.java")

	// Then
	if err != nil {
		t.Errorf("DeleteFile() err = %v, want nil for a path that was never indexed", err)
	}
}

func TestRecordSkipped_clearsChunksOfAFileThatUsedToBeIndexed(t *testing.T) {
	// Given: a file that was indexed and has since grown past the size ceiling
	// or gained a secret. Its old chunks must go, or the index keeps serving
	// content the selector has decided not to index.
	db := writeDB(t)
	testee := NewWriter(db)
	ctx := context.Background()
	if err := testee.ReplaceFile(ctx, "shop", "src/A.java", "abc123", "java", 64,
		sampleChunks(), [][]float32{vec(1), vec(2)}, nil, nil); err != nil {
		t.Fatalf("ReplaceFile() err = %v", err)
	}

	// When
	if err := testee.RecordSkipped(ctx, "shop", "src/A.java", "def456", "java", string(SkipSecret), 99); err != nil {
		t.Fatalf("RecordSkipped() err = %v", err)
	}

	// Then
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks`); n != 0 {
		t.Errorf("chunks = %d, want 0", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_vec`); n != 0 {
		t.Errorf("chunks_vec = %d, want 0", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_fts`); n != 0 {
		t.Errorf("chunks_fts = %d, want 0", n)
	}
}

// storedSymbols reads back what ReplaceFile recorded, as "name:kind" pairs.
func storedSymbols(t *testing.T, db *sql.DB, lang string, syms []symbols.Symbol) []string {
	t.Helper()
	err := NewWriter(db).ReplaceFile(context.Background(), "shop", "src/A."+lang, "abc123", lang, 64,
		sampleChunks(), [][]float32{vec(1), vec(2)}, syms, nil)
	if err != nil {
		t.Fatalf("ReplaceFile() err = %v, want nil", err)
	}
	rows, err := db.Query(`
		SELECT s.name, s.kind FROM symbols s
		JOIN files f ON f.id = s.file_id
		WHERE f.path = ? ORDER BY s.name`, "src/A."+lang)
	if err != nil {
		t.Fatalf("select symbols: %v", err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got = append(got, name+":"+kind)
	}
	return got
}

// TestReplaceFile_recordsOnlyDefinitionSymbols: the denylist is per language
// because a ctags kind is not portable. A Go struct field named like a
// function made the reference walk resolve a behavioural question onto a
// struct; "member" is a METHOD in Python and "constant" an arrow function in
// TypeScript; every key of a JSON file is a "symbol" (one eval fixture
// defined "candidates" 65 times and spent the walk's whole budget).
func TestReplaceFile_recordsOnlyDefinitionSymbols(t *testing.T) {
	cases := []struct {
		lang string
		syms []symbols.Symbol
		want string
	}{
		{"go", []symbols.Symbol{
			{Name: "candidates", Kind: "func", Line: 39},
			{Name: "ladder", Kind: "struct", Line: 599},
			{Name: "named", Kind: "member", Line: 604, Scope: "ask.ladder"},
			{Name: "gateTemperature", Kind: "const", Line: 41},
			{Name: "ask", Kind: "package", Line: 1},
		}, "candidates:func gateTemperature:const ladder:struct"},
		{"py", []symbols.Symbol{
			{Name: "Foo", Kind: "class", Line: 1},
			{Name: "method_a", Kind: "member", Line: 2, Scope: "Foo"},
		}, "Foo:class method_a:member"},
		{"ts", []symbols.Symbol{
			{Name: "arrow", Kind: "constant", Line: 1},
			{Name: "Alias", Kind: "alias", Line: 3},
		}, "Alias:alias arrow:constant"},
		{"json", []symbols.Symbol{
			{Name: "0", Kind: "object", Line: 2},
			{Name: "candidates", Kind: "string", Line: 3},
		}, ""},
		{"sql", []symbols.Symbol{
			{Name: "clarifications", Kind: "table", Line: 201},
			{Name: "reason", Kind: "field", Line: 244, Scope: "clarifications"},
			{Name: "idx_files_repo", Kind: "index", Line: 66},
		}, "clarifications:table"},
	}
	for _, tc := range cases {
		t.Run(tc.lang, func(t *testing.T) {
			if got := strings.Join(storedSymbols(t, writeDB(t), tc.lang, tc.syms), " "); got != tc.want {
				t.Errorf("symbols = %q, want %q", got, tc.want)
			}
		})
	}
}
