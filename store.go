package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	maxEntries = 100
	boardIDLen = 10
	// maxUndo is how many changes back a board can be undone.
	maxUndo = 20
	// boardLifetime is how long a board is kept after it was last changed
	// or opened.
	boardLifetime = 30 * 24 * time.Hour
	// touchEvery is how stale a board's last-use time may be before opening
	// its page writes a new one.
	touchEvery = 24 * time.Hour

	schemaVersion = 1
	schema        = `
CREATE TABLE IF NOT EXISTS boards (
	id         TEXT PRIMARY KEY,
	key_hash   BLOB NOT NULL,
	title      TEXT NOT NULL,
	kind       TEXT NOT NULL,
	data       TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	active_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS boards_active_at ON boards (active_at);
CREATE TABLE IF NOT EXISTS history (
	seq      INTEGER PRIMARY KEY AUTOINCREMENT,
	board_id TEXT NOT NULL REFERENCES boards (id) ON DELETE CASCADE,
	data     TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS history_board ON history (board_id, seq);`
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

// leaderboardData is a leaderboard as stored. NextID only grows, so an
// entry's id is never given to another entry.
type leaderboardData struct {
	Entries []Entry
	NextID  int
}

// Store keeps boards in a SQLite database.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// OpenStore opens the database at path, creating it if it is missing.
func OpenStore(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection: SQLite has one writer anyway, and a board's reads are
	// far cheaper than waiting on a lock.
	db.SetMaxOpenConns(1)
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if version != 0 && version != schemaVersion {
		_ = db.Close()
		return nil, fmt.Errorf("open %s: schema version %d, this program reads version %d", path, version, schemaVersion)
	}
	if _, err := db.Exec(schema + fmt.Sprintf("; PRAGMA user_version = %d", schemaVersion)); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("prepare %s: %w", path, err)
	}
	return &Store{db: db, now: time.Now}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Ping reports whether the database answers.
func (s *Store) Ping() error {
	var one int
	return s.db.QueryRow(`SELECT 1`).Scan(&one)
}

func hashKey(key string) []byte {
	sum := sha256.Sum256([]byte(key))
	return sum[:]
}

