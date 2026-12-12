package retrieve

import "testing"

func TestFuseWeightedDecayed_dropsADocOutOfTheCut(t *testing.T) {
	// Given: two documents rank above the code that implements what they
	// describe — the ordinary shape of a natural-language question, which
	// matches prose before it matches identifiers.
	lanes := []Lane{
		{Name: "keyword:strict", Hits: pathHits("rongo",
			"AGENTS.md",
			"README.md",
			"internal/llm/client.go",
		), Weight: WeightKeywordStrict},
	}

	// When: two hits are wanted and the doc decay is on.
	got := FuseWeightedDecayed(lanes, 2, Decays{Repo: DefaultRepoDecay, Doc: 0.35})

	// Then: the code that ranked below both documents is in the cut.
	if len(got) != 2 {
		t.Fatalf("got %d hits, want 2", len(got))
	}
	var code int
	for _, h := range got {
		if !IsDocPath(h.Path) {
			code++
		}
	}
	if code != 1 {
		t.Fatalf("got %d code hits in the cut, want 1: %+v", code, got)
	}
}

func TestFuseWeightedDecayed_testAndDocTakeTheHarsherFactorOnce(t *testing.T) {
	// Given: a path that is both a document and test material.
	const both = "docs/testdata/notes.md"
	if !IsDocPath(both) || !IsTestPath(both) {
		t.Fatalf("%q must be both a doc and a test for this case to mean anything", both)
	}
	lanes := []Lane{
		{Name: "keyword:strict", Hits: pathHits("rongo", both), Weight: WeightKeywordStrict},
	}

	// When: both decays are on, at different strengths.
	got := FuseWeightedDecayed(lanes, 1, Decays{Repo: DefaultRepoDecay, Test: 0.5, Doc: 0.25})
	plain := FuseWeightedDecayed(lanes, 1, Decays{Repo: DefaultRepoDecay})

	// Then: the harsher one is applied once, never the product of the two.
	if len(got) != 1 || len(plain) != 1 {
		t.Fatalf("got %d and %d hits, want 1 each", len(got), len(plain))
	}
	want := plain[0].Score * 0.25
	if got[0].Score != want {
		t.Fatalf("score = %v, want %v (the harsher factor once, not %v)", got[0].Score, want, plain[0].Score*0.5*0.25)
	}
}
