package scoreboard

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// openTestStore opens the boards kept in dir, as a server does at start.
func openTestStore(t testing.TB, dir string) *Store {
	t.Helper()
	a, _ := newTestApp(t, dir, Config{})
	return a.store
}

func newTestStore(t testing.TB) *Store {
	t.Helper()
	return openTestStore(t, t.TempDir())
}

// Leaderboard reads a leaderboard's entries, ranked, and whether it has a
// change to undo. The app has no such reader: its pages read the records.
func (s *Store) Leaderboard(id string) (entries []Entry, canUndo, ok bool) {
	board, err := findBoard(s.app, id, KindLeaderboard)
	if err != nil {
		return nil, false, false
	}
	data, err := readData(s.app, board)
	return rank(data.Entries), board.GetBool("can_undo"), err == nil
}

// Match reads a two-team board's match, the time it was read at, and
// whether it has a change to undo.
func (s *Store) Match(id string) (m Match, now time.Time, canUndo, ok bool) {
	board, err := findBoard(s.app, id, KindMatch)
	if err != nil {
		return Match{}, time.Time{}, false, false
	}
	return *matchOf(board), s.now(), board.GetBool("can_undo"), true
}

// entryID is the id of the entry with the given name.
func entryID(t testing.TB, s *Store, id, name string) string {
	t.Helper()
	entries, _, _ := s.Leaderboard(id)
	for _, e := range entries {
		if e.Name == name {
			return e.ID
		}
	}
	t.Fatalf("board %s has no entry %q", id, name)
	return ""
}

func createBoard(t testing.TB, s *Store, title string, kind Kind) (id, key string) {
	t.Helper()
	id, key, err := s.Create(title, kind)
	if err != nil {
		t.Fatal(err)
	}
	return id, key
}

func addEntries(t testing.TB, s *Store, id string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := s.AddEntry(id, name); err != nil {
			t.Fatal(err)
		}
	}
}

// standing is a leaderboard as "name score" lines, in order.
func standing(t *testing.T, s *Store, id string) string {
	t.Helper()
	entries, _, ok := s.Leaderboard(id)
	if !ok {
		t.Fatalf("no leaderboard %q", id)
	}
	var lines []string
	for _, e := range entries {
		lines = append(lines, e.Name+" "+string(rune('0'+e.Score)))
	}
	return strings.Join(lines, ", ")
}

func TestStore_EntriesAreRankedByScore(t *testing.T) {
	s := newTestStore(t)
	id, key := createBoard(t, s, "League", KindLeaderboard)
	addEntries(t, s, id, "Reds", "Blues", "Greens")
	if err := s.Adjust(id, entryID(t, s, id, "Greens"), 2); err != nil {
		t.Fatal(err)
	}
	if err := s.Adjust(id, entryID(t, s, id, "Blues"), 1); err != nil {
		t.Fatal(err)
	}
	if got, want := standing(t, s, id), "Greens 2, Blues 1, Reds 0"; got != want {
		t.Fatalf("standing = %q, want %q", got, want)
	}

	if _, operator, ok := s.Access(id, key); !ok || !operator {
		t.Error("the board's own key does not control it")
	}
	if info, operator, ok := s.Access(id, ""); !ok || operator || info.Title != "League" || info.Kind != KindLeaderboard {
		t.Errorf("access without a key: %+v, operator %v, ok %v", info, operator, ok)
	}
	if _, operator, _ := s.Access(id, key+"x"); operator {
		t.Error("a wrong key controls the board")
	}
	if _, _, ok := s.Access("nosuchboard", key); ok {
		t.Error("a board that does not exist was found")
	}
	if err := s.Adjust(id, "nosuchentry", 1); err != errUnknownEntry {
		t.Errorf("adjusting a missing entry: got %v, want %v", err, errUnknownEntry)
	}
}

func TestStore_BoardIsFullAtLimit(t *testing.T) {
	s := newTestStore(t)
	id, _ := createBoard(t, s, "Big", KindLeaderboard)
	for range maxEntries {
		addEntries(t, s, id, "x")
	}
	if err := s.AddEntry(id, "one too many"); err != errBoardFull {
		t.Errorf("got %v, want %v", err, errBoardFull)
	}
}

func TestStore_RemovedEntryIDIsNotReused(t *testing.T) {
	s := newTestStore(t)
	id, _ := createBoard(t, s, "League", KindLeaderboard)
	addEntries(t, s, id, "Reds", "Blues")
	reds := entryID(t, s, id, "Reds")
	if err := s.RemoveEntry(id, reds); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveEntry(id, reds); err != errUnknownEntry {
		t.Errorf("removing twice: got %v, want %v", err, errUnknownEntry)
	}
	addEntries(t, s, id, "Greens")
	greens := entryID(t, s, id, "Greens")
	entries, _, _ := s.Leaderboard(id)
	if len(entries) != 2 || greens == reds {
		t.Errorf("entries after remove and add: %+v, want two, and Greens with a new id", entries)
	}

	// Undoing the add and adding again gives a new id, not the undone one.
	if err := s.Undo(id, KindLeaderboard); err != nil {
		t.Fatal(err)
	}
	addEntries(t, s, id, "Yellows")
	entries, _, _ = s.Leaderboard(id)
	if len(entries) != 2 || entries[1].Name != "Yellows" || entries[1].ID == greens {
		t.Errorf("entries after undo and add: %+v, want Yellows with a new id", entries)
	}

	// Undoing a removal brings the entry back under its own id.
	if err := s.RemoveEntry(id, entryID(t, s, id, "Blues")); err != nil {
		t.Fatal(err)
	}
	blues := entries[0].ID
	if err := s.Undo(id, KindLeaderboard); err != nil {
		t.Fatal(err)
	}
	if got := entryID(t, s, id, "Blues"); got != blues {
		t.Errorf("after undoing its removal Blues has id %s, want %s", got, blues)
	}
}