// Create makes a board and returns its public id and its secret control
// key. Only a hash of the key is stored.
func (s *Store) Create(title string, kind Kind) (id, key string, err error) {
	var data any = leaderboardData{NextID: 1}
	if kind == KindMatch {
		data = newMatch()
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return "", "", err
	}
	id = strings.ToLower(rand.Text())[:boardIDLen]
	key = strings.ToLower(rand.Text())
	now := s.now().Unix()
	_, err = s.db.Exec(`INSERT INTO boards (id, key_hash, title, kind, data, created_at, active_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, hashKey(key), title, string(kind), string(raw), now, now)
	if err != nil {
		return "", "", fmt.Errorf("create board: %w", err)
	}
	return id, key, nil
}

// Access looks a board up and reports whether key is its control key. An
// empty key asks only for the board.
func (s *Store) Access(id, key string) (info BoardInfo, operator, ok bool) {
	var kind string
	var keyHash []byte
	var activeAt int64
	err := s.db.QueryRow(`SELECT title, kind, key_hash, active_at FROM boards WHERE id = ?`, id).Scan(&info.Title, &kind, &keyHash, &activeAt)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Error("could not read a board", "error", err)
		}
		return BoardInfo{}, false, false
	}
	info.ID, info.Kind, info.ActiveAt = id, Kind(kind), time.Unix(activeAt, 0)
	operator = key != "" && subtle.ConstantTimeCompare(keyHash, hashKey(key)) == 1
	return info, operator, true
}

// Touch records that a board was opened, so that it is kept.
func (s *Store) Touch(id string) {
	if _, err := s.db.Exec(`UPDATE boards SET active_at = ? WHERE id = ?`, s.now().Unix(), id); err != nil {
		slog.Error("could not record that a board was opened", "error", err)
	}
}

// DeleteExpired deletes the boards not used for boardLifetime and reports
// how many there were.
func (s *Store) DeleteExpired() (int64, error) {
	res, err := s.db.Exec(`DELETE FROM boards WHERE active_at < ?`, s.now().Add(-boardLifetime).Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// read loads a board's data and whether it has a change to undo.
func read[T any](s *Store, id string, kind Kind) (data T, canUndo, ok bool) {
	var raw string
	err := s.db.QueryRow(`SELECT data, EXISTS (SELECT 1 FROM history WHERE board_id = boards.id) FROM boards WHERE id = ? AND kind = ?`,
		id, string(kind)).Scan(&raw, &canUndo)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &data)
	}
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Error("could not read a board", "error", err)
		}
		return data, false, false
	}
	return data, canUndo, true
}

// update applies change to a board's data in one transaction. A change
// that returns an error is not kept. A kept change that is undoable, and
// that changed something, can be taken back with undo.
func update[T any](s *Store, id string, kind Kind, undoable bool, change func(data *T, now time.Time) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var before string
	err = tx.QueryRow(`SELECT data FROM boards WHERE id = ? AND kind = ?`, id, string(kind)).Scan(&before)
	if errors.Is(err, sql.ErrNoRows) {
		return errUnknownBoard
	}
	if err != nil {
		return err
	}
	var data T
	if err := json.Unmarshal([]byte(before), &data); err != nil {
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
	if string(after) == before {
		return nil
	}
	if undoable {
		if _, err := tx.Exec(`INSERT INTO history (board_id, data) VALUES (?, ?)`, id, before); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM history WHERE board_id = ? AND seq NOT IN (SELECT seq FROM history WHERE board_id = ? ORDER BY seq DESC LIMIT ?)`,
			id, id, maxUndo); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE boards SET data = ?, active_at = ? WHERE id = ?`, string(after), now.Unix(), id); err != nil {
		return err
	}
	return tx.Commit()
}

// undo takes back a board's last undoable change. restore builds the data
// to keep from the current data and the data before that change.
func undo[T any](s *Store, id string, kind Kind, restore func(current, previous T) T) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var seq int64
	var rawCurrent, rawPrevious string
	err = tx.QueryRow(`SELECT h.seq, h.data, b.data FROM history h JOIN boards b ON b.id = h.board_id
		WHERE b.id = ? AND b.kind = ? ORDER BY h.seq DESC LIMIT 1`, id, string(kind)).Scan(&seq, &rawPrevious, &rawCurrent)
	if errors.Is(err, sql.ErrNoRows) {
		return errNothingToUndo
	}
	if err != nil {
		return err
	}
	var current, previous T
	if err := json.Unmarshal([]byte(rawCurrent), &current); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(rawPrevious), &previous); err != nil {
		return err
	}
	restored, err := json.Marshal(restore(current, previous))
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE boards SET data = ?, active_at = ? WHERE id = ?`, string(restored), s.now().Unix(), id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM history WHERE seq = ?`, seq); err != nil {
		return err
	}
	return tx.Commit()
}

// Undo takes back the last change to a board's entries, or to a match's
// names, scores and period. It leaves a match's clock as it is.
func (s *Store) Undo(id string, kind Kind) error {
	if kind == KindMatch {
		return undo(s, id, kind, func(current, previous Match) Match {
			previous.Clock = current.Clock
			return previous
		})
	}
	return undo(s, id, kind, func(current, previous leaderboardData) leaderboardData {
		previous.NextID = current.NextID
		return previous
	})
}

// Leaderboard returns a leaderboard's entries, ranked, and whether it has
// a change to undo.
func (s *Store) Leaderboard(id string) (entries []Entry, canUndo, ok bool) {
	data, canUndo, ok := read[leaderboardData](s, id, KindLeaderboard)
	return rank(data.Entries), canUndo, ok
}

func (s *Store) AddEntry(id, name string) error {
	return update(s, id, KindLeaderboard, true, func(b *leaderboardData, _ time.Time) error {
		if len(b.Entries) >= maxEntries {
			return errBoardFull
		}
		b.Entries = append(b.Entries, Entry{ID: b.NextID, Name: name})
		b.NextID++
		return nil
	})
}

func (s *Store) Adjust(id string, entryID, delta int) error {
	return update(s, id, KindLeaderboard, true, func(b *leaderboardData, _ time.Time) error {
		i := slices.IndexFunc(b.Entries, func(e Entry) bool { return e.ID == entryID })
		if i < 0 {
			return errUnknownEntry
		}
		b.Entries[i].Score += delta
		return nil
	})
}

func (s *Store) RemoveEntry(id string, entryID int) error {
	return update(s, id, KindLeaderboard, true, func(b *leaderboardData, _ time.Time) error {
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
	m, canUndo, ok = read[Match](s, id, KindMatch)
	return m, s.now(), canUndo, ok
}

// UpdateMatch changes a match's names, scores or period. The change can be
// undone.
func (s *Store) UpdateMatch(id string, change func(m *Match, now time.Time) error) error {
	return update(s, id, KindMatch, true, change)
}

// UpdateClock changes a match's clock. Clock changes are not undone: time
// that has run cannot be given back by restoring an old reading.
func (s *Store) UpdateClock(id string, change func(c *Clock, now time.Time)) error {
	return update(s, id, KindMatch, false, func(m *Match, now time.Time) error {
		change(&m.Clock, now)
		return nil
	})
}

// EndingClocks returns, for each match whose clock is running towards
// zero, how long it has left.
func (s *Store) EndingClocks() (map[string]time.Duration, error) {
	rows, err := s.db.Query(`SELECT id, data FROM boards WHERE kind = ?`, string(KindMatch))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	now := s.now()
	ending := map[string]time.Duration{}
	for rows.Next() {
		var id, raw string
		var m Match
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, err
		}
		if left, ok := m.Clock.UntilEnd(now); ok {
			ending[id] = left
		}
	}
	return ending, rows.Err()
}
