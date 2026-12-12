package retrieve

import "testing"

// repoHits builds one lane's worth of hits, all from the same repository.
func repoHits(repo string, ids ...int64) []Hit {
	out := make([]Hit, len(ids))
	for i, id := range ids {
		out[i] = Hit{ChunkID: id, Repo: repo, Path: "p"}
	}
	return out
}

func reposOf(hits []Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Repo
	}
	return out
}

func TestFuseWeightedDecayed_liftsASecondRepositoryIntoTheCut(t *testing.T) {
	// Given: one repository owns the whole top of the list and the second
	// implementation sits just below the cut. This is the measured failure:
	// on the raw question only 7 of 16 ambiguous questions retrieved both of
	// their answers, so the router was asked to arbitrate between candidates
	// it could not see. (With the shipped expansion it is 12 of 16 — the shape
	// is the same, the size is smaller.)
	lanes := []Lane{
		{Name: "keyword:strict", Hits: append(repoHits("a", 1, 2, 3, 4), repoHits("b", 9)...), Weight: WeightKeywordStrict},
	}

	// When: three hits are wanted and the decay is on.
	got := FuseWeightedDecayed(lanes, 3, Decays{Repo: 0.5, Test: DefaultTestDecay, Doc: DefaultDocDecay})

	// Then: repository b is represented, and the strongest hit still leads.
	if got[0].ChunkID != 1 {
		t.Errorf("rank 0 is chunk %d, want 1 — diversity must not demote the best hit", got[0].ChunkID)
	}
	if rankOf(got, 9) >= len(got) {
		t.Errorf("repository b is absent from %v (repos %v) — the second implementation never reaches the router",
			ids(got), reposOf(got))
	}
}

func TestFuseWeightedDecayed_keepsEveryHitAndStaysDeterministic(t *testing.T) {
	// Given: a harsh decay, which all but zeroes every repeat from a
	// repository.
	lanes := []Lane{
		{Name: "keyword:strict", Hits: append(repoHits("a", 1, 2, 3), repoHits("b", 7, 8)...), Weight: WeightKeywordStrict},
	}

	// When: run twice, asking for more than there is.
	first := FuseWeightedDecayed(lanes, 99, Decays{Repo: 0.05, Test: DefaultTestDecay, Doc: DefaultDocDecay})
	second := FuseWeightedDecayed(lanes, 99, Decays{Repo: 0.05, Test: DefaultTestDecay, Doc: DefaultDocDecay})

	// Then: nothing is dropped — reordering is not filtering — and two runs
	// agree. A search that returns a different list for the same corpus reads
	// to the user as "ask twice, get two answers".
	if len(first) != 5 {
		t.Fatalf("got %d hits, want all 5: %v", len(first), ids(first))
	}
	for i := range first {
		if first[i].ChunkID != second[i].ChunkID {
			t.Fatalf("two runs disagree at rank %d: %v vs %v", i, ids(first), ids(second))
		}
	}
}

func TestFuseWeightedDecayed_outOfRangeDecayIsOff(t *testing.T) {
	// Given: settings nobody should pass. Zero is the one that matters: it is
	// the zero value of the field, so a Retriever assembled as a struct literal
	// must rank exactly as it shipped rather than at the harshest diversity
	// there is. A negative multiplier would be worse still — it sorts a
	// repository's later hits ABOVE its best one. The shipped value, 1.0, is
	// the off position: every measurement against it compares one change.
	lanes := []Lane{
		{Name: "semantic:0", Hits: append(repoHits("a", 1, 2, 3), repoHits("b", 4)...), Weight: WeightSemantic},
		{Name: "keyword:strict", Hits: repoHits("a", 2), Weight: WeightKeywordStrict},
	}
	plain := FuseWeightedDecayed(lanes, 4, shippedDecays)

	for _, decay := range []float64{0, -1, 2} {
		// When
		got := FuseWeightedDecayed(lanes, 4, Decays{Repo: decay, Test: DefaultTestDecay, Doc: DefaultDocDecay})

		// Then
		for i := range plain {
			if got[i].ChunkID != plain[i].ChunkID {
				t.Errorf("decay %v reordered rank %d: %v, want %v", decay, i, ids(got), ids(plain))
				break
			}
		}
	}
}
