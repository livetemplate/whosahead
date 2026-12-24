package main

import (
	"fmt"
	"time"
)

// Clock is a game clock. It records how much time has run; whether a page
// shows that time or the time left is the CountUp setting.
type Clock struct {
	Length  time.Duration
	CountUp bool
	// Elapsed is the time run before StartedAt.
	Elapsed time.Duration
	// StartedAt is zero while the clock is stopped.
	StartedAt time.Time
}

// ElapsedAt is the time run so far. A clock that counts down runs no
// further than its length.
func (c Clock) ElapsedAt(now time.Time) time.Duration {
	elapsed := c.Elapsed
	if !c.StartedAt.IsZero() {
		elapsed += now.Sub(c.StartedAt)
	}
	if !c.CountUp {
		elapsed = min(elapsed, c.Length)
	}
	return max(elapsed, 0)
}

// Ended reports whether a clock that counts down has reached zero.
func (c Clock) Ended(now time.Time) bool {
	return !c.CountUp && c.ElapsedAt(now) >= c.Length
}

func (c Clock) Running(now time.Time) bool {
	return !c.StartedAt.IsZero() && !c.Ended(now)
}

// UntilEnd is how long a running clock that counts down has left.
func (c Clock) UntilEnd(now time.Time) (time.Duration, bool) {
	if c.CountUp || !c.Running(now) {
		return 0, false
	}
	return c.Length - c.ElapsedAt(now), true
}

func (c Clock) Started(now time.Time) Clock {
	if c.Running(now) || c.Ended(now) {
		return c
	}
	c.StartedAt = now
	return c
}

func (c Clock) Stopped(now time.Time) Clock {
	c.Elapsed = c.ElapsedAt(now)
	c.StartedAt = time.Time{}
	return c
}

func (c Clock) Reset() Clock {
	c.Elapsed = 0
	c.StartedAt = time.Time{}
	return c
}

// Text is the clock as minutes and seconds. Counting down, a started second
// still shows, so 00:00 appears only when no time is left. clock.js rounds
// the same way.
func (c Clock) Text(now time.Time) string {
	elapsed := c.ElapsedAt(now)
	seconds := int64(elapsed / time.Second)
	if !c.CountUp {
		seconds = int64((c.Length - elapsed + time.Second - 1) / time.Second)
	}
	return fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)
}
