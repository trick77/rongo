package retrieve

import (
	"context"
	"strings"
	"testing"

	"github.com/trick77/rongo/internal/store/storetest"
)

func TestNew_shipsTheCodeRungOn(t *testing.T) {
	// The product has the rung; the zero value is off, the way TestDecay and
	// DocDecay read theirs, so the harness's baseline arm is a struct field
	// left alone rather than a second constructor.
	if got := New(storetest.Open(t, dim), fixedEmbedder{vec: queryVec}).CodeWeight; got != WeightKeywordCode {
		t.Errorf("New().CodeWeight = %v, want %v", got, WeightKeywordCode)
	}
	if got := (&Retriever{}).CodeWeight; got != 0 {
		t.Errorf("struct-literal CodeWeight = %v, want the rung off", got)
	}
}

func TestSearch_theCodeTextsFloorCarriesItsOwnWeight(t *testing.T) {
	// Given: a chunk the OR floor of the code-terms text reaches. That rung is
	// "one of these words appears here", and the claim is stronger when the
	// words are guessed identifiers than when they are the question's prose.
	db := storetest.Open(t, dim)
	addRepo(t, db, "shop", "master")
	addChunk(t, db, "shop", "src/Promo.java", "send", "promoMailer dispatch of the nightly batch", nearVec)

	code := "promoMailer dispatchRetry"
	q := Query{Texts: []string{"how is the teaser mail sent", code}, Code: code, K: 5}

	// When: off, the floor is the prose floor ...
	r := New(db, fixedEmbedder{vec: queryVec})
	r.CodeWeight = 0
	hits, err := r.Search(context.Background(), q)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("no hits at all; the fixture does not exercise the rung")
	}
	if lanes := strings.Join(hits[0].Lanes, ","); strings.Contains(lanes, "keyword:code") {
		t.Errorf("lanes = %s, want no code rung while CodeWeight is off", lanes)
	}

	// ... and on, the same rung over the same text becomes its own lane.
	r.CodeWeight = WeightKeywordCode
	hits, err = r.Search(context.Background(), q)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("no hits with the code rung on")
	}
	if lanes := strings.Join(hits[0].Lanes, ","); !strings.Contains(lanes, "keyword:code") {
		t.Errorf("lanes = %s, want the code text's floor labelled as its own rung", lanes)
	}
}
