package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

// CatalogWork is a work from a metadata provider, ready to store.
type CatalogWork struct {
	Type          string
	Title         string
	OriginalTitle string
	ReleaseDate   fuzzy.Date
	Source        string         // the provider whose ID identifies it, e.g. "tmdb"
	ExternalIDs   map[string]any // must include ExternalIDs[Source]
	Metadata      json.RawMessage
	Seasons       []CatalogSeason
	// Titles in other languages, by locale (works.titles); nil leaves the
	// stored ones as they are.
	Titles map[string]string
}

// CatalogFrom is the work a source fetched, ready to store as typ.
func CatalogFrom(typ, source string, w *provider.Work) CatalogWork {
	cw := CatalogWork{
		Type: typ, Title: w.Title, OriginalTitle: w.OriginalTitle, ReleaseDate: w.ReleaseDate,
		Source: source, ExternalIDs: w.ExternalIDs, Metadata: w.Raw, Titles: w.Titles,
	}
	for _, se := range w.Seasons {
		cw.Seasons = append(cw.Seasons, CatalogSeason{
			Number: se.Number, Title: se.Title, ReleaseDate: se.ReleaseDate, ExternalIDs: se.ExternalIDs,
		})
	}
	return cw
}

// titlesJSON is w.Titles for works.titles: nil (leave as is) when there
// are none to store, else a JSON object of those that differ from the
// title.
func (w CatalogWork) titlesJSON() (any, error) {
	if w.Titles == nil {
		return nil, nil
	}
	keep := map[string]string{}
	for loc, t := range w.Titles {
		if t != "" && t != w.Title {
			keep[loc] = t
		}
	}
	b, err := json.Marshal(keep)
	return string(b), err
}

// titlesPatch is w.Titles as a JSON merge patch for works.titles: nil
// (leave as is) when there are none, else a language's new title, or null
// to drop one that is now the same as the title. A language left out or
// sent empty keeps its stored title.
func (w CatalogWork) titlesPatch() (any, error) {
	if w.Titles == nil {
		return nil, nil
	}
	patch := map[string]any{}
	for loc, t := range w.Titles {
		switch t {
		case "":
		case w.Title:
			patch[loc] = nil
		default:
			patch[loc] = t
		}
	}
	b, err := json.Marshal(patch)
	return string(b), err
}

// CatalogSeason is one season of a provider show.
type CatalogSeason struct {
	Number      int
	Title       string
	ReleaseDate fuzzy.Date
	ExternalIDs map[string]any
}

// Added says what AddFromCatalog did.
type Added struct {
	EntryID int64
	WorkID  int64
	Seasons []int64 // the show's season works, by number
	Season  int64   // for a season-keyed source: the season whose ID was picked
	Existed bool    // the user already had this work
	Created bool    // the work is new to the catalog
}

// AddFromCatalog adds a provider work to the user's library. The work
// itself is shared: if any user already added the same provider ID, that
// work is reused (and seasons missing from it are added).
func (s *Store) AddFromCatalog(ctx context.Context, userID int64, w CatalogWork, backlog bool) (Added, error) {
	var a Added
	if err := w.complete(); err != nil {
		return a, err
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		if a.WorkID, a.Created, err = catalogWork(ctx, tx, w); err != nil {
			return err
		}
		for _, se := range w.Seasons {
			id, err := ensureSeason(ctx, tx, a.WorkID, se)
			if err != nil {
				return err
			}
			a.Seasons = append(a.Seasons, id)
		}
		if seasonKeyed[w.Source] && w.Type == "show" {
			err := tx.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id = ? AND deleted_at IS NULL AND CAST(external_ids ->> ? AS TEXT) = ?
				ORDER BY id LIMIT 1`, a.WorkID, "$."+w.Source, w.sourceID()).Scan(&a.Season)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		err = tx.QueryRowContext(ctx, `SELECT id FROM library_entries WHERE user_id = ? AND work_id = ? AND deleted_at IS NULL`,
			userID, a.WorkID).Scan(&a.EntryID)
		if err == nil {
			a.Existed = true
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var key any
		if backlog {
			k, err := backlogKeyAtEnd(ctx, tx, userID)
			if err != nil {
				return err
			}
			key = k
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO library_entries (user_id, work_id, in_backlog, backlog_rank) VALUES (?, ?, ?, ?)`,
			userID, a.WorkID, boolInt(backlog), key)
		if err != nil {
			return err
		}
		a.EntryID, err = res.LastInsertId()
		return err
	})
	return a, err
}

