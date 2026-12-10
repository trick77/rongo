-- The server's own log, from info up, redacted: what GET /api/logs pages
-- through. Bounded by age and row count by the writer, never by a migration.
-- at is UTC with nanoseconds at a fixed width, so the age prune compares text.
-- AUTOINCREMENT: a reader following with after=<id> would wait forever on a
-- table the prune emptied and that handed out ids from 1 again.
CREATE TABLE log_records (
    id    INTEGER PRIMARY KEY AUTOINCREMENT,
    at    TEXT NOT NULL,
    level TEXT NOT NULL CHECK (level IN ('INFO', 'WARN', 'ERROR')),
    msg   TEXT NOT NULL,
    attrs TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX idx_log_records_at ON log_records (at);
