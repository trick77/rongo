package threads

import (
	"context"
	"testing"
)

// A thread is answered in one language: the one its first turn was asked in.
// A later turn asking for another one gets the thread's, so the record cannot
// hold two languages even when a stale tab sends the old composer value.
func TestAddQuestion_pinsTheLanguageToTheThreadsFirstTurn(t *testing.T) {
	ctx := context.Background()
	s := NewStore(threadDB(t))
	th, _ := s.Create(ctx, "anna", "How?")
	if _, err := s.AddQuestion(ctx, th.ID, "ba", "de", "How?", 0); err != nil {
		t.Fatalf("AddQuestion: %v", err)
	}

	second, err := s.AddQuestion(ctx, th.ID, "ba", "fr", "And then?", 0)
	if err != nil {
		t.Fatalf("AddQuestion: %v", err)
	}
	if second.Language != "de" {
		t.Errorf("returned language = %q, want de — the thread's language", second.Language)
	}

	msgs, err := s.Messages(ctx, "anna", th.ID)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(msgs) != 2 || msgs[1].Language != "de" {
		t.Errorf("stored languages = %+v, want both de", msgs)
	}
}
