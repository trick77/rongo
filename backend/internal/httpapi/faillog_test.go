package httpapi

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestTurnStopped_saysHowTheTurnEnded: a deleted thread is no failure, a
// cancel names its cause, and the thread is on every line.
func TestTurnStopped_saysHowTheTurnEnded(t *testing.T) {
	cancelled := func(cause error) context.Context {
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(cause)
		return ctx
	}
	for name, tc := range map[string]struct {
		ctx  context.Context
		want []string
	}{
		"deleted": {cancelled(errThreadDeleted),
			[]string{"level=INFO", `msg="turn stopped, thread deleted"`, "thread=7", "step=searching"}},
		"cancelled": {cancelled(errors.New("reader went away")),
			[]string{"level=WARN", `msg="turn cancelled"`, "thread=7", `cause="reader went away"`, "err=boom", "step=searching"}},
		"failed": {context.Background(),
			[]string{"level=ERROR", `msg="turn failed"`, "thread=7", "err=boom", "step=searching"}},
	} {
		t.Run(name, func(t *testing.T) {
			log := captureLog(t)
			turnStopped(tc.ctx, "turn failed", 7, errors.New("boom"), "step", "searching")
			for _, want := range tc.want {
				if !strings.Contains(log.String(), want) {
					t.Errorf("log = %q, want %q", log.String(), want)
				}
			}
		})
	}
}

// Both swallow the database's error, so the line is all an operator gets.
func TestBrokenDatabase_theLogSaysWhatTheReaderIsNotTold(t *testing.T) {
	srv := brokenShares(t)
	log := captureLog(t)

	if _, _, err := srv.shareTitle(context.Background(), "AAAAAAAAAAAAAAAAAAAAAA"); err == nil {
		t.Error("shareTitle() err = nil on a closed database")
	}
	srv.dropThread(context.Background(), "alice", 7)

	for _, want := range []string{`msg="read shared title failed" err=`, `msg="drop empty thread failed" thread=7 err=`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log = %q, want %q", log.String(), want)
		}
	}
}
