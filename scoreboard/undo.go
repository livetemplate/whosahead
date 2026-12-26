package scoreboard

import (
	"encoding/json"
	"errors"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

// maxUndo is how many changes back a board can be undone.
const maxUndo = 20

var errNothingToUndo = errors.New("there is nothing to undo")

// Undo takes back the last change to a board's entries, or to a match's
// names, scores and period. It leaves a match's clock as it is: time that
// has run cannot be given back by restoring an old reading.
func (s *Store) Undo(id string, kind Kind) error {
	return s.app.RunInTransaction(func(tx core.App) error {
		board, err := findBoard(tx, id, kind)
		if err != nil {
			return err
		}
		secrets, states, err := history(tx, id)
		if err != nil {
			return err
		}
		if len(states) == 0 {
			return errNothingToUndo
		}
		last := len(states) - 1
		var previous boardData
		if err := json.Unmarshal(states[last], &previous); err != nil {
			return err
		}
		if previous.Match != nil {
			previous.Match.Clock = matchOf(board).Clock
		}
		if err := saveHistory(tx, secrets, states[:last]); err != nil {
			return err
		}
		if err := writeData(tx, board, previous); err != nil {
			return err
		}
		return saveBoard(tx, board, last > 0, s.now())
	})
}

// remember adds a board's state, a boardData as JSON, to those that Undo
// goes back to.
func remember(app core.App, boardID string, state json.RawMessage) error {
	secrets, states, err := history(app, boardID)
	if err != nil {
		return err
	}
	states = append(states, state)
	return saveHistory(app, secrets, states[max(0, len(states)-maxUndo):])
}

// history reads a board's earlier states, the oldest first, and the record
// that holds them.
func history(app core.App, boardID string) (*core.Record, []json.RawMessage, error) {
	secrets, err := secretsOf(app, boardID)
	if err != nil {
		return nil, nil, err
	}
	var states []json.RawMessage
	if raw, _ := secrets.GetRaw("history").(types.JSONRaw); len(raw) > 0 {
		if err := json.Unmarshal(raw, &states); err != nil {
			return nil, nil, err
		}
	}
	return secrets, states, nil
}

func saveHistory(app core.App, secrets *core.Record, states []json.RawMessage) error {
	raw, err := json.Marshal(states)
	if err != nil {
		return err
	}
	secrets.Set("history", types.JSONRaw(raw))
	return app.Save(secrets)
}
