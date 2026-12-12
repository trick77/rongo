package threads

import (
	"context"
	"testing"

	"github.com/trick77/rongo/internal/timeline"
)

func TestSaveSteps_survivesAReload(t *testing.T) {
	// The timeline is part of the record the reader watched. Without it a
	// thread reopened a minute later says less about the turn than the turn
	// itself did while it ran.
	ctx := context.Background()
	s := NewStore(threadDB(t))
	th, _ := s.Create(ctx, "anna", "How does shipping work?")
	m, _ := s.AddQuestion(ctx, th.ID, "ba", "en", "How does shipping work?", 0)

	want := timeline.Trace{
		StartedAt: 1_700_000_000_000,
		EndedAt:   1_700_000_003_400,
		Steps: []timeline.Step{
			{Step: "understanding", At: 1_700_000_000_100},
			{Step: "writing", At: 1_700_000_001_900},
		},
	}
	if err := s.SaveSteps(ctx, m.ID, want); err != nil {
		t.Fatalf("SaveSteps: %v", err)
	}

	list, err := s.Messages(ctx, "anna", th.ID)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	got := list[0].Steps
	if got == nil {
		t.Fatalf("Steps = nil, want the stored timeline")
	}
	// The turn's own span, not the gap between its first and last step: the
	// turn began before it announced anything and closed after the last step.
	if got.StartedAt != want.StartedAt || got.EndedAt != want.EndedAt {
		t.Errorf("span = %d..%d, want %d..%d", got.StartedAt, got.EndedAt, want.StartedAt, want.EndedAt)
	}
	if len(got.Steps) != 2 || got.Steps[0].Step != "understanding" || got.Steps[1].At != 1_700_000_001_900 {
		t.Errorf("Steps = %+v, want the two announced steps in order", got.Steps)
	}
}
