package logstore

import "time"

// Record is one stored server log record, redacted. Attrs holds the record's
// attrs flattened, groups as a.b.
//
// Table: log_records
type Record struct {
	ID    int64
	At    time.Time
	Level string
	Msg   string
	Attrs map[string]string
}
