package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/security"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

const (
	maxEntries = 100
	// maxUndo is how many changes back a board can be undone.
	maxUndo = 20
	// boardLifetime is how long a board is kept after it was last changed
	// or opened.
	boardLifetime = 30 * 24 * time.Hour
	// touchEvery is how stale a board's last-use time may be before opening
	// its page writes a new one.
	touchEvery = 24 * time.Hour
)

var (
	errUnknownBoard  = errors.New("unknown board")
	errUnknownEntry  = errors.New("unknown entry")
	errBoardFull     = errors.New("this board is full")
	errNothingToUndo = errors.New("there is nothing to undo")
)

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

// Store keeps boards as PocketBase records: a board in boards, a
// leaderboard's entries in entries, and what only the server reads in keys.
// The pages read boards and entries themselves, live; every write goes
// through the Store.
type Store struct {
	app core.App
	now func() time.Time
}

func NewStore(app core.App) *Store {
	return &Store{app: app, now: time.Now}
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func date(t time.Time) types.DateTime {
	d, _ := types.ParseDateTime(t.UTC())
	return d
}

func newID() string {
	return security.RandomStringWithAlphabet(core.DefaultIdLength, core.DefaultIdAlphabet)
}

// Create makes a board and returns its public id and its secret control
// key. Only a hash of the key is stored.
func (s *Store) Create(title string, kind Kind) (id, key string, err error) {
	key = strings.ToLower(rand.Text())
	err = s.app.RunInTransaction(func(tx core.App) error {
		boards, err := tx.FindCachedCollectionByNameOrId("boards")
		if err != nil {
			return err
		}
		board := core.NewRecord(boards)
		board.Set("kind", string(kind))
		board.Set("title", title)
		board.Set("used", date(s.now()))
		if kind == KindMatch {
			m := newMatch()
			setMatch(board, &m)
		}
		if err := tx.Save(board); err != nil {
			return err
		}
		keys, err := tx.FindCachedCollectionByNameOrId("keys")
		if err != nil {
			return err
		}
		keyRecord := core.NewRecord(keys)
		keyRecord.Set("board", board.Id)
		keyRecord.Set("hash", hashKey(key))
		id = board.Id
		return tx.Save(keyRecord)
	})
	if err != nil {
		return "", "", fmt.Errorf("create board: %w", err)
	}
	return id, key, nil
}

// Access looks a board up and reports whether key is its control key. An
// empty key asks only for the board.
func (s *Store) Access(id, key string) (info BoardInfo, operator, ok bool) {
	board, err := s.app.FindRecordById("boards", id)
	if err != nil {
		return BoardInfo{}, false, false
	}
	info = BoardInfo{ID: id, Title: board.GetString("title"), Kind: Kind(board.GetString("kind")), ActiveAt: board.GetDateTime("used").Time()}
	if key == "" {
		return info, false, true
	}
	keyRecord, err := s.app.FindFirstRecordByData("keys", "board", id)
	if err != nil {
		s.app.Logger().Error("could not read a board's key", "error", err)
		return info, false, true
	}
	operator = subtle.ConstantTimeCompare([]byte(keyRecord.GetString("hash")), []byte(hashKey(key))) == 1
	return info, operator, true
}

// Touch records that a board was opened, so that it is kept.
func (s *Store) Touch(id string) {
	board, err := s.app.FindRecordById("boards", id)
	if err == nil {
		board.Set("used", date(s.now()))
		err = s.app.Save(board)
	}
	if err != nil {
		s.app.Logger().Error("could not record that a board was opened", "error", err)
	}
}

// DeleteExpired deletes the boards not used for boardLifetime, with their
// entries and keys, and reports how many there were.
func (s *Store) DeleteExpired() (int, error) {
	old, err := s.app.FindRecordsByFilter("boards", "used < {:before}", "", 0, 0,
		dbx.Params{"before": date(s.now().Add(-boardLifetime)).String()})
	if err != nil {
		return 0, err
	}
	for _, board := range old {
		if err := s.app.Delete(board); err != nil {
			return 0, err
		}
	}
	return len(old), nil
}

func entryRecords(app core.App, boardID string) ([]*core.Record, error) {
	return app.FindRecordsByFilter("entries", "board = {:board}", "position", 0, 0, dbx.Params{"board": boardID})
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

// load reads a board's data from its records.
func load(app core.App, board *core.Record) (boardData, error) {
	if Kind(board.GetString("kind")) == KindMatch {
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

// write makes a board's records hold data. It saves only the entries that
// differ, so an open page gets a change for those rows alone.
func write(app core.App, board *core.Record, data boardData) error {
	if data.Match != nil {
		setMatch(board, data.Match)
		return nil
	}
	records, err := entryRecords(app, board.Id)
	if err != nil {
		return err
	}
	entries, err := app.FindCachedCollectionByNameOrId("entries")
	if err != nil {
		return err
	}
	ranks := map[string]int{}
	for _, e := range rank(data.Entries) {
		ranks[e.ID] = e.Rank
	}
	for position, e := range data.Entries {
		i := slices.IndexFunc(records, func(r *core.Record) bool { return r.Id == e.ID })
		var record *core.Record
		if i >= 0 {
			record = records[i]
			records = slices.Delete(records, i, i+1)
			if record.GetString("name") == e.Name && record.GetInt("score") == e.Score &&
				record.GetInt("rank") == ranks[e.ID] && record.GetInt("position") == position {
				continue
			}
		} else {
			record = core.NewRecord(entries)
			record.Set("id", e.ID)
			record.Set("board", board.Id)
		}
		record.Set("name", e.Name)
		record.Set("score", e.Score)
		record.Set("rank", ranks[e.ID])
		record.Set("position", position)
		if err := app.Save(record); err != nil {
			return err
		}
	}
	for _, gone := range records {
		if err := app.Delete(gone); err != nil {
			return err
		}
	}
	return nil
}

// history reads the earlier states of a board that Undo goes back to, the
// oldest first, and the record that holds them.
func history(app core.App, boardID string) (*core.Record, []boardData, error) {
	record, err := app.FindFirstRecordByData("keys", "board", boardID)
	if err != nil {
		return nil, nil, err
	}
	var states []boardData
	if raw, _ := record.GetRaw("history").(types.JSONRaw); len(raw) > 0 {
		if err := json.Unmarshal(raw, &states); err != nil {
			return nil, nil, err
		}
	}
	return record, states, nil
}

// setHistory puts the states into the record as JSON written here. Given
// the states themselves, PocketBase encodes them with encoding/json/v2,
// which has no form for a time.Duration and stores null in their place.
func setHistory(record *core.Record, states []boardData) error {
	raw, err := json.Marshal(states)
	if err != nil {
		return err
	}
	record.Set("history", types.JSONRaw(raw))
	return nil
}

// update applies change to a board's data in one transaction. A change
// that returns an error is not kept. A kept change that is undoable, and
// that changed something, can be taken back with Undo.
func (s *Store) update(id string, kind Kind, undoable bool, change func(data *boardData, now time.Time) error) error {
	return s.app.RunInTransaction(func(tx core.App) error {
		board, err := tx.FindRecordById("boards", id)
		if err != nil || Kind(board.GetString("kind")) != kind {
			return errUnknownBoard
		}
		data, err := load(tx, board)
		if err != nil {
			return err
		}
		before, err := json.Marshal(data)
		if err != nil {
			return err
		}
		now := s.now()
		if err := change(&data, now); err != nil {
			return err
		}
		after, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if string(after) == string(before) {
			return nil
		}
		if undoable {
			record, states, err := history(tx, id)
			if err != nil {
				return err
			}
			var previous boardData
			if err := json.Unmarshal(before, &previous); err != nil {
				return err
			}
			states = append(states, previous)
			states = states[max(0, len(states)-maxUndo):]
			if err := setHistory(record, states); err != nil {
				return err
			}
			if err := tx.Save(record); err != nil {
				return err
			}
		}
		if err := write(tx, board, data); err != nil {
			return err
		}
		return keepBoard(tx, board, undoable || board.GetBool("can_undo"), now)
	})
}

// keepBoard saves a board's record after a change to the board. Every open
// page that shows a board reads it again when a board's record is saved,
// so a leaderboard's record, which holds none of its scores, is saved only
// when it has to say something new: whether there is a change to undo, and,
// at most once in touchEvery, that the board is in use.
func keepBoard(app core.App, board *core.Record, canUndo bool, now time.Time) error {
	save := Kind(board.GetString("kind")) == KindMatch
	if board.GetBool("can_undo") != canUndo {
		board.Set("can_undo", canUndo)
		save = true
	}
	if save || now.Sub(board.GetDateTime("used").Time()) > touchEvery {
		board.Set("used", date(now))
		save = true
	}
	if !save {
		return nil
	}
	return app.Save(board)
}

// Undo takes back the last change to a board's entries, or to a match's
// names, scores and period. It leaves a match's clock as it is: time that
// has run cannot be given back by restoring an old reading.
func (s *Store) Undo(id string, kind Kind) error {
	return s.app.RunInTransaction(func(tx core.App) error {
		board, err := tx.FindRecordById("boards", id)
		if err != nil || Kind(board.GetString("kind")) != kind {
			return errUnknownBoard
		}
		record, states, err := history(tx, id)
		if err != nil {
			return err
		}
		if len(states) == 0 {
			return errNothingToUndo
		}
		previous := states[len(states)-1]
		states = states[:len(states)-1]
		if previous.Match != nil {
			previous.Match.Clock = matchOf(board).Clock
		}
		if err := setHistory(record, states); err != nil {
			return err
		}
		if err := tx.Save(record); err != nil {
			return err
		}
		if err := write(tx, board, previous); err != nil {
			return err
		}
		return keepBoard(tx, board, len(states) > 0, s.now())
	})
}

// Leaderboard returns a leaderboard's entries, ranked, and whether it has
// a change to undo.
func (s *Store) Leaderboard(id string) (entries []Entry, canUndo, ok bool) {
	board, err := s.app.FindRecordById("boards", id)
	if err != nil || Kind(board.GetString("kind")) != KindLeaderboard {
		return nil, false, false
	}
	data, err := load(s.app, board)
	if err != nil {
		s.app.Logger().Error("could not read a board", "error", err)
		return nil, false, false
	}
	return rank(data.Entries), board.GetBool("can_undo"), true
}

func (s *Store) AddEntry(id, name string) error {
	return s.update(id, KindLeaderboard, true, func(b *boardData, _ time.Time) error {
		if len(b.Entries) >= maxEntries {
			return errBoardFull
		}
		b.Entries = append(b.Entries, Entry{ID: newID(), Name: name})
		return nil
	})
}

func (s *Store) Adjust(id, entryID string, delta int) error {
	return s.update(id, KindLeaderboard, true, func(b *boardData, _ time.Time) error {
		i := slices.IndexFunc(b.Entries, func(e Entry) bool { return e.ID == entryID })
		if i < 0 {
			return errUnknownEntry
		}
		b.Entries[i].Score = min(max(b.Entries[i].Score+delta, -maxScore), maxScore)
		return nil
	})
}

func (s *Store) RemoveEntry(id, entryID string) error {
	return s.update(id, KindLeaderboard, true, func(b *boardData, _ time.Time) error {
		i := slices.IndexFunc(b.Entries, func(e Entry) bool { return e.ID == entryID })
		if i < 0 {
			return errUnknownEntry
		}
		b.Entries = slices.Delete(b.Entries, i, i+1)
		return nil
	})
}

// Match returns a two-team board's match, the time it was read at, and
// whether it has a change to undo.
func (s *Store) Match(id string) (m Match, now time.Time, canUndo, ok bool) {
	board, err := s.app.FindRecordById("boards", id)
	if err != nil || Kind(board.GetString("kind")) != KindMatch {
		return Match{}, time.Time{}, false, false
	}
	return *matchOf(board), s.now(), board.GetBool("can_undo"), true
}

// UpdateMatch changes a match's names, scores or period. The change can be
// undone.
func (s *Store) UpdateMatch(id string, change func(m *Match, now time.Time) error) error {
	return s.update(id, KindMatch, true, func(b *boardData, now time.Time) error {
		return change(b.Match, now)
	})
}

// UpdateClock changes a match's clock. Clock changes are not undone.
func (s *Store) UpdateClock(id string, change func(c *Clock, now time.Time)) error {
	return s.update(id, KindMatch, false, func(b *boardData, now time.Time) error {
		change(&b.Match.Clock, now)
		return nil
	})
}

// EndingClocks returns, for each match whose clock is running towards
// zero, how long it has left.
func (s *Store) EndingClocks() (map[string]time.Duration, error) {
	running, err := s.app.FindRecordsByFilter("boards", "kind = 'match' && clock_started_ms > 0", "", 0, 0)
	if err != nil {
		return nil, err
	}
	now := s.now()
	ending := map[string]time.Duration{}
	for _, board := range running {
		if left, ok := matchOf(board).Clock.UntilEnd(now); ok {
			ending[board.Id] = left
		}
	}
	return ending, nil
}
