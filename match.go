package main

import (
	"errors"
	"sync"
	"time"
)

const (
	maxPeriod     = 99
	maxClockMin   = 180
	defaultLength = 10 * time.Minute
)

var (
	errUnknownTeam = errors.New("unknown team")
	errBadClock    = errors.New("enter 0 to 180 minutes and 0 to 59 seconds; a clock that counts down needs at least one second")
)

type Team struct {
	Name  string
	Score int
}

// Match is the state of a two-team board.
type Match struct {
	Home   Team
	Away   Team
	Period int
	Clock  Clock
}

func newMatch() Match {
	return Match{Home: Team{Name: "Home"}, Away: Team{Name: "Away"}, Period: 1, Clock: Clock{Length: defaultLength}}
}

func (m *Match) team(side string) (*Team, error) {
	switch side {
	case "home":
		return &m.Home, nil
	case "away":
		return &m.Away, nil
	}
	return nil, errUnknownTeam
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

// clockEnds stops each clock that counts down when it reaches zero. A page
// hears from the server only when a record changes, and nothing changes
// while a clock runs, so the stop is the change that tells the pages.
type clockEnds struct {
	store *Store

	// endings holds, for each board whose clock is counting down, the one
	// timer that fires when it reaches zero.
	mu      sync.Mutex
	endings map[string]*time.Timer
}

func newClockEnds(store *Store) *clockEnds {
	return &clockEnds{store: store, endings: map[string]*time.Timer{}}
}

// stopAtZero stops a board's clock once, when it reaches zero, in place of
// any earlier timer. A board has at most one timer, however often its
// clock is started.
func (c *clockEnds) stopAtZero(boardID string, left time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old := c.endings[boardID]; old != nil {
		old.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(left, func() {
		c.mu.Lock()
		if c.endings[boardID] == timer {
			delete(c.endings, boardID)
		}
		c.mu.Unlock()
		err := c.store.UpdateClock(boardID, func(clock *Clock, now time.Time) {
			if clock.Ended(now) {
				*clock = clock.Stopped(now)
			}
		})
		if err != nil && !errors.Is(err, errUnknownBoard) {
			c.store.app.Logger().Warn("could not stop a clock that reached zero", "error", err)
		}
	})
	c.endings[boardID] = timer
}

// stopAll drops every timer, when the server shuts down: a timer that
// fires later would write to a closed database.
func (c *clockEnds) stopAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for boardID, timer := range c.endings {
		timer.Stop()
		delete(c.endings, boardID)
	}
}

// forget drops a board's timer when its clock no longer runs.
func (c *clockEnds) forget(boardID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old := c.endings[boardID]; old != nil {
		old.Stop()
		delete(c.endings, boardID)
	}
}

// follow makes a board's timer match its clock as stored: one timer while
// the clock counts down, none otherwise.
func (c *clockEnds) follow(boardID string) {
	m, now, _, ok := c.store.Match(boardID)
	if !ok {
		c.forget(boardID)
		return
	}
	if left, ends := m.Clock.UntilEnd(now); ends {
		c.stopAtZero(boardID, left)
	} else {
		c.forget(boardID)
	}
}

// followAll starts a timer for every clock that is counting down, so a
// clock that was running when the server last stopped still ends.
func (c *clockEnds) followAll() error {
	ending, err := c.store.EndingClocks()
	if err != nil {
		return err
	}
	for boardID, left := range ending {
		c.stopAtZero(boardID, left)
	}
	return nil
}
