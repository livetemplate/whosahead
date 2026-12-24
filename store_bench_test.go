package main

import (
	"fmt"
	"path/filepath"
	"testing"
)

// BenchmarkRenderReads measures the two reads one page render makes: who
// may see the board, and what is on it. A change to a board costs this once
// for every page that shows it.
func BenchmarkRenderReads(b *testing.B) {
	s, err := OpenStore(filepath.Join(b.TempDir(), "boards.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	id, _, err := s.Create("League", KindLeaderboard)
	if err != nil {
		b.Fatal(err)
	}
	for i := range 20 {
		if err := s.AddEntry(id, fmt.Sprintf("Team %d", i)); err != nil {
			b.Fatal(err)
		}
	}
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, _, ok := s.Access(id, ""); !ok {
				b.Fatal("board not found")
			}
			if _, _, ok := s.Leaderboard(id); !ok {
				b.Fatal("leaderboard not found")
			}
		}
	})
}

// BenchmarkScoreChange measures one stored score change, with its undo
// record.
func BenchmarkScoreChange(b *testing.B) {
	s, err := OpenStore(filepath.Join(b.TempDir(), "boards.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	id, _, err := s.Create("League", KindLeaderboard)
	if err != nil {
		b.Fatal(err)
	}
	for i := range 20 {
		if err := s.AddEntry(id, fmt.Sprintf("Team %d", i)); err != nil {
			b.Fatal(err)
		}
	}
	for b.Loop() {
		if err := s.Adjust(id, 1, 1); err != nil {
			b.Fatal(err)
		}
	}
}
