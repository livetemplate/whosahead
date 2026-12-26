package scoreboard

import "slices"

const (
	maxEntries = 100
	// maxScore bounds an entry's score in both directions.
	maxScore = 999_999
)

// Entry is a team or a player on a leaderboard.
type Entry struct {
	ID    string
	Name  string
	Score int
	Rank  int `json:"-"`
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