func TestStore_EachKindKeepsToItsOwnData(t *testing.T) {
	s := newTestStore(t)
	league, _ := createBoard(t, s, "League", KindLeaderboard)
	match, _ := createBoard(t, s, "Final", KindMatch)

	if err := s.AddEntry(match, "Reds"); err != errUnknownBoard {
		t.Errorf("adding an entry to a two-team board: got %v, want %v", err, errUnknownBoard)
	}
	if _, _, _, ok := s.Match(league); ok {
		t.Error("a leaderboard has a match")
	}
	if _, _, ok := s.Leaderboard(match); ok {
		t.Error("a two-team board has entries")
	}
	if err := s.UpdateMatch(league, func(*Match, time.Time) error { return nil }); err != errUnknownBoard {
		t.Errorf("updating the match of a leaderboard: got %v, want %v", err, errUnknownBoard)
	}
	if err := s.Undo(league, KindMatch); err != errUnknownBoard {
		t.Errorf("undoing a leaderboard as a match: got %v, want %v", err, errUnknownBoard)
	}
}

func TestStore_UpdateMatchKeepsNothingOnError(t *testing.T) {
	s := newTestStore(t)
	id, _ := createBoard(t, s, "Final", KindMatch)
	failed := errors.New("no")
	err := s.UpdateMatch(id, func(m *Match, _ time.Time) error {
		m.Home.Score = 5
		return failed
	})
	if err != failed {
		t.Fatalf("got %v, want %v", err, failed)
	}
	m, _, canUndo, ok := s.Match(id)
	if !ok || canUndo || m.Home.Score != 0 {
		t.Errorf("after a failed change: home score %d, can undo %v, ok %v", m.Home.Score, canUndo, ok)
	}
	if m.Home.Name != "Home" || m.Away.Name != "Away" || m.Period != 1 || m.Clock.Length != defaultClockLength {
		t.Errorf("a new match is %+v", m)
	}
}

func TestStore_UndoTakesChangesBackInOrder(t *testing.T) {
	s := newTestStore(t)
	id, _ := createBoard(t, s, "League", KindLeaderboard)
	if _, canUndo, _ := s.Leaderboard(id); canUndo {
		t.Error("a new board has something to undo")
	}
	if err := s.Undo(id, KindLeaderboard); err != errNothingToUndo {
		t.Errorf("undo on a new board: got %v, want %v", err, errNothingToUndo)
	}

	addEntries(t, s, id, "Reds", "Blues")
	for _, change := range []func() error{
		func() error { return s.Adjust(id, entryID(t, s, id, "Blues"), 3) },
		func() error { return s.RemoveEntry(id, entryID(t, s, id, "Reds")) },
	} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"Blues 3, Reds 0", "Reds 0, Blues 0", "Reds 0", ""} {
		if _, canUndo, _ := s.Leaderboard(id); !canUndo {
			t.Fatalf("nothing to undo before reaching %q", want)
		}
		if err := s.Undo(id, KindLeaderboard); err != nil {
			t.Fatal(err)
		}
		if got := standing(t, s, id); got != want {
			t.Fatalf("after undo the standing is %q, want %q", got, want)
		}
	}
	if _, canUndo, _ := s.Leaderboard(id); canUndo {
		t.Error("something is left to undo after undoing every change")
	}
}

func TestStore_UndoGoesBackAtMostMaxUndoChanges(t *testing.T) {
	s := newTestStore(t)
	id, _ := createBoard(t, s, "League", KindLeaderboard)
	addEntries(t, s, id, "Reds")
	reds := entryID(t, s, id, "Reds")
	for range maxUndo + 5 {
		if err := s.Adjust(id, reds, 1); err != nil {
			t.Fatal(err)
		}
	}
	undone := 0
	for s.Undo(id, KindLeaderboard) == nil {
		undone++
	}
	entries, _, _ := s.Leaderboard(id)
	if undone != maxUndo || entries[0].Score != 5 {
		t.Errorf("undid %d changes down to a score of %d, want %d changes down to 5", undone, entries[0].Score, maxUndo)
	}
}

