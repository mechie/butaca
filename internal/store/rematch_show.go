package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/mechie/butaca/internal/fuzzy"
)

// A show fixed onto another (RematchEntry) takes what's logged on its
// seasons along. Where their numbers don't tell which season of the other
// each is, or the user has the other one too, they say first: with the
// seasons of a merge (EntriesMerge) onto a show that no entry has yet
// (RematchSeasons), or by merging the two (MergeMatchedPreview).

// ensureSeasons gives a show in the catalog the provider's seasons it lacks.
func ensureSeasons(ctx context.Context, tx *sql.Tx, work int64, seasons []CatalogSeason) error {
	for _, se := range seasons {
		if _, err := ensureSeason(ctx, tx, work, se); err != nil {
			return err
		}
	}
	return nil
}

// RematchSeasonsPreview is what RematchSeasons would do, with seasons
// going where the user says (MergeEntriesPreview): From is the entry, and
// Keep source's show sourceID, which MatchEntry put in the catalog, with
// the user's entry for it, if they have one by now (this one, if it has
// moved), and nothing else then, as the two merge. It asks about every
// season with something logged, as what's missing when MatchEntry said to
// ask may be there now, with its number: the user hasn't said yes to
// anything yet. ErrNotFound: there's no such show.
func (s *Store) RematchSeasonsPreview(ctx context.Context, userID, entryID int64, source, sourceID string, seasons map[int64]int64) (EntriesMerge, error) {
	var m EntriesMerge
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		e, err := s.Entry(ctx, userID, entryID)
		if err != nil {
			return err
		}
		if e.Work.IsCustom || e.Work.Type != "show" {
			return ErrNotFound
		}
		other, err := s.OtherEntry(ctx, userID, entryID, "show", source, sourceID)
		if err != nil {
			return err
		}
		if other != 0 {
			m.From = e
			m.Keep, err = s.Entry(ctx, userID, other)
			return err
		}
		// The work may have merged into another show of its chain since.
		work, err := foundWork(ctx, tx, "show", source, sourceID)
		if err != nil {
			return err
		}
		m, err = s.rematchPreview(ctx, tx, userID, e, work, seasons)
		m.Ask = len(m.Seasons) > 0
		return err
	})
	return m, err
}

func (s *Store) rematchPreview(ctx context.Context, tx *sql.Tx, userID int64, e Entry, work int64, seasons map[int64]int64) (EntriesMerge, error) {
	m := EntriesMerge{From: e}
	other, err := liveEntry(ctx, tx, userID, work)
	if err == nil {
		m.Keep, err = s.Entry(ctx, userID, other)
	} else if errors.Is(err, ErrNotFound) {
		m.Keep.Work, m.Keep.Seasons, err = s.providerShow(ctx, work)
	}
	if err != nil || m.Keep.ID == e.ID {
		return m, err
	}
	if m.FromPasses, err = s.Passes(ctx, userID, e.ID); err != nil {
		return m, err
	}
	m.Seasons, m.Ask = m.seasons(seasons)
	return m, nil
}

// providerShow is a provider's show as it is in the catalog, with its
// seasons, for a user without an entry for it.
func (s *Store) providerShow(ctx context.Context, id int64) (Work, []Work, error) {
	w := Work{ID: id, Type: "show"}
	var date, ids string
	err := s.q(ctx).QueryRowContext(ctx, `SELECT w.title, coalesce(w.original_title, ''), coalesce(`+localTitle(ctx, "w")+`, ''), coalesce(w.release_date, ''),
		coalesce(w.cover_path, ''), w.external_ids FROM works w WHERE w.id = ? AND w.type = 'show' AND w.is_custom = 0 AND w.deleted_at IS NULL`, id).
		Scan(&w.Title, &w.OriginalTitle, &w.LocalTitle, &date, &w.CoverPath, &ids)
	if err != nil {
		return w, nil, notFound(err)
	}
	w.ReleaseDate = fuzzy.Date(date)
	if err := json.Unmarshal([]byte(ids), &w.ExternalIDs); err != nil {
		return w, nil, err
	}
	seasons, err := s.seasons(ctx, id)
	return w, seasons, err
}

// RematchSeasons moves the user's entry for a show onto source's show
// sourceID, as RematchEntry does, with what's logged on its seasons going
// where the user says: in.Seasons and in.KeepSeasons, as the page asked. A
// ValidationError: it isn't what the page showed.
func (s *Store) RematchSeasons(ctx context.Context, userID, entryID int64, source, sourceID string, in MergeChoices) (Rematched, error) {
	var res Rematched
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		m, err := s.RematchSeasonsPreview(ctx, userID, entryID, source, sourceID, in.Seasons)
		if err != nil {
			return err
		}
		if m.Keep.ID != 0 || !m.Ask || !m.seasonsSaid(in) {
			return errMergeChanged
		}
		if err := moveSeasons(ctx, tx, m); err != nil {
			return err
		}
		res.WorkID = m.Keep.Work.ID
		if err := entryOnto(ctx, tx, entryID, res.WorkID); err != nil {
			return err
		}
		return workMoved(ctx, tx, userID, m.From.Work.ID, res.WorkID, source, sourceID)
	})
	return res, err
}
