package scoreboard

import (
	"errors"
	"sync"
	"time"
)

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
	if left, counting := c.store.TimeLeft(boardID); counting {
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
