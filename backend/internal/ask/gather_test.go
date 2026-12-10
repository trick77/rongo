package ask

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/retrieve"
	"github.com/trick77/rongo/internal/store/storetest"
)

func gatherDB(t *testing.T) *sql.DB {
	t.Helper()
	db := storetest.Open(t, 4)
	if _, err := db.Exec(
		`INSERT INTO repo_state (name, clone_url, branch) VALUES ('peeq', 'file:///x', 'master')`); err != nil {
		t.Fatalf("seed repo: %v", err)
	}
	return db
}

// seedChunk inserts one chunk and returns its id, so a test can hand it to the
// gatherer as if the search had returned it.
func seedChunk(t *testing.T, db *sql.DB, path string, ordinal, start, end int, symbol, body string) int64 {
	t.Helper()
	var fileID int64
	err := db.QueryRow(`SELECT id FROM files WHERE repo='peeq' AND path=?`, path).Scan(&fileID)
	if errors.Is(err, sql.ErrNoRows) {
		res, err := db.Exec(`INSERT INTO files (repo, path, sha) VALUES ('peeq', ?, 'sha')`, path)
		if err != nil {
			t.Fatalf("seed file: %v", err)
		}
		fileID, _ = res.LastInsertId()
	} else if err != nil {
		t.Fatalf("look up file: %v", err)
	}
	res, err := db.Exec(`
		INSERT INTO chunks (file_id, ordinal, start_line, end_line, symbol, raw_text, content_hash)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		fileID, ordinal, start, end, symbol, body, path+string(rune('a'+ordinal)))
	if err != nil {
		t.Fatalf("seed chunk: %v", err)
	}
	id, _ := res.LastInsertId()
	if _, err := db.Exec(`INSERT INTO chunks_fts (rowid, raw_text) VALUES (?, ?)`, id, body); err != nil {
		t.Fatalf("seed fts: %v", err)
	}
	return id
}

func seedSymbol(t *testing.T, db *sql.DB, path, name string, line int) {
	t.Helper()
	var fileID int64
	if err := db.QueryRow(`SELECT id FROM files WHERE repo='peeq' AND path=?`, path).Scan(&fileID); err != nil {
		t.Fatalf("look up file for symbol: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO symbols (file_id, name, kind, line) VALUES (?, ?, 'func', ?)`, fileID, name, line); err != nil {
		t.Fatalf("seed symbol: %v", err)
	}
}

func hitFor(t *testing.T, db *sql.DB, id int64) retrieve.Hit {
	t.Helper()
	var h retrieve.Hit
	err := db.QueryRow(`
		SELECT c.id, f.repo, r.branch, f.path, c.symbol, c.raw_text, c.start_line, c.end_line
		FROM chunks c JOIN files f ON f.id=c.file_id JOIN repo_state r ON r.name=f.repo
		WHERE c.id = ?`, id).Scan(
		&h.ChunkID, &h.Repo, &h.Branch, &h.Path, &h.Symbol, &h.RawText, &h.StartLine, &h.EndLine)
	if err != nil {
		t.Fatalf("load hit: %v", err)
	}
	return h
}

func paths(sources []Source) []string {
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = s.Path
	}
	return out
}

func has(sources []Source, path string) bool {
	for _, s := range sources {
		if s.Path == path {
			return true
		}
	}
	return false
}

// hasIn is has() for a corpus with more than one repository, where the path
// alone no longer identifies a file — which is the whole subject of the
// cross-repository tests below.
func hasIn(sources []Source, repo, path string) bool {
	for _, s := range sources {
		if s.Repo == repo && s.Path == path {
			return true
		}
	}
	return false
}

func repoPaths(sources []Source) []string {
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = s.Repo + "/" + s.Path
	}
	return out
}

// seedRepo adds a second repository to a gatherDB, so a test can put the same
// symbol name in two products the way peeq and loom really do.
func seedRepo(t *testing.T, db *sql.DB, repo string) {
	t.Helper()
	if _, err := db.Exec(
		`INSERT INTO repo_state (name, clone_url, branch) VALUES (?, 'file:///x', 'master')`, repo); err != nil {
		t.Fatalf("seed repo %s: %v", repo, err)
	}
}

