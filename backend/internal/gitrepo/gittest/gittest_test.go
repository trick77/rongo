package gittest

import (
	"testing"
)

func TestRun_turnsAutomaticMaintenanceOff(t *testing.T) {
	dir := Init(t)
	if got := Run(t, dir, "config", "gc.auto"); got != "0" {
		t.Errorf("gc.auto = %q, want 0", got)
	}
	if got := Run(t, dir, "config", "maintenance.auto"); got != "false" {
		t.Errorf("maintenance.auto = %q, want false", got)
	}
}

// recorder swallows Fatalf so a failing git command can be observed instead
// of ending the test.
type recorder struct {
	testing.TB
	msg string
}

func (r *recorder) Helper()                   {}
func (r *recorder) Fatalf(f string, _ ...any) { r.msg = f }
func (r *recorder) Fatal(_ ...any)            { r.msg = "fatal" }

func TestRun_failsTheTestOnAGitError(t *testing.T) {
	rec := &recorder{TB: t}
	Run(rec, Init(t), "no-such-subcommand")
	if rec.msg == "" {
		t.Error("Run() did not fail the test")
	}
	rec.msg = ""
	Commit(rec, t.TempDir(), "a.txt", nil, "x")
	if rec.msg == "" {
		t.Error("Commit() outside a repository did not fail the test")
	}
}
