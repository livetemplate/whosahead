package main

import (
	"net/http"
	"slices"

	"github.com/livetemplate/livetemplate"
)

type Entry struct {
	ID    int
	Name  string
	Score int
	Rank  int
}

// rank returns a copy ordered by score, highest first, with each entry's
// place set. Equal scores keep the order in which the entries were added.
func rank(entries []Entry) []Entry {
	ranked := slices.Clone(entries)
	slices.SortStableFunc(ranked, func(a, b Entry) int { return b.Score - a.Score })
	assignRanks(ranked)
	return ranked
}

// assignRanks sets Rank, the place shown beside each entry, on a list that
// is already ordered by score. Equal scores share a place and the next
// place is skipped, as in a sports table: 1, 2, 2, 4.
func assignRanks(ranked []Entry) {
	for i := range ranked {
		if i > 0 && ranked[i].Score == ranked[i-1].Score {
			ranked[i].Rank = ranked[i-1].Rank
			continue
		}
		ranked[i].Rank = i + 1
	}
}

type Leaderboard struct {
	app *App
}

type LeaderboardState struct {
	Page    Page
	Entries []Entry
}

func leaderboardHandler(app *App, opts []livetemplate.Option) http.Handler {
	opts = append([]livetemplate.Option{livetemplate.WithParseFS(assets, "leaderboard.tmpl")}, opts...)
	tmpl := livetemplate.Must(livetemplate.New("leaderboard", opts...))
	return tmpl.Handle(&Leaderboard{app: app}, livetemplate.AsState(&LeaderboardState{}),
		livetemplate.WithActionGuard(app.operatorOnly))
}

func (c *Leaderboard) view(ctx *livetemplate.Context) (LeaderboardState, error) {
	p, err := c.app.pageFor(ctx, KindLeaderboard)
	if err != nil {
		return LeaderboardState{}, err
	}
	entries, canUndo, ok := c.app.store.Leaderboard(p.BoardID)
	if !ok {
		return LeaderboardState{}, livetemplate.ErrNotFound
	}
	p.CanUndo = p.Operator && canUndo
	return LeaderboardState{Page: p, Entries: entries}, nil
}

func (c *Leaderboard) Mount(_ LeaderboardState, ctx *livetemplate.Context) (LeaderboardState, error) {
	s, err := c.view(ctx)
	if err != nil {
		return s, err
	}
	return s, ctx.Subscribe(boardTopic(s.Page.BoardID))
}

// Refresh runs on every other page of the board after a change is published.
func (c *Leaderboard) Refresh(_ LeaderboardState, ctx *livetemplate.Context) (LeaderboardState, error) {
	return c.view(ctx)
}

func (c *Leaderboard) Add(s LeaderboardState, ctx *livetemplate.Context) (LeaderboardState, error) {
	name, ok := cleanName(ctx.GetString("name"))
	if !ok {
		return s, livetemplate.NewFieldError("name", errBadName)
	}
	return c.change(s, ctx, func(boardID string) error {
		if err := c.app.store.AddEntry(boardID, name); err != nil {
			return livetemplate.NewFieldError("name", err)
		}
		return nil
	})
}

func (c *Leaderboard) Remove(s LeaderboardState, ctx *livetemplate.Context) (LeaderboardState, error) {
	entryID := ctx.GetInt("id")
	return c.change(s, ctx, func(boardID string) error {
		return c.app.store.RemoveEntry(boardID, entryID)
	})
}

func (c *Leaderboard) Inc(s LeaderboardState, ctx *livetemplate.Context) (LeaderboardState, error) {
	return c.adjust(s, ctx, 1)
}

func (c *Leaderboard) Dec(s LeaderboardState, ctx *livetemplate.Context) (LeaderboardState, error) {
	return c.adjust(s, ctx, -1)
}

func (c *Leaderboard) adjust(s LeaderboardState, ctx *livetemplate.Context, delta int) (LeaderboardState, error) {
	entryID := ctx.GetInt("id")
	return c.change(s, ctx, func(boardID string) error {
		return c.app.store.Adjust(boardID, entryID, delta)
	})
}

func (c *Leaderboard) Undo(s LeaderboardState, ctx *livetemplate.Context) (LeaderboardState, error) {
	return c.change(s, ctx, func(boardID string) error {
		return c.app.store.Undo(boardID, KindLeaderboard)
	})
}

// change applies a write to the connection's board, tells the board's other
// pages to refresh, and returns this page's new state.
func (c *Leaderboard) change(s LeaderboardState, ctx *livetemplate.Context, write func(boardID string) error) (LeaderboardState, error) {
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