// seedChunkIn and seedSymbolIn are seedChunk/seedSymbol with the repository
// spelled out. The originals stay as they are — every existing test is
// single-repository and reads better without the extra argument.
func seedChunkIn(t *testing.T, db *sql.DB, repo, path string, ordinal, start, end int, symbol, body string) int64 {
	t.Helper()
	var fileID int64
	err := db.QueryRow(`SELECT id FROM files WHERE repo=? AND path=?`, repo, path).Scan(&fileID)
	if errors.Is(err, sql.ErrNoRows) {
		res, err := db.Exec(`INSERT INTO files (repo, path, sha) VALUES (?, ?, 'sha')`, repo, path)
		if err != nil {
			t.Fatalf("seed file: %v", err)
		}
		fileID, _ = res.LastInsertId()
	} else if err != nil {
		t.Fatalf("look up file: %v", err)
	}
	res, err := db.Exec(`
		INSERT INTO chunks (file_id, ordinal, start_line, end_line, symbol, raw_text, content_hash)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		fileID, ordinal, start, end, symbol, body, repo+path+string(rune('a'+ordinal)))
	if err != nil {
		t.Fatalf("seed chunk: %v", err)
	}
	id, _ := res.LastInsertId()
	if _, err := db.Exec(`INSERT INTO chunks_fts (rowid, raw_text) VALUES (?, ?)`, id, body); err != nil {
		t.Fatalf("seed fts: %v", err)
	}
	return id
}

func seedSymbolIn(t *testing.T, db *sql.DB, repo, path, name string, line int) {
	t.Helper()
	var fileID int64
	if err := db.QueryRow(`SELECT id FROM files WHERE repo=? AND path=?`, repo, path).Scan(&fileID); err != nil {
		t.Fatalf("look up file for symbol: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO symbols (file_id, name, kind, line) VALUES (?, ?, 'func', ?)`, fileID, name, line); err != nil {
		t.Fatalf("seed symbol: %v", err)
	}
}

func hitInFor(t *testing.T, db *sql.DB, id int64) retrieve.Hit {
	t.Helper()
	var h retrieve.Hit
	err := db.QueryRow(`
		SELECT c.id, f.repo, r.branch, f.path, c.symbol, c.raw_text, c.start_line, c.end_line
		FROM chunks c JOIN files f ON f.id=c.file_id JOIN repo_state r ON r.name=f.repo
		WHERE c.id = ?`, id).Scan(
		&h.ChunkID, &h.Repo, &h.Branch, &h.Path, &h.Symbol, &h.RawText, &h.StartLine, &h.EndLine)
	if err != nil {
		t.Fatalf("load hit: %v", err)
	}
	return h
}