func (w CatalogWork) complete() error {
	if !slices.Contains(WorkTypes, w.Type) || w.Title == "" || w.Source == "" || w.ExternalIDs[w.Source] == nil {
		return fmt.Errorf("catalog work incomplete: %+v", w)
	}
	return nil
}

func (w CatalogWork) sourceID() string { return fmt.Sprint(w.ExternalIDs[w.Source]) }

// catalogWork finds the live provider work w is, or adds it (created).
// Custom works stay per add, even with a provider ID kept (a
// BoardGameGeek link added by hand). Seasons are left to the caller.
func catalogWork(ctx context.Context, tx *sql.Tx, w CatalogWork) (id int64, created bool, err error) {
	ids, err := json.Marshal(w.ExternalIDs)
	if err != nil {
		return 0, false, err
	}
	titles, err := w.titlesJSON()
	if err != nil {
		return 0, false, err
	}
	srcID := w.sourceID()
	err = tx.QueryRowContext(ctx, `SELECT id FROM works
		WHERE type = ? AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0 AND CAST(external_ids ->> ? AS TEXT) = ?
		ORDER BY id LIMIT 1`, w.Type, "$."+w.Source, srcID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) && seasonKeyed[w.Source] {
		// Maybe a later season of a show already here.
		err = tx.QueryRowContext(ctx, `SELECT p.id FROM works s JOIN works p ON p.id = s.parent_id
			WHERE p.type = ? AND p.deleted_at IS NULL AND p.is_custom = 0 AND s.deleted_at IS NULL AND CAST(s.external_ids ->> ? AS TEXT) = ?
			ORDER BY p.id LIMIT 1`, w.Type, "$."+w.Source, srcID).Scan(&id)
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		res, err := tx.ExecContext(ctx, `INSERT INTO works (type, title, original_title, release_date, external_ids, metadata, metadata_at, titles, is_custom)
			VALUES (?, ?, ?, ?, ?, ?, CASE WHEN ? IS NOT NULL THEN `+nowSQL+` END, ?, 0)`,
			w.Type, w.Title, nullString(w.OriginalTitle), w.ReleaseDate.Null(), string(ids), nullJSON(w.Metadata), nullJSON(w.Metadata), titles)
		if err != nil {
			return 0, false, err
		}
		id, err = res.LastInsertId()
		return id, true, err
	case err != nil:
		return 0, false, err
	}
	// Already in the catalog: fill what it never had (a series entry
	// added before anyone fetched it has no snapshot).
	_, err = tx.ExecContext(ctx, `UPDATE works SET titles = coalesce(titles, ?),
		metadata = coalesce(metadata, ?), metadata_at = CASE WHEN metadata IS NULL AND ? IS NOT NULL THEN `+nowSQL+` ELSE metadata_at END
		WHERE id = ? AND (titles IS NULL AND ? IS NOT NULL OR metadata IS NULL AND ? IS NOT NULL)`,
		titles, nullJSON(w.Metadata), nullJSON(w.Metadata), id, titles, nullJSON(w.Metadata))
	return id, false, err
}

// ensureSeason returns the show's season with this number, creating it.
func ensureSeason(ctx context.Context, tx *sql.Tx, showID int64, se CatalogSeason) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id = ? AND sort_index = ? AND deleted_at IS NULL ORDER BY id LIMIT 1`,
		showID, se.Number).Scan(&id)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	ids := []byte("{}")
	if se.ExternalIDs != nil {
		if ids, err = json.Marshal(se.ExternalIDs); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO works (type, title, parent_id, sort_index, release_date, external_ids, is_custom)
		VALUES ('show', ?, ?, ?, ?, ?, 0)`, se.Title, showID, se.Number, se.ReleaseDate.Null(), string(ids))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func nullJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

// SetCover records a work's downloaded cover file, returning the one it
// replaces ("" if none) so the caller can delete it.
func (s *Store) SetCover(ctx context.Context, workID int64, file string) (string, error) {
	var old string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT coalesce(cover_path, '') FROM works WHERE id = ?`, workID).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE works SET cover_path = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(file), workID)
		return err
	})
	if old == file {
		old = ""
	}
	return old, err
}

// SetCustomCover sets the cover file of the user's entry's work, which
// must be one of their custom works ("" for none). It returns the file it
// replaces, if any, for the caller to delete.
func (s *Store) SetCustomCover(ctx context.Context, userID, entryID int64, file string) (string, error) {
	var old string
	var workID int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT w.id, coalesce(w.cover_path, '') FROM library_entries e JOIN works w ON w.id = e.work_id
			WHERE e.id = ? AND e.user_id = ? AND e.deleted_at IS NULL AND w.is_custom = 1`, entryID, userID).Scan(&workID, &old)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE works SET cover_path = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(file), workID)
		return err
	})
	if old == file {
		old = ""
	}
	return old, err
}