func TestStore_UndoLeavesTheClockAlone(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	id, _ := createBoard(t, s, "Final", KindMatch)

	score := func(m *Match, _ time.Time) error { m.Home.Score++; return nil }
	if err := s.UpdateMatch(id, score); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateClock(id, func(c *Clock, now time.Time) { *c = c.Started(now) }); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateMatch(id, score); err != nil {
		t.Fatal(err)
	}

	// A change that changes nothing leaves nothing to undo.
	if err := s.UpdateMatch(id, func(m *Match, _ time.Time) error { m.Away.Score = max(m.Away.Score-1, 0); return nil }); err != nil {
		t.Fatal(err)
	}

	now = now.Add(time.Minute)
	if err := s.Undo(id, KindMatch); err != nil {
		t.Fatal(err)
	}
	m, at, canUndo, _ := s.Match(id)
	if m.Home.Score != 1 || !canUndo {
		t.Errorf("after one undo: home score %d, can undo %v; want 1, true", m.Home.Score, canUndo)
	}
	if !m.Clock.Running(at) || m.Clock.Text(at) != "09:00" {
		t.Errorf("after undo the clock: running %v, reads %q; want running at 09:00", m.Clock.Running(at), m.Clock.Text(at))
	}
	if err := s.Undo(id, KindMatch); err != nil {
		t.Fatal(err)
	}
	if err := s.Undo(id, KindMatch); err != errNothingToUndo {
		t.Errorf("a third undo: got %v, want %v: starting the clock is not undone", err, errNothingToUndo)
	}
	if m, at, _, _ := s.Match(id); m.Home.Score != 0 || !m.Clock.Running(at) {
		t.Errorf("after every undo: home score %d, clock running %v; want 0, true", m.Home.Score, m.Clock.Running(at))
	}
}

func TestStore_BoardsOutliveTheProcess(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	first := openTestStore(t, dir)
	first.now = func() time.Time { return now }
	league, leagueKey := createBoard(t, first, "League", KindLeaderboard)
	addEntries(t, first, league, "Reds", "Blues")
	if err := first.Adjust(league, entryID(t, first, league, "Blues"), 4); err != nil {
		t.Fatal(err)
	}
	match, _ := createBoard(t, first, "Final", KindMatch)
	stopped, _ := createBoard(t, first, "Friendly", KindMatch)
	if err := first.UpdateClock(match, func(c *Clock, now time.Time) { *c = c.Started(now) }); err != nil {
		t.Fatal(err)
	}
	if err := first.app.ResetBootstrapState(); err != nil {
		t.Fatal(err)
	}

	read := 0
	err := filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		read++
		if strings.Contains(string(raw), leagueKey) {
			t.Errorf("%s holds a control key in the clear", filepath.Base(file))
		}
		return nil
	})
	if err != nil || read == 0 {
		t.Fatalf("read %d files of the data directory: %v", read, err)
	}

	now = now.Add(4 * time.Minute)
	second := openTestStore(t, dir)
	second.now = func() time.Time { return now }
	if got, want := standing(t, second, league), "Blues 4, Reds 0"; got != want {
		t.Errorf("after reopening the standing is %q, want %q", got, want)
	}
	if _, operator, ok := second.Access(league, leagueKey); !ok || !operator {
		t.Error("after reopening the control key no longer works")
	}
	if _, canUndo, _ := second.Leaderboard(league); !canUndo {
		t.Error("after reopening there is nothing to undo")
	}
	if m, at, _, _ := second.Match(match); !m.Clock.Running(at) || m.Clock.Text(at) != "06:00" {
		t.Errorf("after reopening the clock: running %v, reads %q; want running at 06:00", m.Clock.Running(at), m.Clock.Text(at))
	}
	ending, err := second.EndingClocks()
	if err != nil {
		t.Fatal(err)
	}
	if len(ending) != 1 || ending[match] != 6*time.Minute {
		t.Errorf("ending clocks: %v, want only %s with 6m0s left (not %s)", ending, match, stopped)
	}
}

func TestStore_UnusedBoardsAreDeleted(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	day := 24 * time.Hour

	idle, _ := createBoard(t, s, "Idle", KindLeaderboard)
	changed, _ := createBoard(t, s, "Changed", KindLeaderboard)
	opened, _ := createBoard(t, s, "Opened", KindMatch)
	addEntries(t, s, idle, "Reds")

	now = now.Add(20 * day)
	addEntries(t, s, changed, "Blues")
	s.Touch(opened)
	if info, _, _ := s.Access(opened, ""); !info.ActiveAt.Equal(now) {
		t.Errorf("an opened board was last used at %v, want %v", info.ActiveAt, now)
	}

	now = now.Add(11 * day)
	n, err := s.DeleteExpired()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("deleted %d boards, want 1", n)
	}
	if _, _, ok := s.Access(idle, ""); ok {
		t.Error("a board unused for 31 days is still there")
	}
	for _, id := range []string{changed, opened} {
		if _, _, ok := s.Access(id, ""); !ok {
			t.Errorf("board %s, used 11 days ago, was deleted", id)
		}
	}
	for _, collection := range []string{"keys", "entries"} {
		if left, err := s.app.FindFirstRecordByData(collection, "board", idle); err == nil {
			t.Errorf("a deleted board left a record in %s: %s", collection, left.Id)
		}
	}
}
