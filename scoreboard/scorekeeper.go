package scoreboard

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/livetemplate/livetemplate"
	"github.com/livetemplate/lvt/lvtpb"
)

var errForbidden = errors.New("this link cannot change the board")

// Scorekeeper is the page at /c/{id}/{key}. Its lists come from lvtpb, like
// the viewers' page; its buttons call the actions here. Every action checks
// the key of the connection it came over, and then writes through the Store.
type Scorekeeper struct {
	lvtpb.Page
	app *App
}

// board is the board that the connection's own address controls. It never
// takes the board or the right to change it from the page's state.
func (c *Scorekeeper) board(ctx *livetemplate.Context) (BoardInfo, error) {
	r := ctx.ConnectRequest()
	if r == nil {
		return BoardInfo{}, errForbidden
	}
	board, mayChange, _ := c.app.store.Access(r.PathValue("id"), r.PathValue("key"))
	if !mayChange {
		return BoardInfo{}, errForbidden
	}
	return board, nil
}

func (c *Scorekeeper) Mount(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	if _, err := c.board(ctx); err != nil {
		return s, livetemplate.ErrNotFound
	}
	return c.Page.Mount(s, ctx)
}

// change makes a write to the connection's board. The page shows the
// result when PocketBase reports the changed records, as every other open
// page of the board does.
func (c *Scorekeeper) change(s lvtpb.State, ctx *livetemplate.Context, kind Kind, write func(boardID string) error) (lvtpb.State, error) {
	board, err := c.board(ctx)
	if err != nil {
		return s, err
	}
	if board.Kind != kind {
		return s, errUnknownBoard
	}
	return s, write(board.ID)
}

func (c *Scorekeeper) Add(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	name, ok := cleanName(ctx.GetString("name"))
	if !ok {
		return s, livetemplate.NewFieldError("name", errBadName)
	}
	return c.change(s, ctx, KindLeaderboard, func(boardID string) error {
		if err := c.app.store.AddEntry(boardID, name); err != nil {
			return livetemplate.NewFieldError("name", err)
		}
		return nil
	})
}

func (c *Scorekeeper) Remove(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	entryID := ctx.GetString("id")
	return c.change(s, ctx, KindLeaderboard, func(boardID string) error {
		return c.app.store.RemoveEntry(boardID, entryID)
	})
}

func (c *Scorekeeper) Inc(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	return c.score(s, ctx, 1)
}

func (c *Scorekeeper) Dec(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	return c.score(s, ctx, -1)
}

// score changes a score by delta: an entry's on a leaderboard, a team's on
// a two-team board.
func (c *Scorekeeper) score(s lvtpb.State, ctx *livetemplate.Context, delta int) (lvtpb.State, error) {
	board, err := c.board(ctx)
	if err != nil {
		return s, err
	}
	if board.Kind == KindLeaderboard {
		return s, c.app.store.Adjust(board.ID, ctx.GetString("id"), delta)
	}
	side := ctx.GetString("team")
	return s, c.app.store.UpdateMatch(board.ID, func(m *Match, _ time.Time) error {
		team, err := m.team(side)
		if err != nil {
			return err
		}
		team.Score = min(max(team.Score+delta, 0), maxScore)
		return nil
	})
}

func (c *Scorekeeper) Undo(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	board, err := c.board(ctx)
	if err != nil {
		return s, err
	}
	return s, c.app.store.Undo(board.ID, board.Kind)
}

func (c *Scorekeeper) match(s lvtpb.State, ctx *livetemplate.Context, write func(m *Match, now time.Time) error) (lvtpb.State, error) {
	return c.change(s, ctx, KindMatch, func(boardID string) error {
		return c.app.store.UpdateMatch(boardID, write)
	})
}

func (c *Scorekeeper) clock(s lvtpb.State, ctx *livetemplate.Context, write func(clock *Clock, now time.Time)) (lvtpb.State, error) {
	return c.change(s, ctx, KindMatch, func(boardID string) error {
		if err := c.app.store.UpdateClock(boardID, write); err != nil {
			return err
		}
		c.app.clocks.follow(boardID)
		return nil
	})
}

func (c *Scorekeeper) PeriodUp(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	return c.match(s, ctx, func(m *Match, _ time.Time) error {
		m.Period = min(m.Period+1, maxPeriod)
		return nil
	})
}

func (c *Scorekeeper) PeriodDown(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	return c.match(s, ctx, func(m *Match, _ time.Time) error {
		m.Period = max(m.Period-1, 1)
		return nil
	})
}

// StartClock starts the clock. No page hears from the server again until
// the clock is stopped or, counting down, reaches zero.
func (c *Scorekeeper) StartClock(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	return c.clock(s, ctx, func(clock *Clock, now time.Time) { *clock = clock.Started(now) })
}

func (c *Scorekeeper) StopClock(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	return c.clock(s, ctx, func(clock *Clock, now time.Time) { *clock = clock.Stopped(now) })
}

func (c *Scorekeeper) ResetClock(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	return c.clock(s, ctx, func(clock *Clock, _ time.Time) { *clock = clock.Reset() })
}

// SetClock sets the clock's length and direction, and resets it.
func (c *Scorekeeper) SetClock(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	minutes, seconds := ctx.GetInt("minutes"), ctx.GetInt("seconds")
	countUp := ctx.GetString("direction") == "up"
	length := time.Duration(minutes)*time.Minute + time.Duration(seconds)*time.Second
	if minutes < 0 || minutes > maxClockMinutes || seconds < 0 || seconds > 59 || (!countUp && length == 0) {
		return s, livetemplate.NewFieldError("clock", errBadClock)
	}
	return c.clock(s, ctx, func(clock *Clock, _ time.Time) { *clock = Clock{Length: length, CountUp: countUp} })
}

func (c *Scorekeeper) Rename(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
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
	return c.match(s, ctx, func(m *Match, _ time.Time) error {
		m.Home.Name, m.Away.Name = home, away
		return nil
	})
}

// NewGame clears the scores, the period and the clock. It keeps the team
// names and the clock's settings.
func (c *Scorekeeper) NewGame(s lvtpb.State, ctx *livetemplate.Context) (lvtpb.State, error) {
	return c.change(s, ctx, KindMatch, func(boardID string) error {
		err := c.app.store.UpdateMatch(boardID, func(m *Match, _ time.Time) error {
			m.Home.Score, m.Away.Score, m.Period = 0, 0, 1
			m.Clock = m.Clock.Reset()
			return nil
		})
		c.app.clocks.follow(boardID)
		return err
	})
}

const maxNameLen = 40

var errBadName = errors.New("enter a name of 1 to 40 characters")

func cleanName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	return name, name != "" && utf8.RuneCountInString(name) <= maxNameLen
}
