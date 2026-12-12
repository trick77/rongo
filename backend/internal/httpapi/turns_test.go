package httpapi

import (
	"context"
	"errors"
	"testing"
)

func TestTurns_cancelStopsEveryTurnOnTheThread(t *testing.T) {
	// Given two tabs answering into one thread, and one into another
	testee := newTurns()
	ctxA, cancelA := context.WithCancelCause(context.Background())
	defer cancelA(nil)
	ctxB, cancelB := context.WithCancelCause(context.Background())
	defer cancelB(nil)
	ctxOther, cancelOther := context.WithCancelCause(context.Background())
	defer cancelOther(nil)
	testee.add(1, cancelA)
	testee.add(1, cancelB)
	testee.add(2, cancelOther)

	// When
	testee.cancel(1)

	// Then
	for name, ctx := range map[string]context.Context{"first tab": ctxA, "second tab": ctxB} {
		if ctx.Err() == nil {
			t.Errorf("%s is still running", name)
		}
		if !errors.Is(context.Cause(ctx), errThreadDeleted) {
			t.Errorf("%s cause = %v, want errThreadDeleted", name, context.Cause(ctx))
		}
	}
	if ctxOther.Err() != nil {
		t.Error("the other thread's turn was cancelled too")
	}
}

func TestTurns_aFinishedTurnIsNotHeld(t *testing.T) {
	// Given a turn that has already ended
	testee := newTurns()
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	remove := testee.add(1, cancel)
	remove()

	// When the thread is deleted afterwards
	testee.cancel(1)

	// Then nothing is left holding it: the registry is empty, so a long-lived
	// process does not accumulate one entry per thread it has ever answered.
	if ctx.Err() != nil {
		t.Error("a removed turn was cancelled")
	}
	testee.mu.Lock()
	defer testee.mu.Unlock()
	if len(testee.live) != 0 {
		t.Errorf("live = %v, want it empty", testee.live)
	}
}
