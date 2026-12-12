package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/trick77/rongo/internal/gitrepo/gittest"
	"github.com/trick77/rongo/internal/repos"
)

func TestRemoteBranches_listsEveryFetchedBranchButTheHEADAlias(t *testing.T) {
	// Given: a remote with month branches; the clone's origin/HEAD is the
	// symbolic ref to main, which names no branch of its own.
	src := gittest.Fixture(t)
	gittest.Run(t, src, "branch", "rel/2026-10.1")
	c := newClient(t)
	spec := repos.Spec{Name: "letters", CloneURL: src, Enabled: true}
	ctx := context.Background()
	if err := c.EnsureCloned(ctx, spec, ""); err != nil {
		t.Fatalf("EnsureCloned() err = %v", err)
	}
	gittest.Run(t, src, "branch", "rel/2026-11.1")
	if err := c.Fetch(ctx, spec, ""); err != nil {
		t.Fatalf("Fetch() err = %v", err)
	}

	// When
	got, err := c.RemoteBranches(ctx, spec)

	// Then
	if err != nil {
		t.Fatalf("RemoteBranches() err = %v", err)
	}
	want := []string{"main", "rel/2026-10.1", "rel/2026-11.1"}
	if !slices.Equal(got, want) {
		t.Errorf("RemoteBranches() = %v, want %v", got, want)
	}
}

func TestRemoteBranches_reportsAMissingCheckout(t *testing.T) {
	c := newClient(t)
	spec := repos.Spec{Name: "letters", CloneURL: "/nowhere", Enabled: true}
	if err := os.MkdirAll(filepath.Join(c.root, "letters"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoteBranches(context.Background(), spec); err == nil {
		t.Error("RemoteBranches() err = nil, want a checkout that is not one reported")
	}
}
