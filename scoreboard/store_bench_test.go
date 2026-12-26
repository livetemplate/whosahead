package scoreboard

import (
	"fmt"
	"testing"
)

// BenchmarkScoreChange measures one stored score change, with its undo
// record.
func BenchmarkScoreChange(b *testing.B) {
	s := newTestStore(b)
	id, _ := createBoard(b, s, "League", KindLeaderboard)
	for i := range 20 {
		addEntries(b, s, id, fmt.Sprintf("Team %d", i))
	}
	first := entryID(b, s, id, "Team 0")
	for b.Loop() {
		if err := s.Adjust(id, first, 1); err != nil {
			b.Fatal(err)
		}
	}
}
