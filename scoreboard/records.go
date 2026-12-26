package scoreboard

import (
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

// How a board is kept in PocketBase. The migrations make three collections:
//
//	boards   one record for each board, with a two-team board's whole match
//	entries  one record for each entry of a leaderboard
//	keys     what only the server reads: the control key's hash, and the
//	         earlier states that Undo goes back to

// Kind is what a board shows.
type Kind string

const (
	// KindLeaderboard ranks any number of teams or players by score.
	KindLeaderboard Kind = "leaderboard"
	// KindMatch shows two teams, a period and a game clock.
	KindMatch Kind = "match"
)

func (k Kind) valid() bool { return k == KindLeaderboard || k == KindMatch }

// BoardInfo is what every kind of board has.
type BoardInfo struct {
	ID    string
	Title string
	Kind  Kind
	// ActiveAt is when the board was last changed or, to the day, opened.
	ActiveAt time.Time
}

// boardData is what a board holds besides its title: a leaderboard's
// entries in the order they were added, or a two-team board's match.
type boardData struct {
	Entries []Entry `json:",omitempty"`
	Match   *Match  `json:",omitempty"`
}

func kindOf(board *core.Record) Kind { return Kind(board.GetString("kind")) }

func infoOf(board *core.Record) BoardInfo {
	return BoardInfo{
		ID:       board.Id,
		Title:    board.GetString("title"),
		Kind:     kindOf(board),
		ActiveAt: board.GetDateTime("used").Time(),
	}
}

func matchOf(board *core.Record) *Match {
	clock := Clock{
		Length:  time.Duration(board.GetInt("clock_length_ms")) * time.Millisecond,
		CountUp: board.GetBool("clock_count_up"),
		Elapsed: time.Duration(board.GetInt("clock_elapsed_ms")) * time.Millisecond,
	}
	if started := board.GetInt("clock_started_ms"); started != 0 {
		clock.StartedAt = time.UnixMilli(int64(started))
	}
	return &Match{
		Home:   Team{Name: board.GetString("home_name"), Score: board.GetInt("home_score")},
		Away:   Team{Name: board.GetString("away_name"), Score: board.GetInt("away_score")},
		Period: board.GetInt("period"),
		Clock:  clock,
	}
}

func setMatch(board *core.Record, m *Match) {
	board.Set("home_name", m.Home.Name)
	board.Set("home_score", m.Home.Score)
	board.Set("away_name", m.Away.Name)
	board.Set("away_score", m.Away.Score)
	board.Set("period", m.Period)
	board.Set("clock_length_ms", m.Clock.Length.Milliseconds())
	board.Set("clock_count_up", m.Clock.CountUp)
	board.Set("clock_elapsed_ms", m.Clock.Elapsed.Milliseconds())
	var started int64
	if !m.Clock.StartedAt.IsZero() {
		started = m.Clock.StartedAt.UnixMilli()
	}
	board.Set("clock_started_ms", started)
}

func findBoard(app core.App, id string, kind Kind) (*core.Record, error) {
	board, err := app.FindRecordById("boards", id)
	if err != nil || kindOf(board) != kind {
		return nil, errUnknownBoard
	}
	return board, nil
}

func entryRecords(app core.App, boardID string) ([]*core.Record, error) {
	return app.FindRecordsByFilter("entries", "board = {:board}", "position", 0, 0, dbx.Params{"board": boardID})
}

func secretsOf(app core.App, boardID string) (*core.Record, error) {
	return app.FindFirstRecordByData("keys", "board", boardID)
}

func readData(app core.App, board *core.Record) (boardData, error) {
	if kindOf(board) == KindMatch {
		return boardData{Match: matchOf(board)}, nil
	}
	records, err := entryRecords(app, board.Id)
	if err != nil {
		return boardData{}, err
	}
	var data boardData
	for _, r := range records {
		data.Entries = append(data.Entries, Entry{ID: r.Id, Name: r.GetString("name"), Score: r.GetInt("score")})
	}
	return data, nil
}

// writeData makes a board's records hold data. A match lives in the board's
// own record, which the caller saves.
func writeData(app core.App, board *core.Record, data boardData) error {
	if data.Match != nil {
		setMatch(board, data.Match)
		return nil
	}
	return writeEntries(app, board.Id, data.Entries)
}

// writeEntries saves only the entries that differ from their records, so an
// open page hears of those rows alone.
func writeEntries(app core.App, boardID string, entries []Entry) error {
	records, err := entryRecords(app, boardID)
	if err != nil {
		return err
	}
	stored := map[string]*core.Record{}
	for _, record := range records {
		stored[record.Id] = record
	}
	places := map[string]int{}
	for _, e := range rank(entries) {
		places[e.ID] = e.Rank
	}

	for position, e := range entries {
		record, known := stored[e.ID]
		delete(stored, e.ID)
		if known && record.GetString("name") == e.Name && record.GetInt("score") == e.Score &&
			record.GetInt("rank") == places[e.ID] && record.GetInt("position") == position {
			continue
		}
		if !known {
			if record, err = newRecord(app, "entries"); err != nil {
				return err
			}
			record.Set("id", e.ID)
			record.Set("board", boardID)
		}
		record.Set("name", e.Name)
		record.Set("score", e.Score)
		record.Set("rank", places[e.ID])
		record.Set("position", position)
		if err := app.Save(record); err != nil {
			return err
		}
	}
	for _, removed := range stored {
		if err := app.Delete(removed); err != nil {
			return err
		}
	}
	return nil
}

// saveBoard saves a board's own record after a change to the board. That
// makes every open page read the board again, and a leaderboard's record
// holds none of its scores. So a leaderboard's is saved only when it has to
// say something new: whether there is a change to undo, and, at most once
// in touchEvery, that the board is in use.
func saveBoard(app core.App, board *core.Record, canUndo bool, now time.Time) error {
	unused := now.Sub(board.GetDateTime("used").Time())
	if kindOf(board) == KindLeaderboard && board.GetBool("can_undo") == canUndo && unused <= touchEvery {
		return nil
	}
	board.Set("can_undo", canUndo)
	board.Set("used", date(now))
	return app.Save(board)
}

func newRecord(app core.App, collection string) (*core.Record, error) {
	c, err := app.FindCachedCollectionByNameOrId(collection)
	if err != nil {
		return nil, err
	}
	return core.NewRecord(c), nil
}

func newID() string {
	return security.RandomStringWithAlphabet(core.DefaultIdLength, core.DefaultIdAlphabet)
}

func date(t time.Time) types.DateTime {
	d, _ := types.ParseDateTime(t.UTC())
	return d
}
