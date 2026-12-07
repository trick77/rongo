package sched

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/ship/kit/waittest"
)

func TestJittered_staysWithinTwentyPercent(t *testing.T) {
	// Given: the point of the jitter is to stop every repository hitting its
	// forge in the same second, without drifting so far that a 30-minute poll
	// becomes an hour.
	base := 30 * time.Minute

	for i := 0; i < 200; i++ {
		got := Jittered(base)

		if got < time.Duration(float64(base)*0.8) || got > time.Duration(float64(base)*1.2) {
			t.Fatalf("Jittered(%v) = %v, want within ±20%%", base, got)
		}
	}
}

func TestJittered_passesThroughNonPositive(t *testing.T) {
	if got := Jittered(0); got != 0 {
		t.Errorf("Jittered(0) = %v, want 0", got)
	}
	if got := Jittered(-time.Second); got != -time.Second {
		t.Errorf("Jittered(-1s) = %v, want -1s", got)
	}
}

func TestHeartbeat_firesUntilStoppedAndNotAfter(t *testing.T) {
	// Given: a beat every millisecond, counted under a lock because the
	// ticker runs on its own goroutine.
	var mu sync.Mutex
	beats := 0
	stop := Heartbeat(context.Background(), time.Millisecond, func() {
		mu.Lock()
		beats++
		mu.Unlock()
	})

	// When: it has fired, and is then stopped.
	waittest.For(t, "the first beat", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return beats > 0
	})
	stop()
	mu.Lock()
	atStop := beats
	mu.Unlock()
	time.Sleep(5 * time.Millisecond)

	// Then: stop returned only once no beat could follow — a caller reads
	// what the beats recorded right after stop.
	mu.Lock()
	defer mu.Unlock()
	if beats != atStop {
		t.Errorf("beats after stop = %d, want %d: stop must wait for the goroutine", beats, atStop)
	}
}

func TestHeartbeat_endsWithTheContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given: a context cancelled while the ticker runs. Wait returns only
		// once the ticker's goroutine is idle or gone, so beats needs no lock.
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		beats := 0
		stop := Heartbeat(ctx, time.Millisecond, func() { beats++ })
		defer stop()
		time.Sleep(5 * time.Millisecond)
		synctest.Wait()
		if beats == 0 {
			t.Fatal("Heartbeat() never fired")
		}

		// When
		cancel()
		synctest.Wait()
		atCancel := beats
		time.Sleep(10 * time.Millisecond)
		synctest.Wait()

		// Then: nothing fires once the context is done.
		if beats != atCancel {
			t.Errorf("beats after cancel = %d, want %d", beats, atCancel)
		}
	})
}

func TestHeartbeat_nonPositiveIntervalIsOff(t *testing.T) {
	// Given: a disabled heartbeat. time.NewTicker panics below 1ns, so the
	// guard is what lets a caller switch the beat off with -1.
	fired := false
	stop := Heartbeat(context.Background(), -1, func() { fired = true })

	// When
	time.Sleep(5 * time.Millisecond)
	stop()

	// Then
	if fired {
		t.Error("Heartbeat(-1) fired, want it off")
	}
}
