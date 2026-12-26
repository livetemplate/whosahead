package scoreboard

import (
	"testing"
	"time"
)

func TestMatch_OneClockTimerPerBoard(t *testing.T) {
	store := newTestStore(t)
	id, _, err := store.Create("Final", KindMatch)
	if err != nil {
		t.Fatal(err)
	}
	c := newClockEnds(store)
	timers := func() int {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.endings)
	}
	setClock := func(write func(clock *Clock, now time.Time)) {
		t.Helper()
		if err := store.UpdateClock(id, write); err != nil {
			t.Fatal(err)
		}
		c.follow(id)
	}
	t.Cleanup(func() { c.forget(id) })

	// Starting and stopping again and again, as a script with the control
	// link could, leaves one timer and not one for each start.
	var first *time.Timer
	for i := range 50 {
		setClock(func(clock *Clock, now time.Time) { *clock = clock.Started(now) })
		if n := timers(); n != 1 {
			t.Fatalf("after start %d the board has %d timers, want 1", i+1, n)
		}
		if i == 0 {
			first = c.endings[id]
		}
		if i%2 == 1 {
			setClock(func(clock *Clock, now time.Time) { *clock = clock.Stopped(now) })
			if n := timers(); n != 0 {
				t.Fatalf("after a stop the board has %d timers, want 0", n)
			}
		}
	}
	if first.Stop() {
		t.Error("the timer of the first start was still running after it was replaced")
	}

	setClock(func(clock *Clock, now time.Time) { *clock = clock.Started(now) })
	setClock(func(clock *Clock, _ time.Time) { *clock = clock.Reset() })
	if n := timers(); n != 0 {
		t.Errorf("after a reset the board has %d timers, want 0", n)
	}

	setClock(func(clock *Clock, now time.Time) { *clock = Clock{Length: time.Minute, CountUp: true}.Started(now) })
	if n := timers(); n != 0 {
		t.Errorf("a clock that counts up has %d timers, want 0: it never ends", n)
	}
}
