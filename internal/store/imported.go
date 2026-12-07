package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/mechie/butaca/internal/fuzzy"
)

// ImportedWork is a work as the Keep import (a one-off migration, since
// retired) left it: a custom work with what the lists said in
// works.metadata.keep, and an entry whose source_ref is
// keep:work:<Hints.Key>, which queues it for matching
// (QueueImportMatches). The demo library and tests seed imported history
// with it.
type ImportedWork struct {
	NewEntry
	Hints        KeepHints
	Notes        string
	Passes       []ImportedPass
	Plays        []PlayInput
	Recommenders []string
}

// ImportedPass is a pass on the work, or on its Season (by number).
type ImportedPass struct {
	Season int
	PassInput
}

// AddImported adds w to the user's library and returns its entry. The
// work's series (Hints.Series) becomes one of the user's collections,
// with the work at its place in it.
func (s *Store) AddImported(ctx context.Context, userID int64, w ImportedWork) (int64, error) {
	if w.ReleaseDate == "" && w.Hints.Year > 0 {
		w.ReleaseDate = fuzzy.Date(strconv.Itoa(w.Hints.Year))
	}
	hints, err := json.Marshal(map[string]KeepHints{"keep": w.Hints})
	if err != nil {
		return 0, err
	}
	entryID, err := s.addEntry(ctx, userID, w.NewEntry, string(hints), "keep:work:"+w.Hints.Key, w.Notes)
	if err != nil {
		return 0, err
	}
	var workID int64
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if workID, _, err = entryWork(ctx, tx, userID, entryID); err != nil || w.Hints.Series == "" {
			return err
		}
		cid, err := collectionByName(ctx, tx, userID, w.Hints.Series, "series")
		if err != nil {
			return err
		}
		return addToCollection(ctx, tx, cid, workID, int(w.Hints.SeriesIndex))
	})
	if err != nil {
		return 0, err
	}
	for _, p := range w.Passes {
		if p.Season > 0 {
			if err := s.DB.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index = ? AND deleted_at IS NULL`,
				workID, p.Season).Scan(&p.SeasonID); err != nil {
				return 0, fmt.Errorf("season %d: %w", p.Season, err)
			}
		}
		if _, err := s.AddPass(ctx, userID, entryID, p.PassInput); err != nil {
			return 0, err
		}
	}
	for _, p := range w.Plays {
		if _, err := s.AddPlay(ctx, userID, entryID, p); err != nil {
			return 0, err
		}
	}
	for _, name := range w.Recommenders {
		if err := s.AddRecommendation(ctx, userID, entryID, name, "", "", ""); err != nil {
			return 0, err
		}
	}
	return entryID, nil
}
