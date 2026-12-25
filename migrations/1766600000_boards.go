// Package migrations holds the schema: PocketBase runs each migration once,
// in file name order, when the app starts.
package migrations

import (
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	m "ganigeorgiev.com/pocketbase/pocketbase/migrations"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
)

func init() {
	m.Register(func(app core.App) error {
		// Anyone who has a board's link can read it. Nobody writes through a
		// rule: the scorekeeper's page checks the key in Go and writes there.
		anyone := types.Pointer("")

		boards := core.NewBaseCollection("boards")
		boards.ListRule, boards.ViewRule = anyone, anyone
		boards.Fields.Add(
			&core.SelectField{Name: "kind", Required: true, MaxSelect: 1, Values: []string{"leaderboard", "match"}},
			&core.TextField{Name: "title", Max: 60},
			&core.BoolField{Name: "can_undo"},
			&core.TextField{Name: "home_name", Max: 40},
			&core.NumberField{Name: "home_score", OnlyInt: true},
			&core.TextField{Name: "away_name", Max: 40},
			&core.NumberField{Name: "away_score", OnlyInt: true},
			&core.NumberField{Name: "period", OnlyInt: true},
			&core.NumberField{Name: "clock_length_ms", OnlyInt: true},
			&core.BoolField{Name: "clock_count_up"},
			&core.NumberField{Name: "clock_elapsed_ms", OnlyInt: true},
			// clock_started_ms is the Unix time in milliseconds at which a
			// running clock was started, and 0 while the clock is stopped.
			&core.NumberField{Name: "clock_started_ms", OnlyInt: true},
			&core.DateField{Name: "used"},
		)
		boards.AddIndex("boards_used", false, "used", "")
		if err := app.Save(boards); err != nil {
			return err
		}

		entries := core.NewBaseCollection("entries")
		entries.ListRule, entries.ViewRule = anyone, anyone
		entries.Fields.Add(
			&core.RelationField{Name: "board", CollectionId: boards.Id, MaxSelect: 1, Required: true, CascadeDelete: true},
			&core.TextField{Name: "name", Required: true, Max: 40},
			&core.NumberField{Name: "score", OnlyInt: true},
			// rank is the place shown beside the entry. Equal scores share
			// a place, so it is not the entry's position in the list.
			&core.NumberField{Name: "rank", OnlyInt: true},
			// position is the entry's place in the order of adding, which
			// decides the order of entries with the same score.
			&core.NumberField{Name: "position", OnlyInt: true},
		)
		entries.AddIndex("entries_board", false, "board", "")
		if err := app.Save(entries); err != nil {
			return err
		}

		// keys holds what only the server reads: the hash of each board's
		// scorekeeper key, and the earlier states that Undo goes back to.
		// It has no rules, so no page and no API call can read it.
		keys := core.NewBaseCollection("keys")
		keys.Fields.Add(
			&core.RelationField{Name: "board", CollectionId: boards.Id, MaxSelect: 1, Required: true, CascadeDelete: true},
			&core.TextField{Name: "hash", Required: true},
			&core.JSONField{Name: "history", MaxSize: 1 << 20},
		)
		keys.AddIndex("keys_board", true, "board", "")
		return app.Save(keys)
	}, func(app core.App) error {
		for _, name := range []string{"keys", "entries", "boards"} {
			col, err := app.FindCollectionByNameOrId(name)
			if err != nil {
				return err
			}
			if err := app.Delete(col); err != nil {
				return err
			}
		}
		return nil
	})
}
