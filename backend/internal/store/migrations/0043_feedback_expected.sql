-- A thumbs down now says what the answer should have done instead, in the
-- reader's words: a closed reason named what was off but not what would have
-- been right, and that is the half worth reading later. expected is set with
-- every thumbs down and empty for a thumbs up; the table CHECK holds both.
--
-- Rebuilt rather than altered because SQLite cannot drop the reason column's
-- CHECK in place. Earlier thumbs-down rows carried no such text, so they are
-- dropped rather than kept as verdicts nobody can read a lesson from; thumbs
-- up carry over unchanged.
CREATE TABLE thread_feedback_new (
    thread_id        INTEGER PRIMARY KEY REFERENCES threads(id) ON DELETE CASCADE,
    verdict          INTEGER NOT NULL CHECK (verdict IN (-1, 1)),
    expected         TEXT NOT NULL DEFAULT '',
    up_to_message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    updated_at       TEXT NOT NULL DEFAULT (datetime('now')),
    CHECK ((verdict = -1) = (expected != ''))
);
INSERT INTO thread_feedback_new (thread_id, verdict, expected, up_to_message_id, updated_at)
    SELECT thread_id, verdict, '', up_to_message_id, updated_at FROM thread_feedback WHERE verdict = 1;
DROP TABLE thread_feedback;
ALTER TABLE thread_feedback_new RENAME TO thread_feedback;
