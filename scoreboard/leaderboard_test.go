package scoreboard

import "testing"

func TestAssignRanks_EqualScoresShareAPlace(t *testing.T) {
	for _, tc := range []struct {
		scores []int
		want   []int
	}{
		{nil, nil},
		{[]int{7}, []int{1}},
		{[]int{0, 0, 0}, []int{1, 1, 1}},
		{[]int{9, 5, 5, 2}, []int{1, 2, 2, 4}},
		{[]int{9, 9, 5, 5, 5, 1}, []int{1, 1, 3, 3, 3, 6}},
		{[]int{3, 2, 1, -4}, []int{1, 2, 3, 4}},
	} {
		entries := make([]Entry, len(tc.scores))
		for i, score := range tc.scores {
			entries[i].Score = score
		}
		assignRanks(entries)
		for i, want := range tc.want {
			if entries[i].Rank != want {
				t.Errorf("scores %v: place %d is %d, want %d", tc.scores, i, entries[i].Rank, want)
			}
		}
	}
}
