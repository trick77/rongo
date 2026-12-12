package threads

import (
	"context"
	"testing"
)

func TestSavePastedTexts_survivesAReload(t *testing.T) {
	// A pasted block is drawn as a chip, not as prose: the record must say
	// which trailing part of the question was a paste, or a reload shows the
	// stack trace as the reader's own words.
	ctx := context.Background()
	s := NewStore(threadDB(t))
	th, _ := s.Create(ctx, "anna", "Why does this fail?")
	m, _ := s.AddQuestion(ctx, th.ID, "ba", "en", "Why does this fail?\n\npanic: boom\nmain.go:12", 0)

	want := []PastedText{{Text: "panic: boom\nmain.go:12", Lines: 2}}
	if err := s.SavePastedTexts(ctx, m.ID, want); err != nil {
		t.Fatalf("SavePastedTexts: %v", err)
	}

	list, err := s.Messages(ctx, "anna", th.ID)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if got := list[0].PastedTexts; len(got) != 1 || got[0] != want[0] {
		t.Errorf("PastedTexts = %+v, want %+v", got, want)
	}
	one, _, err := s.Message(ctx, "anna", m.ID)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}
	if got := one.PastedTexts; len(got) != 1 || got[0] != want[0] {
		t.Errorf("Message().PastedTexts = %+v, want %+v", got, want)
	}
}
