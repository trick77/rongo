package indexer

import (
	"testing"
	"time"
)

// attrMap turns the flat key/value slice slog takes into something a test can
// assert on without counting positions.
func attrMap(t *testing.T, attrs []any) map[string]any {
	t.Helper()
	if len(attrs)%2 != 0 {
		t.Fatalf("attrs has odd length %d: %v", len(attrs), attrs)
	}
	out := map[string]any{}
	for i := 0; i < len(attrs); i += 2 {
		key, ok := attrs[i].(string)
		if !ok {
			t.Fatalf("attrs[%d] = %v, want a string key", i, attrs[i])
		}
		out[key] = attrs[i+1]
	}
	return out
}

// TestInventoryAttrs_describesAnIndexedRemote: the line a healthy repository
// draws on boot. Every field here answers a question a support conversation
// opens with.
func TestInventoryAttrs_describesAnIndexedRemote(t *testing.T) {
	// Given
	st := RepoState{
		Name: "peeq", Project: "peeq", Part: "backend",
		CloneURL: "https://github.com/trick77/peeq.git", Branch: "master",
		Enabled: true, LastSHA: "611255ac0ffee1122334455", Files: 412, Chunks: 3120,
		LastRunAt: time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC),
		// `uses` is read once at boot: this line is the only way to check an
		// edited edge took effect, short of the Projects page's arrow.
		Uses: []string{"peeq-ui"},
	}

	// When
	got := attrMap(t, InventoryAttrs(st))

	// Then
	for key, want := range map[string]any{
		"repo": "peeq", "project": "peeq", "part": "backend",
		"source": "https://github.com/trick77/peeq.git", "branch": "master",
		"enabled": true, "indexed_sha": "611255a", "files": 412, "chunks": 3120,
		"last_run_at": "2026-09-09T12:00:00Z", "uses": "peeq-ui",
	} {
		if got[key] != want {
			t.Errorf("%s = %v, want %v", key, got[key], want)
		}
	}
	if _, ok := got["last_error"]; ok {
		t.Errorf("last_error = %v, want it left out when there is none", got["last_error"])
	}
}

// TestInventoryAttrs_saysNeverIndexedOutLoud: the single most common cause of
// "rongo cannot find anything in X". It must not look like a repository that
// indexed zero files.
func TestInventoryAttrs_saysNeverIndexedOutLoud(t *testing.T) {
	// Given
	st := RepoState{Name: "shop", Project: "shop", CloneURL: "file:///x", Enabled: true}

	// When
	got := attrMap(t, InventoryAttrs(st))

	// Then
	if got["never_indexed"] != true {
		t.Errorf("never_indexed = %v, want true stated explicitly", got["never_indexed"])
	}
	for _, key := range []string{"indexed_sha", "files", "chunks", "branch", "part", "last_run_at"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s = %v, want it left out when there is no value", key, got[key])
		}
	}
}

// TestSummarise_countsTheCorpusTheWayAnOperatorReadsIt.
func TestSummarise_countsTheCorpusTheWayAnOperatorReadsIt(t *testing.T) {
	// Given
	states := []RepoState{
		{Name: "shop-ui", Project: "shop", CloneURL: "file:///a", Enabled: true, LastSHA: "aaa"},
		{Name: "shop-events", Project: "shop", CloneURL: "file:///b", Enabled: false},
		{Name: "acme-core", Project: "acme", Enabled: true, LastSHA: "bbb"},
		{Name: "peeq", Project: "peeq", CloneURL: "file:///c", Enabled: true,
			LastError: "boom"},
	}

	// When
	got := Summarise(states)

	// Then
	want := Inventory{Projects: 3, Repos: 4, Enabled: 3, Parked: 1, Snapshots: 1,
		Indexed: 2, Failing: 1}
	if got != want {
		t.Errorf("Summarise() = %+v, want %+v", got, want)
	}
}

// TestInventoryAttrs_quietWhenThereIsNothingToReport: parked, snapshots and
// failing are omitted at zero, so an ordinary corpus does not carry three zeros
// on every boot and a non-zero one is worth noticing.
func TestInventoryAttrs_quietWhenThereIsNothingToReport(t *testing.T) {
	// Given
	inv := Inventory{Projects: 1, Repos: 1, Enabled: 1, Indexed: 1}

	// When
	got := attrMap(t, inv.Attrs())

	// Then
	for _, key := range []string{"parked", "snapshots", "failing"} {
		if _, ok := got[key]; ok {
			t.Errorf("%s = %v, want it left out at zero", key, got[key])
		}
	}
	if got["projects"] != 1 || got["repositories"] != 1 || got["enabled_repositories"] != 1 {
		t.Errorf("Attrs() = %v, want the four always-present counts", got)
	}
}