// CoverVisible says whether the user may see a cover: it belongs to the
// work (or a season of the work) of one of their live entries, or to a
// work in a shared collection they can see (visibleCollection), whose
// works they're shown anyway. Every page that shows a cover shows one of
// those.
func (s *Store) CoverVisible(ctx context.Context, userID int64, file string) (bool, error) {
	var ok bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM works w
		WHERE w.cover_path = ?2 AND w.deleted_at IS NULL AND (
			EXISTS (SELECT 1 FROM library_entries e WHERE e.work_id = coalesce(w.parent_id, w.id) AND e.user_id = ?1 AND e.deleted_at IS NULL)
			OR EXISTS (SELECT 1 FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
				WHERE cw.work_id = w.id AND c.user_id IS NULL AND c.deleted_at IS NULL AND `+visibleCollection+`)))`, userID, file).Scan(&ok)
	return ok, err
}

// CatalogEntry returns the user's live entry for a provider work, if any:
// to mark search results already in the library. For a season-keyed
// source, a show holding the ID as a season counts, and so does a work
// linked to the ID (works.links: an AniList anime show for its TMDB ID).
// The work's own ID wins over a link.
func (s *Store) CatalogEntry(ctx context.Context, userID int64, typ, source, id string) (int64, error) {
	var entryID int64
	err := s.DB.QueryRowContext(ctx, `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND w.type = ?2 AND w.parent_id IS NULL
		AND (CAST(w.external_ids ->> ?3 AS TEXT) = ?4 OR (?5 AND w.id IN (SELECT parent_id FROM works
			WHERE parent_id IS NOT NULL AND deleted_at IS NULL AND CAST(external_ids ->> ?3 AS TEXT) = ?4))
			OR EXISTS (SELECT 1 FROM json_each(w.links, ?3) WHERE CAST(value AS TEXT) = ?4))
		ORDER BY EXISTS (SELECT 1 FROM json_each(w.links, ?3) WHERE CAST(value AS TEXT) = ?4), e.id
		LIMIT 1`, userID, typ, "$."+source, id, seasonKeyed[source]).Scan(&entryID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return entryID, err
}

// WorkRef names a provider work for background jobs.
type WorkRef struct {
	ID       int64
	Type     string
	SourceID string // the work's ID at the provider
	Cover    string // current cover file, if any
}

// ProviderWorks returns the live, top-level works from source whose
// metadata was fetched before cutoff (or never).
func (s *Store) ProviderWorks(ctx context.Context, source string, cutoff time.Time) ([]WorkRef, error) {
	return queryList(ctx, s.DB, func(r scanner) (WorkRef, error) {
		var w WorkRef
		return w, r.Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	}, `SELECT id, type, CAST(external_ids ->> ? AS TEXT), coalesce(cover_path, '') FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND external_ids ->> ? IS NOT NULL
		AND metadata IS NOT NULL AND (metadata_at IS NULL OR metadata_at < ?)
		ORDER BY metadata_at, id`, "$."+source, "$."+source, cutoff.UTC().Format(tsLayout))
}

// TMDBShowsToRefresh returns the TMDB shows due a fetch for new seasons,
// stalest first: those still in production whose snapshot is older than
// airing, and ended ones in someone's library older than ended (a
// cancelled show can be revived).
func (s *Store) TMDBShowsToRefresh(ctx context.Context, airing, ended time.Time) ([]WorkRef, error) {
	return queryList(ctx, s.DB, func(r scanner) (WorkRef, error) {
		var w WorkRef
		return w, r.Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	}, `SELECT id, type, CAST(external_ids ->> '$.tmdb' AS TEXT), coalesce(cover_path, '') FROM works w
		WHERE type = 'show' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.tmdb' IS NOT NULL AND metadata IS NOT NULL
		AND CASE WHEN metadata ->> '$.in_production' = 1
				OR metadata ->> '$.status' IN ('Returning Series', 'In Production', 'Planned', 'Pilot')
			THEN metadata_at IS NULL OR metadata_at < ?
			ELSE (metadata_at IS NULL OR metadata_at < ?) AND EXISTS (SELECT 1 FROM library_entries e
				WHERE e.work_id = w.id AND e.deleted_at IS NULL) END
		ORDER BY metadata_at, id`, airing.UTC().Format(tsLayout), ended.UTC().Format(tsLayout))
}

func (s *Store) Work(ctx context.Context, id int64, source string) (WorkRef, error) {
	var w WorkRef
	err := s.DB.QueryRowContext(ctx, `SELECT id, type, coalesce(CAST(external_ids ->> ? AS TEXT), ''), coalesce(cover_path, '')
		FROM works WHERE id = ? AND deleted_at IS NULL`, "$."+source, id).Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNotFound
	}
	return w, err
}

// RefreshWork stores newly fetched provider data for a work: titles
// (other languages' too, when w has them), release date, IDs (merged),
// the snapshot, new seasons and its seasons' dates. What the provider sent empty or
// left out keeps the stored value (keepMerge), down to each language's
// title and each field of the snapshot. Seasons that went away are kept:
// passes may point at them.
func (s *Store) RefreshWork(ctx context.Context, workID int64, w CatalogWork) error {
	if w.Title == "" {
		return fmt.Errorf("refresh of work %d: no title", workID)
	}
	ids, err := json.Marshal(w.ExternalIDs)
	if err != nil {
		return err
	}
	titles, err := w.titlesPatch()
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var old sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT metadata FROM works WHERE id = ? AND is_custom = 0`, workID).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		metadata := keepMerge(json.RawMessage(old.String), w.Metadata)
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE works SET title = ?, original_title = coalesce(?, original_title),
			release_date = coalesce(?, release_date), external_ids = json_patch(external_ids, ?),
			metadata = ?, metadata_at = `+nowSQL+`,
			titles = CASE WHEN ?6 IS NULL THEN titles ELSE json_patch(coalesce(titles, '{}'), ?6) END, updated_at = `+nowSQL+`
			WHERE id = ? AND is_custom = 0`,
			w.Title, nullString(w.OriginalTitle), w.ReleaseDate.Null(), string(ids), nullJSON(metadata), titles, workID)); err != nil {
			return err
		}
		for _, se := range w.Seasons {
			id, err := ensureSeason(ctx, tx, workID, se)
			if err != nil {
				return err
			}
			srcID, ok := se.ExternalIDs[w.Source]
			if !ok || se.ReleaseDate == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE works SET release_date = ?1, updated_at = `+nowSQL+`
				WHERE id = ?2 AND is_custom = 0 AND CAST(external_ids ->> ?3 AS TEXT) = ?4 AND release_date IS NOT ?1`,
				string(se.ReleaseDate), id, "$."+w.Source, fmt.Sprint(srcID)); err != nil {
				return err
			}
		}
		return nil
	})
}

