package scoreboard

import (
	"bytes"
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
)

const (
	// boardLifetime is how long a board is kept after it was last changed
	// or opened.
	boardLifetime = 30 * 24 * time.Hour
	// touchEvery is how stale a board's last-use time may be before opening
	// its page writes a new one.
	touchEvery = 24 * time.Hour
)

var (
	errUnknownBoard = errors.New("unknown board")
	errUnknownEntry = errors.New("unknown entry")
	errBoardFull    = errors.New("this board is full")
)

// Store changes boards. The pages read a board's records themselves, live,
// so a write here is all it takes to update every open page.
type Store struct {
	app core.App
	now func() time.Time
}

func NewStore(app core.App) *Store {
	return &Store{app: app, now: time.Now}
}

// Create makes a board and returns its public id and its secret control
// key. Only a hash of the key is stored.
func (s *Store) Create(title string, kind Kind) (id, key string, err error) {
	key = strings.ToLower(rand.Text())
	err = s.app.RunInTransaction(func(tx core.App) error {
		board, err := newRecord(tx, "boards")
		if err != nil {
			return err
		}
		board.Set("kind", string(kind))
		board.Set("title", title)
		board.Set("used", date(s.now()))
		if kind == KindMatch {
			setMatch(board, newMatch())
		}
		if err := tx.Save(board); err != nil {
			return err
		}
		id = board.Id

		secret, err := newRecord(tx, "keys")
		if err != nil {
			return err
		}
		secret.Set("board", id)
		secret.Set("hash", hashKey(key))
		return tx.Save(secret)
	})
	if err != nil {
		return "", "", fmt.Errorf("create board: %w", err)
	}
	return id, key, nil
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// Access looks a board up and reports whether key is its control key. An
// empty key asks only for the board.
func (s *Store) Access(id, key string) (info BoardInfo, mayChange, found bool) {
	board, err := s.app.FindRecordById("boards", id)
	if err != nil {
		return BoardInfo{}, false, false
	}
	info = infoOf(board)
	if key == "" {
		return info, false, true
	}
	secret, err := secretsOf(s.app, id)
	if err != nil {
		s.app.Logger().Error("could not read a board's key", "error", err)
		return info, false, true
	}
	mayChange = subtle.ConstantTimeCompare([]byte(secret.GetString("hash")), []byte(hashKey(key))) == 1
	return info, mayChange, true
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

func (s *Store) AddEntry(id, name string) error {
	return s.update(id, KindLeaderboard, true, func(b *boardData, _ time.Time) error {
		if len(b.Entries) >= maxEntries {
			return errBoardFull
		}
		b.Entries = append(b.Entries, Entry{ID: newID(), Name: name})
		return nil
	})
}

// Adjust adds delta to an entry's score.
func (s *Store) Adjust(id, entryID string, delta int) error {
	return s.updateEntry(id, entryID, func(b *boardData, i int) {
		b.Entries[i].Score = min(max(b.Entries[i].Score+delta, -maxScore), maxScore)
	})
}

func (s *Store) RemoveEntry(id, entryID string) error {
	return s.updateEntry(id, entryID, func(b *boardData, i int) {
		b.Entries = slices.Delete(b.Entries, i, i+1)
	})
}

func (s *Store) updateEntry(id, entryID string, change func(b *boardData, i int)) error {
	return s.update(id, KindLeaderboard, true, func(b *boardData, _ time.Time) error {
		i := slices.IndexFunc(b.Entries, func(e Entry) bool { return e.ID == entryID })
		if i < 0 {
			return errUnknownEntry
		}
		change(b, i)
		return nil
	})
}

// UpdateMatch changes a match's names, scores or period.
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

// update applies change to a board's data in one transaction. A change that
// returns an error is not kept. One that is undoable, and that changed
// something, can be taken back with Undo.
func (s *Store) update(id string, kind Kind, undoable bool, change func(b *boardData, now time.Time) error) error {
	return s.app.RunInTransaction(func(tx core.App) error {
		board, err := findBoard(tx, id, kind)
		if err != nil {
			return err
		}
		data, err := readData(tx, board)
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
		if bytes.Equal(before, after) {
			return nil
		}
		if undoable {
			if err := remember(tx, id, before); err != nil {
				return err
			}
		}
		if err := writeData(tx, board, data); err != nil {
			return err
		}
		return saveBoard(tx, board, undoable || board.GetBool("can_undo"), now)
	})
}

// TimeLeft is how long a board's clock has left. It reports false when the
// clock is not running towards zero.
func (s *Store) TimeLeft(id string) (time.Duration, bool) {
	board, err := findBoard(s.app, id, KindMatch)
	if err != nil {
		return 0, false
	}
	return matchOf(board).Clock.UntilEnd(s.now())
}

// EndingClocks returns, for each match whose clock is running towards zero,
// how long it has left.
func (s *Store) EndingClocks() (map[string]time.Duration, error) {
	running, err := s.app.FindRecordsByFilter("boards", "kind = 'match' && clock_started_ms > 0", "", 0, 0)
	if err != nil {
		return nil, err
	}
	now := s.now()
	ending := map[string]time.Duration{}
	for _, board := range running {
		if left, counting := matchOf(board).Clock.UntilEnd(now); counting {
			ending[board.Id] = left
		}
	}
	return ending, nil
}
