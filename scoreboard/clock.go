package scoreboard

import (
	"errors"
	"fmt"
	"time"
)

const (
	maxClockMinutes    = 180
	defaultClockLength = 10 * time.Minute
)

var errBadClock = errors.New("enter 0 to 180 minutes and 0 to 59 seconds; a clock that counts down needs at least one second")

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

// ClockView is a clock as a page needs it: the text at the time of
// reading, and what clock.js needs to keep a running clock moving. A page
// gets it as the "clock" of its board row. The times are strings, because
// a row's numbers are floats and a large one prints with an exponent.
type ClockView struct {
	Text    string `json:"text"`
	Running bool   `json:"running"`
	Ended   bool   `json:"ended"`
	CountUp bool   `json:"count_up"`
	// StartMS is the server time, in Unix milliseconds, at which a running
	// clock read zero time run. It is 0 while the clock is stopped, and it
	// does not change while the clock runs.
	StartMS  int64 `json:"start_ms,string"`
	LengthMS int64 `json:"length_ms,string"`
	// NowMS is the server time of this reading while the clock runs, so
	// the page can correct for its device's clock. It is 0 otherwise.
	NowMS int64 `json:"now_ms,string"`
	// Minutes and Seconds are the clock's length, for the settings form.
	Minutes int `json:"minutes"`
	Seconds int `json:"seconds"`
}

func clockView(c Clock, now time.Time) ClockView {
	v := ClockView{
		Text:     c.Text(now),
		Running:  c.Running(now),
		Ended:    c.Ended(now),
		CountUp:  c.CountUp,
		LengthMS: c.Length.Milliseconds(),
		Minutes:  int(c.Length / time.Minute),
		Seconds:  int(c.Length % time.Minute / time.Second),
	}
	if v.Running {
		v.StartMS = c.StartedAt.Add(-c.Elapsed).UnixMilli()
		v.NowMS = now.UnixMilli()
	}
	return v
}
