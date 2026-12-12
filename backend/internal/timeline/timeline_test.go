package timeline

import (
	"context"
	"sync"
	"testing"
)

func TestRecorder_keepsTheStepsInTheOrderTheyWereAnnounced(t *testing.T) {
	r := New()
	r.Record("understanding")
	r.Record("searching")
	r.Record("writing")

	tr := r.Close()

	if len(tr.Steps) != 3 || tr.Steps[0].Step != "understanding" || tr.Steps[2].Step != "writing" {
		t.Fatalf("Steps = %+v, want the three in order", tr.Steps)
	}
	// The turn's own span: it began before the first step and closed after the
	// last, so neither end is a step's instant.
	if tr.StartedAt > tr.Steps[0].At || tr.EndedAt < tr.Steps[2].At {
		t.Errorf("span %d..%d does not contain the steps %+v", tr.StartedAt, tr.EndedAt, tr.Steps)
	}
}

func TestRecorder_aTurnThatAnnouncedNothingHasNoTimeline(t *testing.T) {
	// Two instants with nothing between them would put an empty frame under a
	// question.
	tr := New().Close()

	if tr.StartedAt != 0 || tr.EndedAt != 0 || len(tr.Steps) != 0 {
		t.Errorf("Trace = %+v, want the zero trace", tr)
	}
}

func TestRecorder_recordsFromSeveralGoroutinesAtOnce(t *testing.T) {
	// The pipeline announces from goroutines the handler does not own.
	r := New()
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.Record("searching")
		}()
	}
	wg.Wait()

	if got := len(r.Close().Steps); got != 50 {
		t.Errorf("Steps = %d, want 50", got)
	}
}

func TestRecord_returnsTheTimeItStamped(t *testing.T) {
	r := New()
	ctx := With(context.Background(), r)
	at := Record(ctx, "searching")
	steps := r.Close().Steps
	if len(steps) != 1 || steps[0].At != at || at == 0 {
		t.Errorf("Record returned %d, stored %+v; want the same non-zero time", at, steps)
	}
	if bare := Record(context.Background(), "searching"); bare == 0 {
		t.Error("Record without a recorder returned 0; want the server's time anyway")
	}
}
