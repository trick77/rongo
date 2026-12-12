package edges

import (
	"context"
	"testing"
)

func TestParkedRepositoriesDoNotConsumeTheSpreadCeiling(t *testing.T) {
	// Given: a token in two live repositories and two parked ones. Counting the
	// parked pair would push it over the ceiling and cost the live pair the
	// edge they should have — a parked repository must influence nothing, and
	// is never a hop target itself.
	db := edgeDB(t, "live-a", "live-b", "parked-a", "parked-b")
	if _, err := db.Exec(`UPDATE repo_state SET enabled = 0 WHERE name LIKE 'parked-%'`); err != nil {
		t.Fatalf("park: %v", err)
	}
	for _, r := range []string{"live-a", "live-b", "parked-a", "parked-b"} {
		seedFileWithTokens(t, db, r, "X.java", "x", nil,
			[]Token{{Kind: KindRoute, Value: "/shared", Line: 1}})
	}

	// When
	got, err := Neighbours(context.Background(), db, "live-a", "X.java")
	if err != nil {
		t.Fatalf("Neighbours: %v", err)
	}

	// Then: the live sibling, and only it.
	if len(got) != 1 || got[0].Repo != "live-b" {
		t.Fatalf("expected only live-b, got %+v", got)
	}
}

func TestInRepoHopMatchesWholeIdentifiersOnly(t *testing.T) {
	// Given: a start file mentioning ItemsController, and a sibling defining
	// the shorter name Item. A substring rule linked the two; ask's rule does
	// not, and this walk claims to be ask's rule.
	db := edgeDB(t, "shop", "other")
	seedFileWithTokens(t, db, "shop", "Start.java",
		"class Start { ItemsController controller; }", []string{"Start"},
		[]Token{{Kind: KindRoute, Value: "/start", Line: 1}})
	seedFileWithTokens(t, db, "shop", "Item.java", "class Item { }", []string{"Item"}, nil)
	seedFileWithTokens(t, db, "other", "Far.java", "far", nil,
		[]Token{{Kind: KindRoute, Value: "/start", Line: 1}})

	// When
	got, err := Reach(context.Background(), db, "shop", "Start.java")
	if err != nil {
		t.Fatalf("Reach: %v", err)
	}

	// Then
	if s := stepOf(got, "shop", "Item.java"); s != "" {
		t.Errorf("Item.java was reached as %q on a substring match", s)
	}
}