// DropProviderData forgets a work's provider snapshot, cover and titles
// in other languages (when it can't be refreshed in time, under TMDB's
// terms). Its title, IDs and every bit of user data stay.
func (s *Store) DropProviderData(ctx context.Context, workID int64) error {
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE works SET metadata = NULL, metadata_at = NULL, cover_path = NULL,
		titles = NULL, updated_at = `+nowSQL+` WHERE id = ?`, workID))
}

// UnrecordedOpenLibraryWorks returns live, top-level Open Library works
// whose snapshot is only the search (fetched before Fetch kept the work's
// record, which holds the description), oldest first, at most limit: for
// the refresh's backfill.
func (s *Store) UnrecordedOpenLibraryWorks(ctx context.Context, limit int) ([]WorkRef, error) {
	return queryList(ctx, s.DB, func(r scanner) (WorkRef, error) {
		var w WorkRef
		return w, r.Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	}, `SELECT id, type, external_ids ->> '$.openlibrary', coalesce(cover_path, '') FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.openlibrary' IS NOT NULL AND metadata IS NOT NULL AND metadata -> '$.work' IS NULL
		ORDER BY id LIMIT ?`, limit)
}

// UntitledTMDBWorks returns live, top-level TMDB works with a snapshot
// but no titles in other languages yet (added before they were fetched),
// oldest first, at most limit: for the refresh's backfill. It doesn't
// select by age, unlike ProviderWorks, whose works past the age limit
// are dropped.
func (s *Store) UntitledTMDBWorks(ctx context.Context, limit int) ([]WorkRef, error) {
	return queryList(ctx, s.DB, func(r scanner) (WorkRef, error) {
		var w WorkRef
		return w, r.Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	}, `SELECT id, type, CAST(external_ids ->> '$.tmdb' AS TEXT), coalesce(cover_path, '') FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.tmdb' IS NOT NULL AND metadata IS NOT NULL AND titles IS NULL
		ORDER BY id LIMIT ?`, limit)
}
