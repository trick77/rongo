package logstore

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/trick77/rongo/internal/store/storetest"
)

// threadSeeded is an attached store over records whose thread attrs are the
// given values in order, ids 1..n; "" leaves the attr out.
func threadSeeded(t *testing.T, threads ...string) *Store {
	t.Helper()
	db := storetest.Open(t, 4)
	for i, th := range threads {
		attrs := `{"repo":"r"}`
		if th != "" {
			attrs = fmt.Sprintf(`{"repo":"r","thread":%q}`, th)
		}
		if _, err := db.Exec(`INSERT INTO log_records (at, level, msg, attrs) VALUES (?, 'INFO', ?, ?)`,
			format(fixed.Add(time.Duration(i)*time.Second)), fmt.Sprintf("m%d", i+1), attrs); err != nil {
			t.Fatal(err)
		}
	}
	s := newStore(Options{})
	s.Attach(context.Background(), db)
	t.Cleanup(s.Close)
	return s
}

// The thread filter is an exact match: thread 12 is not a prefix of 120.
func TestList_threadIsAnExactMatch(t *testing.T) {
	s := threadSeeded(t, "12", "120", "", "12")
	recs, more, err := s.List(context.Background(), Query{Thread: "12", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, r := range recs {
		got = append(got, r.ID)
	}
	if fmt.Sprint(got) != "[4 1]" || more {
		t.Errorf("ids %v more %v, want [4 1] false", got, more)
	}
	recs, _, _ = s.List(context.Background(), Query{Thread: "12", MinLevel: "WARN", Limit: 10})
	if len(recs) != 0 {
		t.Errorf("thread and level are ANDed; got %d records", len(recs))
	}
}