// TestGather_resolvesASymbolInItsOwnRepositoryFirst is finding B from the
// phase 4b hand-check, as a test. peeq and loom both define randomToken, byte
// for byte — sibling products built from the same template do this constantly.
// The walk started from peeq and cited loom's copy, because the query excluded
// only the source file itself and then ordered by definer count and path, and
// "loom/..." sorts before "peeq/...".
//
// Nothing about that is visible to a reader: the answer says peeq and the link
// opens the other product. The name-based reference walk is what "the gathered
// code really references the symbol" was implemented as, so the invariant was
// formally met and materially broken.
func TestGather_resolvesASymbolInItsOwnRepositoryFirst(t *testing.T) {
	db := gatherDB(t)
	seedRepo(t, db, "loom")

	hitID := seedChunkIn(t, db, "peeq", "backend/internal/auth/grant.go", 0, 1, 20, "issueGrant",
		"func issueGrant() string { return randomToken(32) }")
	seedChunkIn(t, db, "peeq", "backend/internal/auth/session.go", 0, 135, 141, "randomToken",
		"func randomToken(n int) string { return \"\" }")
	seedSymbolIn(t, db, "peeq", "backend/internal/auth/session.go", "randomToken", 135)
	// loom's identical copy, and its path sorts first.
	seedChunkIn(t, db, "loom", "backend/internal/auth/session.go", 0, 129, 141, "randomToken",
		"func randomToken(n int) string { return \"\" }")
	seedSymbolIn(t, db, "loom", "backend/internal/auth/session.go", "randomToken", 129)

	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000})

	got, err := g.Gather(context.Background(), []retrieve.Hit{hitInFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	if !hasIn(got, "peeq", "backend/internal/auth/session.go") {
		t.Errorf("sources = %v, want peeq's own definition", repoPaths(got))
	}
	if hasIn(got, "loom", "backend/internal/auth/session.go") {
		t.Errorf("sources = %v, want no citation into loom — peeq defines randomToken itself", repoPaths(got))
	}
}

// TestGather_stillCrossesToAnotherRepositoryForASymbolItDoesNotDefine keeps
// the other half of the invariant alive. Composition over a real dependency —
// peeq calling into go-sqlite3 — is the reason crossing a repository boundary
// exists at all, and a same-repository-first rule that never crosses would
// break every composed answer to fix a name collision.
func TestGather_stillCrossesToAnotherRepositoryForASymbolItDoesNotDefine(t *testing.T) {
	db := gatherDB(t)
	seedRepo(t, db, "go-sqlite3")

	hitID := seedChunkIn(t, db, "peeq", "backend/internal/store/store.go", 0, 1, 20, "Open",
		"func Open(p string) error { return ZeroBlob(p) }")
	seedChunkIn(t, db, "go-sqlite3", "blob.go", 0, 40, 60, "ZeroBlob",
		"func ZeroBlob(p string) error { return nil }")
	seedSymbolIn(t, db, "go-sqlite3", "blob.go", "ZeroBlob", 40)

	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000})

	got, err := g.Gather(context.Background(), []retrieve.Hit{hitInFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	if !hasIn(got, "go-sqlite3", "blob.go") {
		t.Errorf("sources = %v, want the definition peeq does not have itself", repoPaths(got))
	}
}

func TestGather_followsASymbolIntoAFileTheSearchNeverReturned(t *testing.T) {
	// The point of gathering. A mechanism runs over a handler, a service and a
	// template; plain top-k returns the handler and the answer needs the rest.
	// If this fixture's second file were also a search hit, the test would pass
	// with the reference walk deleted.
	db := gatherDB(t)
	hitID := seedChunk(t, db, "backend/internal/httpapi/grant.go", 0, 1, 20, "issueGrant",
		"func issueGrant(w http.ResponseWriter) { store.NewGrant(ctx) }")
	seedChunk(t, db, "backend/internal/playbackgrant/store.go", 0, 1, 30, "NewGrant",
		"func NewGrant(ctx context.Context) (Grant, error) { return Grant{}, nil }")
	seedSymbol(t, db, "backend/internal/playbackgrant/store.go", "NewGrant", 1)

	g := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000})

	got, err := g.Gather(context.Background(), []retrieve.Hit{hitFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	if !has(got, "backend/internal/playbackgrant/store.go") {
		t.Fatalf("sources = %v, want the referenced file pulled in", paths(got))
	}
	for _, s := range got {
		if s.Path == "backend/internal/playbackgrant/store.go" && !strings.Contains(s.Reason, "NewGrant") {
			t.Errorf("reason = %q, want it to name the symbol that led here", s.Reason)
		}
	}
}

// TestGather_followsACallIntoAHelperOfTheSameFile is the live miss: the
// release check was a hit, the date rule it calls sat in a private helper a
// few lines below, and the walk never offered it — the source's own file was
// excluded from its own references. The answer said the logic was "not among
// the sources" one chunk away from a source it had.
func TestGather_followsACallIntoAHelperOfTheSameFile(t *testing.T) {
	db := gatherDB(t)
	path := "security/ServiceSchadenfallFreigaben.java"
	hitID := seedChunk(t, db, path, 0, 40, 60, "isFreigegeben",
		"boolean isFreigegeben(Fall fall) { return personengruppeOk(fall) && isNachUvivStart(fall); }")
	seedChunk(t, db, path, 1, 70, 72, "isNachUvivStart",
		"private static boolean isNachUvivStart(Fall fall) { return isAmOderNachUvivStart(fall.getEreignisdatum()); }")
	seedSymbol(t, db, path, "isNachUvivStart", 70)
	// A helper of the same file that the hit does not call stays out.
	seedChunk(t, db, path, 2, 80, 82, "unused",
		"private static boolean unused() { return false; }")
	seedSymbol(t, db, path, "unused", 80)

	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		Gather(context.Background(), []retrieve.Hit{hitFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	var helper, unused bool
	for _, s := range got {
		switch s.Symbol {
		case "isNachUvivStart":
			helper = true
			if !strings.Contains(s.Reason, "isNachUvivStart") {
				t.Errorf("reason = %q, want the call that led here", s.Reason)
			}
		case "unused":
			unused = true
		}
	}
	if !helper {
		t.Errorf("sources = %v, want the called helper of the same file", symbolsOf(got))
	}
	if unused {
		t.Errorf("sources = %v, want the helper nothing calls left out", symbolsOf(got))
	}

	// The harness arm without it is the walk as it was.
	got, err = NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000, NoSameFile: true}).
		Gather(context.Background(), []retrieve.Hit{hitFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	if len(got) != 1 {
		t.Errorf("NoSameFile: sources = %v, want the hit alone", symbolsOf(got))
	}
}

func symbolsOf(sources []Source) []string {
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = s.Path + ":" + s.Symbol
	}
	return out
}

func TestGather_doesNotFollowASymbolThatIsOnlyDeclaredNotReferenced(t *testing.T) {
	// The manifest says which repo a symbol belongs to; the reference says
	// whether it counts. Pulling in every file that merely DEFINES a name would
	// drag the whole corpus into the context.
	db := gatherDB(t)
	hitID := seedChunk(t, db, "backend/internal/httpapi/grant.go", 0, 1, 20, "issueGrant",
		"func issueGrant(w http.ResponseWriter) { return }")
	seedChunk(t, db, "backend/internal/unrelated/store.go", 0, 1, 30, "NewGrant",
		"func NewGrant() {}")
	seedSymbol(t, db, "backend/internal/unrelated/store.go", "NewGrant", 1)

	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		Gather(context.Background(), []retrieve.Hit{hitFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	if has(got, "backend/internal/unrelated/store.go") {
		t.Errorf("sources = %v, want the unreferenced definition left out", paths(got))
	}
}

func TestGather_respectsTheHopBudget(t *testing.T) {
	// A chain of three files with one hop allowed reaches the second, not the
	// third. Without a cap a single question walks the corpus.
	db := gatherDB(t)
	hitID := seedChunk(t, db, "a.go", 0, 1, 10, "one", "func one() { two() }")
	seedChunk(t, db, "b.go", 0, 1, 10, "two", "func two() { three() }")
	seedSymbol(t, db, "b.go", "two", 1)
	seedChunk(t, db, "c.go", 0, 1, 10, "three", "func three() {}")
	seedSymbol(t, db, "c.go", "three", 1)

	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		Gather(context.Background(), []retrieve.Hit{hitFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	if !has(got, "b.go") {
		t.Errorf("sources = %v, want the first hop", paths(got))
	}
	if has(got, "c.go") {
		t.Errorf("sources = %v, want the second hop refused", paths(got))
	}
}

func TestGather_theBudgetNeverEvictsASearchHit(t *testing.T) {
	// Capping context is normal; dropping the chunk the answer was built on is
	// not. A citation pointing at evicted material is a citation rongo cannot
	// stand behind.
	db := gatherDB(t)
	big := strings.Repeat("x ", 4000)
	hitID := seedChunk(t, db, "hit.go", 0, 1, 10, "target", "func target() { helper() }")
	seedChunk(t, db, "helper.go", 0, 1, 10, "helper", "func helper() { "+big+" }")
	seedSymbol(t, db, "helper.go", "helper", 1)

	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 100}).
		Gather(context.Background(), []retrieve.Hit{hitFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	if !has(got, "hit.go") {
		t.Fatalf("sources = %v, want the search hit kept whatever the budget", paths(got))
	}
	if has(got, "helper.go") {
		t.Errorf("sources = %v, want the oversized follow-up dropped by the budget", paths(got))
	}
}

func TestGather_ignoresANameThatHalfTheCorpusDefines(t *testing.T) {
	// Measured on the real index: Close is defined in 31 files, err in 23. A
	// name that many files define says nothing about which one this code
	// depends on, and following them burns the budget on whatever sorts first.
	db := gatherDB(t)
	hitID := seedChunk(t, db, "hit.go", 0, 1, 10, "target",
		"func target() { defer f.Close(); NewGrant() }")
	// Six files define Close. One defines NewGrant.
	for _, p := range []string{"aa.go", "ab.go", "ac.go", "ad.go", "ae.go", "af.go"} {
		seedChunk(t, db, p, 0, 1, 10, "Close", "func Close() {}")
		seedSymbol(t, db, p, "Close", 1)
	}
	seedChunk(t, db, "zz_grant.go", 0, 1, 10, "NewGrant", "func NewGrant() {}")
	seedSymbol(t, db, "zz_grant.go", "NewGrant", 1)

	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		Gather(context.Background(), []retrieve.Hit{hitFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	if !has(got, "zz_grant.go") {
		t.Errorf("sources = %v, want the selective name followed despite sorting last", paths(got))
	}
	for _, s := range got {
		if strings.HasPrefix(s.Path, "a") {
			t.Errorf("sources = %v, want the over-defined name ignored", paths(got))
			break
		}
	}
}

func TestGather_crossesARepoBoundaryOnTheSamePath(t *testing.T) {
	// Two repositories routinely share a path. Excluding the path everywhere
	// instead of only in this repository would make a shared-library reference
	// unreachable — and the corpus is explicitly multi-repo.
	db := gatherDB(t)
	if _, err := db.Exec(`INSERT INTO repo_state (name, clone_url, branch) VALUES ('commons', 'file:///y', 'master')`); err != nil {
		t.Fatalf("seed repo: %v", err)
	}
	hitID := seedChunk(t, db, "internal/config/config.go", 0, 1, 10, "Load", "func Load() { ParseYAML() }")
	res, err := db.Exec(`INSERT INTO files (repo, path, sha) VALUES ('commons', 'internal/config/config.go', 'sha')`)
	if err != nil {
		t.Fatalf("seed other repo file: %v", err)
	}
	fileID, _ := res.LastInsertId()
	if _, err := db.Exec(`
		INSERT INTO chunks (file_id, ordinal, start_line, end_line, symbol, raw_text, content_hash)
		VALUES (?, 0, 1, 10, 'ParseYAML', 'func ParseYAML() {}', 'h-commons')`, fileID); err != nil {
		t.Fatalf("seed other repo chunk: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO symbols (file_id, name, kind, line) VALUES (?, 'ParseYAML', 'func', 1)`, fileID); err != nil {
		t.Fatalf("seed other repo symbol: %v", err)
	}

	got, err := NewGatherer(db, GatherOptions{MaxHops: 1, TokenBudget: 10000}).
		Gather(context.Background(), []retrieve.Hit{hitFor(t, db, hitID)})
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	var reached bool
	for _, s := range got {
		if s.Repo == "commons" && s.Path == "internal/config/config.go" {
			reached = true
		}
	}
	if !reached {
		t.Errorf("sources = %v, want the same path in the OTHER repository reachable", paths(got))
	}
}

func TestGather_returnsNothingForNoHits(t *testing.T) {
	// "No hit means no hit." Gathering must not invent a starting point.
	got, err := NewGatherer(gatherDB(t), GatherOptions{MaxHops: 2, TokenBudget: 1000}).
		Gather(context.Background(), nil)
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("sources = %v, want none", paths(got))
	}
}
