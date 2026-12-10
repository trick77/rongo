package threads

import (
	"context"
	"fmt"

	"github.com/trick77/rongo/internal/sqlutil"
)

// SetFeedback records the reader's verdict, replacing any earlier one, and
// pins it to the thread's newest finished answer. expected goes with a thumbs
// down and is empty for a thumbs up; the table refuses any other pairing.
// Reports false for a thread that is not this reader's or holds no finished
// answer: there is nothing of theirs to judge, and the edge answers 404 to
// both.
func (s *Store) SetFeedback(ctx context.Context, subject string, threadID int64, verdict int, expected string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO thread_feedback (thread_id, verdict, expected, up_to_message_id, updated_at)
		SELECT t.id, ?, ?, MAX(m.id), datetime('now')
		  FROM threads t JOIN messages m ON m.thread_id = t.id
		 WHERE t.id = ? AND t.user_subject = ? AND m.answer != '' AND m.error = ''
		 GROUP BY t.id
		ON CONFLICT (thread_id) DO UPDATE SET
		   verdict = excluded.verdict,
		   expected = excluded.expected,
		   up_to_message_id = excluded.up_to_message_id,
		   updated_at = excluded.updated_at`,
		verdict, expected, threadID, subject)
	return sqlutil.Affected(res, err, "set feedback")
}

// ClearFeedback takes the verdict away. Reports false only for a thread that
// is not this reader's; clearing a verdict that was never given still matched.
func (s *Store) ClearFeedback(ctx context.Context, subject string, threadID int64) (bool, error) {
	owns, err := s.Owns(ctx, subject, threadID)
	if err != nil || !owns {
		return false, err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM thread_feedback WHERE thread_id = ?`, threadID); err != nil {
		return false, fmt.Errorf("clear feedback: %w", err)
	}
	return true, nil
}

// Feedback reads the reader's verdict on their own thread. found is false when
// none was given or the thread is not theirs.
func (s *Store) Feedback(ctx context.Context, subject string, threadID int64) (Feedback, bool, error) {
	var f Feedback
	var updated string
	found, err := sqlutil.ScanOne(s.db.QueryRowContext(ctx, `
		SELECT f.verdict, f.expected, f.up_to_message_id, f.updated_at
		  FROM thread_feedback f JOIN threads t ON t.id = f.thread_id
		 WHERE f.thread_id = ? AND t.user_subject = ?`, threadID, subject),
		&f.Verdict, &f.Expected, &f.UpToMessageID, &updated)
	if err != nil {
		return Feedback{}, false, fmt.Errorf("read feedback: %w", err)
	}
	if !found {
		return Feedback{}, false, nil
	}
	f.UpdatedAt = sqlutil.ParseStamp(updated)
	return f, true, nil
}
