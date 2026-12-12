package indexer

import (
	"context"
	"testing"

	"github.com/trick77/rongo/internal/repos"
	"github.com/trick77/rongo/internal/store/storetest"
)

// TestSyncSpecs_snapshotRoundTripsAsAnEmptyCloneURL: no column and no migration.
// The empty clone_url IS the fact, and RepoState.Snapshot reads it back.
func TestSyncSpecs_snapshotRoundTripsAsAnEmptyCloneURL(t *testing.T) {
	// Given
	db := storetest.Open(t, writeDim)
	s := NewStateStore(db)
	ctx := context.Background()

	// When
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "acme-core", Snapshot: true, Enabled: true, Project: "acme-core"},
		{Name: "shop", CloneURL: "/tmp/shop", Branch: "master", Enabled: true, Project: "shop"},
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}

	// Then
	all, err := s.All(ctx)
	if err != nil {
		t.Fatalf("All() err = %v", err)
	}
	got := map[string]bool{}
	for _, st := range all {
		got[st.Name] = st.Snapshot()
	}
	if !got["acme-core"] {
		t.Error("acme-core Snapshot() = false, want true")
	}
	if got["shop"] {
		t.Error("shop Snapshot() = true, want false")
	}
}

// TestSyncSpecs_reportsWhetherAPurgedRepoWasASnapshot: the caller removes a
// clone's checkout but must NOT remove a snapshot's — the operator extracted
// that tree by hand, and rongo deleting it would destroy something it never
// created.
func TestSyncSpecs_reportsWhetherAPurgedRepoWasASnapshot(t *testing.T) {
	// Given
	db := storetest.Open(t, writeDim)
	s := NewStateStore(db)
	ctx := context.Background()
	if _, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "acme-core", Snapshot: true, Enabled: true, Project: "acme-core"},
		{Name: "shop", CloneURL: "/tmp/shop", Enabled: true, Project: "shop"},
		{Name: "keeper", CloneURL: "/tmp/keeper", Enabled: true, Project: "keeper"},
	}); err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}

	// When: both leave the list
	synced, err := s.SyncSpecs(ctx, []repos.Spec{
		{Name: "keeper", CloneURL: "/tmp/keeper", Enabled: true, Project: "keeper"},
	})

	// Then
	if err != nil {
		t.Fatalf("SyncSpecs() err = %v", err)
	}
	purged := synced.Purged
	if len(purged) != 2 {
		t.Fatalf("purged = %v, want two entries", purged)
	}
	snapshot := map[string]bool{}
	for _, p := range purged {
		snapshot[p.Name] = p.Snapshot
	}
	if !snapshot["acme-core"] {
		t.Error("acme-core purged as Snapshot = false, want true — its directory must be spared")
	}
	if snapshot["shop"] {
		t.Error("shop purged as Snapshot = true, want false — its checkout is rongo's to remove")
	}
}
