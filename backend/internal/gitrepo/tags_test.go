package gitrepo

import (
	"context"
	"errors"
	"testing"

	"github.com/trick77/rongo/internal/gitrepo/gittest"
	"github.com/trick77/rongo/internal/repos"
)

// taggedFixture is a remote with two commits on main, a lightweight tag on
// the first, an annotated tag on the second, and a third commit on a side
// branch tagged too. Cloned through the client so the test reads tags the
// way production does: from the checkout, never from the source directory.
func taggedFixture(t *testing.T) (*Client, repos.Spec, map[string]string) {
	t.Helper()
	src := gittest.Fixture(t)
	gittest.Run(t, src, "tag", "1.0.0")
	gittest.Commit(t, src, "b.txt", []byte("second\n"), "second")
	gittest.Run(t, src, "tag", "-a", "v1.1.0", "-m", "release 1.1.0")
	gittest.Run(t, src, "checkout", "-qb", "hotfix", "1.0.0")
	gittest.Commit(t, src, "c.txt", []byte("hotfix\n"), "hotfix")
	gittest.Run(t, src, "tag", "1.0.1")
	gittest.Run(t, src, "checkout", "-q", "main")
	shas := map[string]string{}
	for _, tag := range []string{"1.0.0", "v1.1.0", "1.0.1"} {
		shas[tag] = gittest.Run(t, src, "rev-list", "-n", "1", tag)
	}
	c := newClient(t)
	spec := repos.Spec{Name: "fixture", CloneURL: src, Branch: "main", Enabled: true}
	if err := c.EnsureCloned(context.Background(), spec, ""); err != nil {
		t.Fatalf("EnsureCloned() err = %v", err)
	}
	return c, spec, shas
}

func TestResolveTag_readsLightweightAnnotatedAndVPrefixed(t *testing.T) {
	c, spec, shas := taggedFixture(t)
	ctx := context.Background()
	cases := map[string]string{
		"1.0.0":  shas["1.0.0"],  // lightweight, as written
		"v1.1.0": shas["v1.1.0"], // annotated: the commit, never the tag object
		"1.1.0":  shas["v1.1.0"], // the image tag without the v the repo writes
	}
	for tag, want := range cases {
		got, err := c.ResolveTag(ctx, spec, tag)
		if err != nil {
			t.Fatalf("ResolveTag(%q) err = %v", tag, err)
		}
		if got != want {
			t.Errorf("ResolveTag(%q) = %s, want %s", tag, got, want)
		}
	}
}

func TestResolveTag_aShaShapedTagIsTheCommitItself(t *testing.T) {
	c, spec, shas := taggedFixture(t)
	got, err := c.ResolveTag(context.Background(), spec, shas["1.0.0"][:7])
	if err != nil {
		t.Fatalf("ResolveTag(short sha) err = %v", err)
	}
	if got != shas["1.0.0"] {
		t.Errorf("ResolveTag(short sha) = %s, want %s", got, shas["1.0.0"])
	}
}

func TestFetch_bringsNewTagsAndDropsDeletedOnes(t *testing.T) {
	c, spec, _ := taggedFixture(t)
	ctx := context.Background()
	src := spec.CloneURL
	gittest.Run(t, src, "tag", "-d", "1.0.0")
	gittest.Run(t, src, "tag", "2.0.0")
	if err := c.Fetch(ctx, spec, ""); err != nil {
		t.Fatalf("Fetch() err = %v", err)
	}
	if _, err := c.ResolveTag(ctx, spec, "2.0.0"); err != nil {
		t.Errorf("a tag pushed after the clone did not arrive: %v", err)
	}
	if _, err := c.ResolveTag(ctx, spec, "1.0.0"); !errors.Is(err, ErrTagUnknown) {
		t.Errorf("a tag deleted upstream is still resolved: err = %v", err)
	}
}
