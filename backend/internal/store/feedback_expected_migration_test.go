package store

import (
	"testing"
)

const feedbackExpectedMigration = "0043_feedback_expected.sql"

func TestFeedbackExpectedMigration_keepsThumbsUpAndDropsEveryThumbsDown(t *testing.T) {
	// Given a database as it stood before the migration: three threads with
	// a finished answer each, rated up, down with a reason, down without one
	db := openTemp(t)
	if err := migrateBefore(db, 4, feedbackExpectedMigration); err != nil {
		t.Fatalf("migrate up to %s: %v", feedbackExpectedMigration, err)
	}
	for _, q := range []string{
		`INSERT INTO users (subject, email, is_admin) VALUES ('anna', '', 0)`,
		`INSERT INTO threads (id, user_subject, title) VALUES (1, 'anna', 'Up'), (2, 'anna', 'Down'), (3, 'anna', 'Down bare')`,
		`INSERT INTO messages (id, thread_id, ordinal, audience, question, answer)
		 VALUES (1, 1, 0, 'ba', 'How?', 'So.'), (2, 2, 0, 'ba', 'How?', 'So.'), (3, 3, 0, 'ba', 'How?', 'So.')`,
		`INSERT INTO thread_feedback (thread_id, verdict, reason, up_to_message_id)
		 VALUES (1, 1, '', 1), (2, -1, 'wrong', 2), (3, -1, '', 3)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("seed: %v\n%s", err, q)
		}
	}

	// When
	if err := Migrate(db, 4); err != nil {
		t.Fatalf("Migrate() err = %v", err)
	}

	// Then only the thumbs up is left, with no text
	if n := count(t, db, `SELECT count(*) FROM thread_feedback`); n != 1 {
		t.Errorf("feedback rows = %d, want 1", n)
	}
	var verdict, upTo int
	var expected string
	if err := db.QueryRow(`SELECT verdict, expected, up_to_message_id FROM thread_feedback WHERE thread_id = 1`).
		Scan(&verdict, &expected, &upTo); err != nil {
		t.Fatalf("read thumbs up: %v", err)
	}
	if verdict != 1 || expected != "" || upTo != 1 {
		t.Errorf("thumbs up = %d %q %d, want 1 \"\" 1", verdict, expected, upTo)
	}
	// And the closed reasons are gone with their column.
	cols := columnsOf(t, db, "thread_feedback")
	if cols["reason"] || !cols["expected"] {
		t.Errorf("thread_feedback columns = %v, want expected and no reason", cols)
	}
	// And a thumbs down stands only with what was expected.
	if _, err := db.Exec(`INSERT INTO thread_feedback (thread_id, verdict, expected, up_to_message_id) VALUES (2, -1, '', 2)`); err == nil {
		t.Error("a thumbs down with no text was accepted")
	}
	if _, err := db.Exec(`INSERT INTO thread_feedback (thread_id, verdict, expected, up_to_message_id) VALUES (2, -1, 'Name the handler.', 2)`); err != nil {
		t.Errorf("a thumbs down with text was refused: %v", err)
	}
	// And a thumbs up carries none.
	if _, err := db.Exec(`INSERT INTO thread_feedback (thread_id, verdict, expected, up_to_message_id) VALUES (3, 1, 'x', 3)`); err == nil {
		t.Error("a thumbs up with text was accepted")
	}
	// Still taken with its thread.
	if _, err := db.Exec(`DELETE FROM threads WHERE id = 1`); err != nil {
		t.Fatalf("delete thread: %v", err)
	}
	if n := count(t, db, `SELECT count(*) FROM thread_feedback WHERE thread_id = 1`); n != 0 {
		t.Errorf("feedback left after its thread was deleted = %d", n)
	}
}
