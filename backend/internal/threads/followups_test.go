package threads

import (
	"context"
	"testing"
)

func TestSaveFollowups_unreadableJSONCostsThePillsNotTheMessage(t *testing.T) {
	// A row whose provenance cannot be read is still a message, the same rule
	// scanScope follows.
	ctx := context.Background()
	db := threadDB(t)
	s := NewStore(db)
	th, _ := s.Create(ctx, "anna", "How?")
	m, _ := s.AddQuestion(ctx, th.ID, "ba", "en", "How?", 0)
	if _, err := db.ExecContext(ctx, `UPDATE messages SET followups = ? WHERE id = ?`, "{not json", m.ID); err != nil {
		t.Fatalf("seed: %v", err)
	}

	list, err := s.Messages(ctx, "anna", th.ID)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(list) != 1 || len(list[0].Followups) != 0 {
		t.Errorf("Followups = %q, want none and the message intact", list[0].Followups)
	}
}
