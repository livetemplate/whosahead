package main

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/livetemplate/livetemplate"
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
// rendering, and what clock.js needs to keep a running clock moving.
type ClockView struct {
	Text    string
	Running bool
	Ended   bool
	CountUp bool
	// StartMS is the server time, in Unix milliseconds, at which a running
	// clock read zero time run. It is 0 while the clock is stopped, and it
	// does not change while the clock runs.
	StartMS  int64
	LengthMS int64
	// NowMS is the server time of this rendering while the clock runs, so
	// the page can correct for its device's clock. It is 0 otherwise.
	NowMS int64
	// Minutes and Seconds are the clock's length, for the settings form.
	Minutes int
	Seconds int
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

type MatchPages struct {
	app *App
	// live publishes to the board's pages when a clock reaches zero.
	live livetemplate.LiveHandler
}

type MatchState struct {
	Page   Page
	Home   Team
	Away   Team
	Period int
	Clock  ClockView
}

func matchHandler(app *App, opts []livetemplate.Option) http.Handler {
	opts = append([]livetemplate.Option{livetemplate.WithParseFS(assets, "match.tmpl")}, opts...)
	tmpl := livetemplate.Must(livetemplate.New("match", opts...))
	c := &MatchPages{app: app}
	c.live = tmpl.Handle(c, livetemplate.AsState(&MatchState{}), livetemplate.WithActionGuard(app.operatorOnly))

	// Clocks that were running when the server last stopped still end.
	ending, err := app.store.EndingClocks()
	if err != nil {
		slog.Error("could not look for running clocks", "error", err)
	}
	for boardID, left := range ending {
		c.tellWhenClockEnds(boardID, left)
	}
	return c.live
}

// tellWhenClockEnds tells a board's pages once, when its clock reaches
// zero, so they show that it ended. If the clock was stopped before then,
// the pages are told nothing new.
func (c *MatchPages) tellWhenClockEnds(boardID string, left time.Duration) {
	time.AfterFunc(left, func() {
		if err := c.live.Publish(boardTopic(boardID), "Refresh", nil); err != nil {
			slog.Warn("could not tell a board that its clock ended", "error", err)
		}
	})
}

func (c *MatchPages) view(ctx *livetemplate.Context) (MatchState, error) {
	p, err := c.app.pageFor(ctx, KindMatch)
	if err != nil {
		return MatchState{}, err
	}
	m, now, canUndo, ok := c.app.store.Match(p.BoardID)
	if !ok {
		return MatchState{}, livetemplate.ErrNotFound
	}
	p.CanUndo = p.Operator && canUndo
	return MatchState{Page: p, Home: m.Home, Away: m.Away, Period: m.Period, Clock: clockView(m.Clock, now)}, nil
}

func (c *MatchPages) Mount(_ MatchState, ctx *livetemplate.Context) (MatchState, error) {
	s, err := c.view(ctx)
	if err != nil {
		return s, err
	}
	return s, ctx.Subscribe(boardTopic(s.Page.BoardID))
}

// Refresh runs on every other page of the board after a change is published.
func (c *MatchPages) Refresh(_ MatchState, ctx *livetemplate.Context) (MatchState, error) {
	return c.view(ctx)
}

func (c *MatchPages) Inc(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	return c.score(s, ctx, 1)
}

func (c *MatchPages) Dec(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	return c.score(s, ctx, -1)
}

func (c *MatchPages) score(s MatchState, ctx *livetemplate.Context, delta int) (MatchState, error) {
	side := ctx.GetString("team")
	return c.change(s, ctx, func(m *Match, _ time.Time) error {
		team, err := m.team(side)
		if err != nil {
			return err
		}
		team.Score = max(team.Score+delta, 0)
		return nil
	})
}

func (c *MatchPages) PeriodUp(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	return c.change(s, ctx, func(m *Match, _ time.Time) error {
		m.Period = min(m.Period+1, maxPeriod)
		return nil
	})
}

func (c *MatchPages) PeriodDown(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	return c.change(s, ctx, func(m *Match, _ time.Time) error {
		m.Period = max(m.Period-1, 1)
		return nil
	})
}

// StartClock starts the clock. No page hears from the server again until
// the clock is stopped or, counting down, reaches zero.
func (c *MatchPages) StartClock(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	var left time.Duration
	var ends bool
	next, err := c.changeClock(s, ctx, func(clock *Clock, now time.Time) {
		*clock = clock.Started(now)
		left, ends = clock.UntilEnd(now)
	})
	if err == nil && ends {
		c.tellWhenClockEnds(next.Page.BoardID, left)
	}
	return next, err
}

func (c *MatchPages) StopClock(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	return c.changeClock(s, ctx, func(clock *Clock, now time.Time) { *clock = clock.Stopped(now) })
}

func (c *MatchPages) ResetClock(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	return c.changeClock(s, ctx, func(clock *Clock, _ time.Time) { *clock = clock.Reset() })
}

// SetClock sets the clock's length and direction, and resets it.
func (c *MatchPages) SetClock(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	minutes, seconds := ctx.GetInt("minutes"), ctx.GetInt("seconds")
	countUp := ctx.GetString("direction") == "up"
	length := time.Duration(minutes)*time.Minute + time.Duration(seconds)*time.Second
	if minutes < 0 || minutes > maxClockMin || seconds < 0 || seconds > 59 || (!countUp && length == 0) {
		return s, livetemplate.NewFieldError("clock", errBadClock)
	}
	return c.changeClock(s, ctx, func(clock *Clock, _ time.Time) { *clock = Clock{Length: length, CountUp: countUp} })
}

func (c *MatchPages) Rename(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	home, homeOK := cleanName(ctx.GetString("home"))
	away, awayOK := cleanName(ctx.GetString("away"))
	var errs livetemplate.MultiError
	if !homeOK {
		errs = append(errs, livetemplate.NewFieldError("home", errBadName))
	}
	if !awayOK {
		errs = append(errs, livetemplate.NewFieldError("away", errBadName))
	}
	if len(errs) > 0 {
		return s, errs
	}
	return c.change(s, ctx, func(m *Match, _ time.Time) error {
		m.Home.Name, m.Away.Name = home, away
		return nil
	})
}

// NewGame clears the scores, the period and the clock. It keeps the team
// names and the clock's settings.
func (c *MatchPages) NewGame(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	return c.change(s, ctx, func(m *Match, _ time.Time) error {
		m.Home.Score, m.Away.Score, m.Period = 0, 0, 1
		m.Clock = m.Clock.Reset()
		return nil
	})
}

func (c *MatchPages) Undo(s MatchState, ctx *livetemplate.Context) (MatchState, error) {
	return c.apply(s, ctx, func(boardID string) error { return c.app.store.Undo(boardID, KindMatch) })
}

func (c *MatchPages) change(s MatchState, ctx *livetemplate.Context, write func(m *Match, now time.Time) error) (MatchState, error) {
	return c.apply(s, ctx, func(boardID string) error { return c.app.store.UpdateMatch(boardID, write) })
}

func (c *MatchPages) changeClock(s MatchState, ctx *livetemplate.Context, write func(clock *Clock, now time.Time)) (MatchState, error) {
	return c.apply(s, ctx, func(boardID string) error { return c.app.store.UpdateClock(boardID, write) })
}

// apply makes a write to the connection's match, tells the board's other
// pages to refresh, and returns this page's new state.
func (c *MatchPages) apply(s MatchState, ctx *livetemplate.Context, write func(boardID string) error) (MatchState, error) {
	current, err := c.view(ctx)
	if err != nil {
		return s, err
	}
	if err := write(current.Page.BoardID); err != nil {
		return current, err
	}
	if err := ctx.Publish(boardTopic(current.Page.BoardID), "Refresh", nil); err != nil {
		return current, err
	}
	return c.view(ctx)
}
