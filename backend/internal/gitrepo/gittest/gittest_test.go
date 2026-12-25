package gittest

import "testing"

func TestRun_turnsAutomaticMaintenanceOff(t *testing.T) {
	dir := Init(t)
	if got := Run(t, dir, "config", "gc.auto"); got != "0" {
		t.Errorf("gc.auto = %q, want 0", got)
	}
	if got := Run(t, dir, "config", "maintenance.auto"); got != "false" {
		t.Errorf("maintenance.auto = %q, want false", got)
	}
}
