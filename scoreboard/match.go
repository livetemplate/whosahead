package scoreboard

import "errors"

const maxPeriod = 99

var errUnknownTeam = errors.New("unknown team")

type Team struct {
	Name  string
	Score int
}

// Match is the state of a two-team board.
type Match struct {
	Home   Team
	Away   Team
	Period int
	Clock  Clock
}

func newMatch() *Match {
	return &Match{
		Home:   Team{Name: "Home"},
		Away:   Team{Name: "Away"},
		Period: 1,
		Clock:  Clock{Length: defaultClockLength},
	}
}

func (m *Match) team(side string) (*Team, error) {
	switch side {
	case "home":
		return &m.Home, nil
	case "away":
		return &m.Away, nil
	}
	return nil, errUnknownTeam
}
