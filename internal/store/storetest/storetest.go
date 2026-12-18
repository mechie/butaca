// Package storetest seeds a library with imported history, the way the
// Keep import (a one-off migration, since retired) left it, for the demo
// library and tests.
package storetest

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/rank"
	"github.com/mechie/butaca/internal/store"
)

// ImportedWork is a custom work with what the lists said in
// works.metadata.keep, and an entry whose source_ref is
// keep:work:<Hints.Key>, which queues it for matching
// (store.QueueImportMatches).
type ImportedWork struct {
	store.NewEntry
	Hints        store.ImportHints
	Notes        string
	Passes       []ImportedPass
	Plays        []store.PlayInput
	Recommenders []string
}

// ImportedPass is a pass on the work, or on its Season (by number).
type ImportedPass struct {
	Season int
	store.PassInput
}

//go:embed testdata/imported.json
var example []byte

// AddExample adds the example imported history (testdata/imported.json)
// to the user's library.
func AddExample(ctx context.Context, s *store.Store, userID int64) error {
	_, err := AddJSON(ctx, s, userID, example)
	return err
}

// AddJSON adds a JSON list of ImportedWork to the user's library and
// returns how many it added.
func AddJSON(ctx context.Context, s *store.Store, userID int64, b []byte) (int, error) {
	var works []ImportedWork
	if err := json.Unmarshal(b, &works); err != nil {
		return 0, err
	}
	for _, w := range works {
		if _, err := Add(ctx, s, userID, w); err != nil {
			return 0, fmt.Errorf("%s: %w", w.Title, err)
		}
	}
	return len(works), nil
}

// Add adds w to the user's library and returns its entry. The work's
// series (Hints.Series) becomes one of the user's collections, with the
// work at its place in it.
func Add(ctx context.Context, s *store.Store, userID int64, w ImportedWork) (int64, error) {
	if w.ReleaseDate == "" && w.Hints.Year > 0 {
		// A year the schema can't hold stays only a hint.
		w.ReleaseDate, _ = fuzzy.Parse(strconv.Itoa(w.Hints.Year))
	}
	entryID, workID, err := insert(ctx, s.DB, userID, w)
	if err != nil {
		return 0, err
	}
	if w.Hints.Series != "" {
		cid, err := s.CollectionByName(ctx, userID, w.Hints.Series, "series")
		if err != nil {
			return 0, err
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO collection_works (collection_id, work_id, position)
			VALUES (?1, ?2, coalesce(?3, (SELECT coalesce(max(position), 0) + 1 FROM collection_works WHERE collection_id = ?1)))`,
			cid, workID, positive(int(w.Hints.SeriesIndex))); err != nil {
			return 0, err
		}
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

// insert writes the work, its seasons and the entry as the import did, in
// one go: the hints, source_ref and notes are there from the start, so
// the entry's history shows no later edit.
func insert(ctx context.Context, d *sql.DB, userID int64, w ImportedWork) (entryID, workID int64, err error) {
	hints, err := json.Marshal(map[string]store.ImportHints{"keep": w.Hints})
	if err != nil {
		return 0, 0, err
	}
	ids := []byte("{}")
	if len(w.ExternalIDs) > 0 {
		if ids, err = json.Marshal(w.ExternalIDs); err != nil {
			return 0, 0, err
		}
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `INSERT INTO works (type, title, original_title, release_date, external_ids, metadata, is_custom, created_by)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?) RETURNING id`,
		w.Type, w.Title, null(w.OriginalTitle), w.ReleaseDate.Null(), string(ids), string(hints), userID).Scan(&workID)
	if err != nil {
		return 0, 0, err
	}
	for n := 1; n <= w.Seasons; n++ {
		if _, err := tx.ExecContext(ctx, `INSERT INTO works (type, title, parent_id, sort_index, is_custom, created_by)
			VALUES ('show', ?, ?, ?, 1, ?)`, w.Title+" S"+strconv.Itoa(n), workID, n, userID); err != nil {
			return 0, 0, err
		}
	}
	var key any
	if w.Backlog {
		var last string
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(backlog_rank), '') FROM library_entries
			WHERE user_id = ? AND in_backlog = 1 AND deleted_at IS NULL`, userID).Scan(&last); err != nil {
			return 0, 0, err
		}
		if key, err = rank.Between(last, ""); err != nil {
			return 0, 0, err
		}
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO library_entries (user_id, work_id, in_backlog, backlog_rank, source_ref, notes)
		VALUES (?, ?, ?, ?, ?, ?) RETURNING id`,
		userID, workID, w.Backlog, key, "keep:work:"+w.Hints.Key, null(w.Notes)).Scan(&entryID)
	if err != nil {
		return 0, 0, err
	}
	return entryID, workID, tx.Commit()
}

func positive(n int) any {
	if n <= 0 {
		return nil
	}
	return n
}

func null(s string) any {
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return s
}
