package indexer

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/trick77/rongo/internal/repos"
	"github.com/trick77/rongo/internal/store/storetest"
)

func TestSyncSpecs_writesStagesAndEmptyStagesNamesTheOnesNoFileIsUnder(t *testing.T) {
	// Given: an infrastructure repository declaring two stages, and an
	// index holding a file under only one of them.
	db := storetest.Open(t, 1536)
	s := NewStateStore(db)
	ctx := context.Background()
	spec := repos.Spec{Name: "acme-infra", CloneURL: "/tmp/acme-infra", Enabled: true, Stages: []repos.Stage{
		{Name: "prod", Prefix: "prod/", Aliases: []string{"production"}},
		{Name: "intg", Prefix: "intg/"},
	}}
	if _, err := s.SyncSpecs(ctx, []repos.Spec{spec}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	if _, err := db.Exec(`INSERT INTO files (repo, path, sha) VALUES ('acme-infra', 'prod/app.properties', 'x'), ('acme-infra', 'production/other.yaml', 'x')`); err != nil {
		t.Fatal(err)
	}

	// When
	empty, err := s.EmptyStages(ctx, "acme-infra")

	// Then
	if err != nil {
		t.Fatalf("EmptyStages() err = %v", err)
	}
	if len(empty) != 1 || empty[0] != "intg" {
		t.Errorf("EmptyStages = %v, want [intg]: prod has a file, and production/ is not prod/", empty)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM repo_stages WHERE repo = 'acme-infra'`).Scan(&n); err != nil || n != 2 {
		t.Errorf("repo_stages rows = %d (%v), want 2", n, err)
	}

	// A stage edit is a structure edit: re-syncing without intg drops it
	// and leaves last_sha alone.
	if _, err := db.Exec(`UPDATE repo_state SET last_sha = 'abc' WHERE name = 'acme-infra'`); err != nil {
		t.Fatal(err)
	}
	spec.Stages = spec.Stages[:1]
	if _, err := s.SyncSpecs(ctx, []repos.Spec{spec}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	var sha string
	if err := db.QueryRow(`SELECT last_sha FROM repo_state WHERE name = 'acme-infra'`).Scan(&sha); err != nil || sha != "abc" {
		t.Errorf("last_sha = %q (%v), want abc untouched", sha, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM repo_stages WHERE repo = 'acme-infra'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("repo_stages rows = %d (%v), want 1", n, err)
	}
}

// TestSyncSpecs_branchAcrossAResync: an omitted `branch:` is resolved from the
// remote once and recorded. A resync keeps it (it travels with every
// citation), a clone_url change drops it (the poller skips DefaultBranch while
// the column is set, so a stale `master` on a `main` remote never
// re-resolves), and a branch the YAML names always wins.
func TestSyncSpecs_branchAcrossAResync(t *testing.T) {
	cases := []struct {
		name                string
		url, branch         string
		resolved            string
		nextURL, nextBranch string
		want                string
	}{
		{"a resolved branch survives an unchanged list", "file:///x", "", "master", "file:///x", "", "master"},
		{"a clone_url change drops a resolved branch", "file:///old", "", "master", "file:///new", "", ""},
		{"a named branch survives a clone_url change", "file:///old", "release-2024.3", "", "file:///new", "release-2024.3", "release-2024.3"},
		{"a named branch beats a resolved one", "file:///x", "", "master", "file:///x", "release-2024.3", "release-2024.3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Given
			ctx := context.Background()
			s := NewStateStore(storetest.Open(t, 1536))
			if _, err := s.SyncSpecs(ctx, []repos.Spec{{Name: "peeq", CloneURL: tc.url, Branch: tc.branch, Enabled: true}}); err != nil {
				t.Fatalf("SyncSpecs: %v", err)
			}
			if tc.resolved != "" {
				if err := s.SetBranch(ctx, "peeq", tc.resolved); err != nil {
					t.Fatalf("SetBranch: %v", err)
				}
			}

			// When
			if _, err := s.SyncSpecs(ctx, []repos.Spec{{Name: "peeq", CloneURL: tc.nextURL, Branch: tc.nextBranch, Enabled: true}}); err != nil {
				t.Fatalf("SyncSpecs: %v", err)
			}

			// Then
			if got := stateOf(t, s, "peeq").Branch; got != tc.want {
				t.Errorf("branch = %q, want %q", got, tc.want)
			}
		})
	}
}

// The purge tests open their database at the write tests' embedding
// dimension, so they can put real chunks — and therefore real vec0 and fts5
// rows — into the tables they then expect to be empty.
func TestSyncSpecs_purgesARepoThatLeftTheList(t *testing.T) {
	// Given: two indexed repositories, one of which is about to be dropped from
	// repos.yaml.
	db := storetest.Open(t, writeDim)
	s := NewStateStore(db)
	w := NewWriter(db)
	ctx := context.Background()
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "peeq", CloneURL: "/tmp/peeq", Branch: "master", Enabled: true},
		{Name: "shop", CloneURL: "/tmp/shop", Branch: "master", Enabled: true},
	}); err != nil {
		t.Fatalf("first SyncSpecs() err = %v", err)
	}
	for _, repo := range []string{"peeq", "shop"} {
		if err := w.ReplaceFile(ctx, repo, "src/A.java", "sha", "java", 10,
			sampleChunks(), [][]float32{vec(1), vec(2)}, nil, nil); err != nil {
			t.Fatalf("ReplaceFile(%s) err = %v", repo, err)
		}
		seedStructure(t, db, repo)
	}
	if err := s.MarkIndexed(ctx, "peeq", "abc123", Counts{Files: 1, Chunks: 2}); err != nil {
		t.Fatalf("MarkIndexed() err = %v", err)
	}

	// When: the list no longer mentions peeq.
	synced, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "shop", CloneURL: "/tmp/shop", Branch: "master", Enabled: true},
	})
	if err != nil {
		t.Fatalf("second SyncSpecs() err = %v", err)
	}
	purged := synced.Purged
	if len(synced.Reset) != 0 {
		t.Errorf("reset = %v, want none — shop's clone_url did not change", synced.Reset)
	}

	// Then: it is reported as purged, so the caller can remove its checkout ...
	if len(purged) != 1 || purged[0].Name != "peeq" {
		t.Errorf("purged = %v, want [peeq]", purged)
	}
	if purged[0].Snapshot {
		t.Error("purged[0].Snapshot = true, want false — peeq is a clone, so its checkout goes too")
	}
	// ... its row is gone, not merely deactivated ...
	if n := countOf(t, db, `SELECT COUNT(*) FROM repo_state WHERE name = 'peeq'`); n != 0 {
		t.Errorf("repo_state rows for peeq = %d, want 0", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM files WHERE repo = 'peeq'`); n != 0 {
		t.Errorf("files for peeq = %d, want 0", n)
	}
	// ... and BOTH mirrors went with it. Counting chunks alone would pass on the
	// bug this ordering exists to prevent: the FK cascade reaches chunks and
	// nothing else, and an orphaned vector goes on being returned by the
	// semantic lane for code that is no longer indexed.
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks`); n != 2 {
		t.Errorf("chunks = %d, want the 2 belonging to shop", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_vec`); n != 2 {
		t.Errorf("chunks_vec = %d, want 2 — the purge left orphaned vectors behind", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM chunks_fts`); n != 2 {
		t.Errorf("chunks_fts = %d, want 2 — the purge left orphaned fts rows behind", n)
	}
	if n := countOf(t, db, `SELECT COUNT(*) FROM symbols`); n != 0 {
		t.Errorf("symbols = %d, want 0", n)
	}
	// ... and what its manifests declared: units has no FK to cascade from.
	assertStructure(t, db, "peeq", 0)
	assertStructure(t, db, "shop", 1)

	// And: the repository that stayed in the list is untouched.
	active, err := s.Active(ctx)
	if err != nil {
		t.Fatalf("Active() err = %v", err)
	}
	if len(active) != 1 || active[0].Name != "shop" {
		t.Errorf("Active() = %+v, want shop alone", active)
	}
}

func TestSyncSpecs_carriesTheProjectStructure(t *testing.T) {
	// Given: one product in two repositories, the UI declaring the edge. The
	// poller rebuilds its Spec from this table, so token_user and token_auth
	// have to survive the round trip or the forge refuses the fetch.
	ctx := context.Background()
	s := NewStateStore(storetest.Open(t, 1536))

	// When
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "shop-backend", CloneURL: "file:///b", Enabled: true, Project: "shop",
			Part: "backend", Description: "Storefront API and checkout.",
			Image:    "registry.example.invalid/acme/shop-backend",
			TokenEnv: "BACKEND_FORGE_TOKEN_BITBUCKET", TokenUser: "x-token-auth", TokenAuth: "bearer"},
		{Name: "shop-ui", CloneURL: "file:///u", Enabled: true, Project: "shop",
			Part: "ui", Description: "Storefront, React.", Uses: []string{"shop-backend"}},
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}

	// Then
	all, err := s.All(ctx)
	if err != nil {
		t.Fatalf("All() err = %v", err)
	}
	by := map[string]RepoState{}
	for _, r := range all {
		by[r.Name] = r
	}
	if got := by["shop-ui"]; got.Project != "shop" || got.Part != "ui" || got.Description != "Storefront, React." {
		t.Errorf("shop-ui = %+v, want project shop, part ui and its description", got)
	}
	if got := by["shop-ui"].Uses; len(got) != 1 || got[0] != "shop-backend" {
		t.Errorf("shop-ui.Uses = %v, want [shop-backend]", got)
	}
	if got := by["shop-backend"].Image; got != "registry.example.invalid/acme/shop-backend" {
		t.Errorf("shop-backend.Image = %q, want the declared image", got)
	}
	if got := by["shop-backend"].Uses; len(got) != 0 {
		t.Errorf("shop-backend.Uses = %v, want empty", got)
	}
	if got := by["shop-backend"]; got.TokenEnv != "BACKEND_FORGE_TOKEN_BITBUCKET" || got.TokenUser != "x-token-auth" || got.TokenAuth != "bearer" {
		t.Errorf("shop-backend token = %q/%q/%q, want the declared env, user and auth", got.TokenEnv, got.TokenUser, got.TokenAuth)
	}
}

func TestActive_dropsAnEdgeToADisabledSibling(t *testing.T) {
	// The edge is still declared, and All still reports it. Active is what the
	// page and the prompt are built from, and neither carries the disabled
	// repository, so an arrow to it would point at nothing.
	ctx := context.Background()
	s := NewStateStore(storetest.Open(t, 1536))
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "shop-backend", CloneURL: "file:///b", Enabled: false, Project: "shop", Part: "backend"},
		{Name: "shop-ui", CloneURL: "file:///u", Enabled: true, Project: "shop",
			Part: "ui", Uses: []string{"shop-backend"}},
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}

	// When
	active, err := s.Active(ctx)
	if err != nil {
		t.Fatalf("Active() err = %v", err)
	}

	// Then
	if len(active) != 1 || active[0].Name != "shop-ui" {
		t.Fatalf("Active() = %+v, want only shop-ui", active)
	}
	if got := active[0].Uses; len(got) != 0 {
		t.Errorf("shop-ui.Uses = %v, want empty while shop-backend is disabled", got)
	}
	all, err := s.All(ctx)
	if err != nil {
		t.Fatalf("All() err = %v", err)
	}
	for _, r := range all {
		if r.Name == "shop-ui" && (len(r.Uses) != 1 || r.Uses[0] != "shop-backend") {
			t.Errorf("All() shop-ui.Uses = %v, want the edge still declared", r.Uses)
		}
	}
}

func TestSyncSpecs_aStructureEditIsNotAReIndex(t *testing.T) {
	// Renaming a project, or writing a description, changes what the reader and
	// the model are told about a repository. It changes nothing about its code,
	// so it must not reset the SHA and send the next poll into a full re-index.
	// The reset trigger is clone_url, and only clone_url.
	ctx := context.Background()
	s := NewStateStore(storetest.Open(t, 1536))
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "peeq", CloneURL: "file:///x", Branch: "master", Enabled: true, Project: "peeq"},
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	if err := s.MarkIndexed(ctx, "peeq", "abc123", Counts{Files: 10, Chunks: 100}); err != nil {
		t.Fatalf("MarkIndexed() err = %v", err)
	}

	// When: the structure is edited, the remote is not.
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "peeq", CloneURL: "file:///x", Branch: "master", Enabled: true,
			Project: "search-suite", Part: "backend", Description: "Retrieval service."},
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}

	// Then
	all, _ := s.All(ctx)
	if len(all) != 1 {
		t.Fatalf("All() = %+v, want one entry", all)
	}
	if all[0].LastSHA != "abc123" {
		t.Errorf("LastSHA = %q, want abc123 kept — a structure edit is not a re-index", all[0].LastSHA)
	}
	if all[0].Branch != "master" {
		t.Errorf("Branch = %q, want master kept", all[0].Branch)
	}
	if all[0].Project != "search-suite" || all[0].Part != "backend" {
		t.Errorf("structure = %q/%q, want the edit to have landed", all[0].Project, all[0].Part)
	}
}

func TestSetCounts_touchesOnlyTheTotals(t *testing.T) {
	// Given: an indexed repository that later recorded an error. The startup
	// sweep refreshes the totals after removing excluded content, and it must
	// not pose as a poll: the SHA and the error both stay.
	ctx := context.Background()
	s := NewStateStore(storetest.Open(t, 1536))
	if _, err := s.SyncSpecs(ctx, []repos.Spec{{Name: "peeq", CloneURL: "file:///x", Branch: "master", Enabled: true}}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	if err := s.MarkIndexed(ctx, "peeq", "abc123", Counts{Files: 10, Chunks: 100}); err != nil {
		t.Fatalf("MarkIndexed() err = %v", err)
	}
	if err := s.MarkError(ctx, "peeq", "fetch failed"); err != nil {
		t.Fatalf("MarkError() err = %v", err)
	}

	// When
	if err := s.SetCounts(ctx, "peeq", Counts{Files: 10, Chunks: 80}); err != nil {
		t.Fatalf("SetCounts() err = %v", err)
	}

	// Then
	all, err := s.All(ctx)
	if err != nil {
		t.Fatalf("All() err = %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("All() = %+v, want one entry", all)
	}
	st := all[0]
	if st.Files != 10 || st.Chunks != 80 {
		t.Errorf("counts = %d/%d, want 10/80", st.Files, st.Chunks)
	}
	if st.LastSHA != "abc123" {
		t.Errorf("LastSHA = %q, want abc123 untouched", st.LastSHA)
	}
	if st.LastError != "fetch failed" {
		t.Errorf("LastError = %q, want the recorded error to stand", st.LastError)
	}
}

func TestMarkError_isVisibleAndClearedByASuccess(t *testing.T) {
	// Given
	db := storetest.Open(t, 1536)
	s := NewStateStore(db)
	ctx := context.Background()
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "peeq", CloneURL: "/tmp/peeq", Branch: "release-2024.3", Enabled: true},
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}

	// When: the configured branch vanished upstream.
	if err := s.MarkError(ctx, "peeq", `branch "release-2024.3" not found`); err != nil {
		t.Fatalf("MarkError() err = %v", err)
	}

	// Then: it is visible on the state, not swallowed.
	active, _ := s.Active(ctx)
	if len(active) != 1 || active[0].LastError == "" {
		t.Fatalf("LastError is empty, want the branch failure surfaced")
	}

	// And a later success clears it, so a stale error cannot alarm forever.
	if err := s.MarkIndexed(ctx, "peeq", "def456", Counts{Files: 1, Chunks: 2}); err != nil {
		t.Fatalf("MarkIndexed() err = %v", err)
	}
	active, _ = s.Active(ctx)
	if active[0].LastError != "" {
		t.Errorf("LastError = %q, want it cleared after a successful run", active[0].LastError)
	}

	// And so does a quiet poll with no new commit, or the error stays on the
	// Repos page until someone pushes.
	if err := s.MarkError(ctx, "peeq", "dial tcp: i/o timeout"); err != nil {
		t.Fatalf("MarkError() err = %v", err)
	}
	if err := s.MarkChecked(ctx, "peeq"); err != nil {
		t.Fatalf("MarkChecked() err = %v", err)
	}
	if got := stateOf(t, s, "peeq").LastError; got != "" {
		t.Errorf("LastError = %q after a quiet poll, want it cleared", got)
	}
}

func TestLastIndexedAt_movesOnlyWhenTheIndexIsWritten(t *testing.T) {
	// Given: a repository indexed once. A quiet poll and a failed poll both
	// move last_run_at, which the page used to read as "indexed": the column
	// that answers that question must sit still through both.
	db := storetest.Open(t, 1536)
	state := NewStateStore(db)
	ctx := context.Background()
	spec := repos.Spec{Name: "shop", CloneURL: "https://forge.invalid/a.git", Branch: "main", Enabled: true}
	if _, err := state.SyncSpecs(ctx, []repos.Spec{spec}); err != nil {
		t.Fatalf("SyncSpecs: %v", err)
	}
	before, _ := state.All(ctx)
	if !before[0].LastIndexedAt.IsZero() {
		t.Fatalf("LastIndexedAt = %v before any run, want zero", before[0].LastIndexedAt)
	}
	if err := state.MarkIndexed(ctx, "shop", "abc1234", Counts{Files: 3, Chunks: 9}); err != nil {
		t.Fatalf("MarkIndexed: %v", err)
	}
	indexed, _ := state.All(ctx)
	at := indexed[0].LastIndexedAt
	if at.IsZero() {
		t.Fatal("LastIndexedAt not set by MarkIndexed")
	}
	if _, err := db.Exec(`UPDATE repo_state SET last_indexed_at = ? WHERE name = 'shop'`, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}

	// When: a quiet poll, then a failed one.
	if err := state.MarkChecked(ctx, "shop"); err != nil {
		t.Fatalf("MarkChecked: %v", err)
	}
	if err := state.MarkError(ctx, "shop", "dial tcp: i/o timeout"); err != nil {
		t.Fatalf("MarkError: %v", err)
	}

	// Then
	after, _ := state.All(ctx)
	if got := after[0].LastIndexedAt.UTC().Format(time.RFC3339); got != "2026-01-01T00:00:00Z" {
		t.Errorf("LastIndexedAt = %s after a check and an error, want the index time untouched", got)
	}
	if after[0].LastRunAt.Before(at) {
		t.Errorf("LastRunAt = %v, want refreshed by the polls", after[0].LastRunAt)
	}
}

// TestPurge_reportsADatabaseFailureRatherThanPurgingHalfway: a purge that
// gives up silently midway leaves rows in one mirror and not the other, and
// rowid == chunks.id then resolves a surviving vector against whatever chunk
// is written next. It must come back as an error, so the next boot retries.
func TestPurge_reportsADatabaseFailureRatherThanPurgingHalfway(t *testing.T) {
	// Given: peeq indexed, and its vector mirror gone
	ctx := context.Background()
	db := storetest.Open(t, writeDim)
	s := NewStateStore(db)
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "peeq", CloneURL: "/tmp/peeq", Branch: "master", Enabled: true},
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	if err := NewWriter(db).ReplaceFile(ctx, "peeq", "src/A.java", "sha", "java", 10,
		sampleChunks(), [][]float32{vec(1), vec(2)}, nil, nil); err != nil {
		t.Fatalf("ReplaceFile() err = %v", err)
	}
	if _, err := db.Exec(`DROP TABLE chunks_vec`); err != nil {
		t.Fatalf("sabotage: %v", err)
	}

	// When / Then
	if err := s.ResetRepo(ctx, "peeq"); err == nil {
		t.Error("ResetRepo() err = nil, want the mirror failure surfaced")
	}
	if _, err := s.SyncSpecs(ctx, nil); err == nil {
		t.Error("SyncSpecs() err = nil, want the mirror failure surfaced")
	}
}

// seedStructure gives repo one row in each table its manifests fill.
func seedStructure(t *testing.T, db *sql.DB, repo string) {
	t.Helper()
	for _, q := range []string{
		`INSERT INTO units (repo, key, kind, name) VALUES (?, 'apps/web', 'nx-app', 'web')`,
		`INSERT INTO unit_deps (repo, from_key, to_key) VALUES (?, 'apps/web', 'libs/ui')`,
		`INSERT INTO repo_deps (repo, coordinate, direction) VALUES (?, 'example.com/lib', 'requires')`,
	} {
		if _, err := db.Exec(q, repo); err != nil {
			t.Fatalf("seed %s: %v", repo, err)
		}
	}
}

// assertStructure checks repo holds want rows in each of those tables.
func assertStructure(t *testing.T, db *sql.DB, repo string, want int) {
	t.Helper()
	for _, table := range []string{"units", "unit_deps", "repo_deps"} {
		if n := countOf(t, db, `SELECT COUNT(*) FROM `+table+` WHERE repo = ?`, repo); n != want {
			t.Errorf("%s rows for %s = %d, want %d", table, repo, n, want)
		}
	}
}

func TestSyncSpecs_cloneURLChangeResetsTheIndexWithoutACheckout(t *testing.T) {
	// Given: an indexed repository whose checkout the operator removed. With
	// no .git the poller's origin check has nothing to compare, so only the
	// list itself can tell that the entry now names another repository.
	db := storetest.Open(t, writeDim)
	s := NewStateStore(db)
	ctx := context.Background()
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "peeq", CloneURL: "file:///old", Branch: "master", Enabled: true},
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	if err := NewWriter(db).ReplaceFile(ctx, "peeq", "src/A.java", "sha", "java", 10,
		sampleChunks(), [][]float32{vec(1), vec(2)}, nil, nil); err != nil {
		t.Fatalf("ReplaceFile() err = %v", err)
	}
	seedStructure(t, db, "peeq")
	if err := s.MarkIndexed(ctx, "peeq", "abc123", Counts{Files: 1, Chunks: 2}); err != nil {
		t.Fatalf("MarkIndexed() err = %v", err)
	}

	// When: the entry is corrected to another remote under the same name.
	synced, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "peeq", CloneURL: "file:///new", Branch: "master", Enabled: true},
	})
	if err != nil {
		t.Fatalf("second SyncSpecs() err = %v", err)
	}

	// Then: the reset is reported, so the boot can say so ...
	if len(synced.Reset) != 1 || synced.Reset[0] != "peeq" || len(synced.Purged) != 0 {
		t.Errorf("synced = %+v, want peeq reset and nothing purged", synced)
	}

	// Then: nothing built from the old remote answers under the new name, and
	// the next poll indexes in full rather than diffing against a commit the
	// new repository does not have.
	st := stateOf(t, s, "peeq")
	if st.LastSHA != "" || st.Files != 0 || st.Chunks != 0 || !st.LastIndexedAt.IsZero() {
		t.Errorf("state = sha %q, %d files, %d chunks, indexed %v; want none",
			st.LastSHA, st.Files, st.Chunks, st.LastIndexedAt)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM files`,
		`SELECT COUNT(*) FROM chunks`,
		`SELECT COUNT(*) FROM chunks_vec`,
		`SELECT COUNT(*) FROM chunks_fts`,
	} {
		if n := countOf(t, db, q); n != 0 {
			t.Errorf("%s = %d, want 0", q, n)
		}
	}
	assertStructure(t, db, "peeq", 0)
}

func TestRequestReindex_isAGenerationClearedOnlyByTheRunThatReadIt(t *testing.T) {
	db := storetest.Open(t, 1536)
	s := NewStateStore(db)
	ctx := context.Background()
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "live", CloneURL: "https://example.invalid/live.git", Enabled: true},
		{Name: "parked", CloneURL: "https://example.invalid/parked.git", Enabled: false},
	}); err != nil {
		t.Fatalf("SyncSpecs: %v", err)
	}

	// A parked or unknown repository is refused: parked means not polled.
	for _, name := range []string{"parked", "nobody"} {
		if ok, err := s.RequestReindex(ctx, name); err != nil || ok {
			t.Errorf("RequestReindex(%s) = %v, %v; want false", name, ok, err)
		}
	}
	ok, err := s.RequestReindex(ctx, "live")
	if err != nil || !ok {
		t.Fatalf("RequestReindex(live) = %v, %v; want true", ok, err)
	}
	gen := func() int {
		all, err := s.All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range all {
			if st.Name == "live" {
				return st.ReindexRequested
			}
		}
		t.Fatal("live is gone")
		return 0
	}
	if gen() != 1 {
		t.Fatalf("generation = %d after one request, want 1", gen())
	}
	// A second request while the first is being served bumps it; the run
	// that read generation 1 clears nothing, and the request stays.
	if _, err := s.RequestReindex(ctx, "live"); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearReindex(ctx, "live", 1); err != nil {
		t.Fatal(err)
	}
	if gen() != 2 {
		t.Errorf("generation = %d after clearing a stale one, want 2 kept", gen())
	}
	if err := s.ClearReindex(ctx, "live", 2); err != nil {
		t.Fatal(err)
	}
	if gen() != 0 {
		t.Errorf("generation = %d after the run that read it, want 0", gen())
	}
	n, err := s.RequestReindexAll(ctx)
	if err != nil || n != 1 {
		t.Errorf("RequestReindexAll = %d, %v; want the one active repository", n, err)
	}
}
