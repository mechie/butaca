package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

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

// CatalogFrom is the work a source fetched, ready to store as typ. Its
// titles are trimmed here, so a title of spaces alone is none.
func CatalogFrom(typ, source string, w *provider.Work) CatalogWork {
	cw := CatalogWork{
		Type: typ, Title: strings.TrimSpace(w.Title), OriginalTitle: strings.TrimSpace(w.OriginalTitle), ReleaseDate: w.ReleaseDate,
		Source: source, ExternalIDs: w.ExternalIDs, Metadata: w.Raw,
	}
	if w.Titles != nil {
		cw.Titles = make(map[string]string, len(w.Titles))
		for loc, t := range w.Titles {
			cw.Titles[loc] = strings.TrimSpace(t)
		}
	}
	for _, se := range w.Seasons {
		cw.Seasons = append(cw.Seasons, CatalogSeason{
			Number: se.Number, Title: strings.TrimSpace(se.Title), ReleaseDate: se.ReleaseDate, ExternalIDs: se.ExternalIDs,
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
		a.EntryID, a.Existed, err = ensureEntry(ctx, tx, userID, a.WorkID, backlog)
		return err
	})
	return a, err
}

// liveEntry returns the user's live entry for a work, or ErrNotFound.
func liveEntry(ctx context.Context, q querier, userID, workID int64) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM library_entries WHERE user_id = ? AND work_id = ? AND deleted_at IS NULL`,
		userID, workID).Scan(&id)
	return id, notFound(err)
}

// ensureEntry returns the user's live entry for a work (existed), or adds
// one, at the bottom of the backlog if asked.
func ensureEntry(ctx context.Context, tx *sql.Tx, userID, workID int64, backlog bool) (id int64, existed bool, err error) {
	id, err = liveEntry(ctx, tx, userID, workID)
	if !errors.Is(err, ErrNotFound) {
		return id, err == nil, err
	}
	var key any
	if backlog {
		if key, err = backlogKeyAtEnd(ctx, tx, userID); err != nil {
			return 0, false, err
		}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO library_entries (user_id, work_id, in_backlog, backlog_rank) VALUES (?, ?, ?, ?)`,
		userID, workID, boolInt(backlog), key)
	if err != nil {
		return 0, false, err
	}
	if id, err = res.LastInsertId(); err != nil || !backlog {
		return id, false, err
	}
	return id, false, playForLater(ctx, tx, userID, id)
}

// ErrIncomplete is a provider work that lacks what a work needs: its
// type, title or ID.
var ErrIncomplete = errors.New("catalog work incomplete")

func (w CatalogWork) complete() error {
	if !slices.Contains(WorkTypes, w.Type) {
		return fmt.Errorf("%w: %+v", ErrIncomplete, w)
	}
	return w.identified()
}

// identified says whether w names a provider work: a title, and its ID
// at its source. Its type may be left to the work it updates.
func (w CatalogWork) identified() error {
	if w.Title == "" || w.Source == "" || w.ExternalIDs[w.Source] == nil {
		return fmt.Errorf("%w: %+v", ErrIncomplete, w)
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
	id, err = providerWork(ctx, tx, w.Type, w.Source, srcID)
	if errors.Is(err, sql.ErrNoRows) && seasonKeyed[w.Source] {
		// Maybe a later season of a show already here.
		id, err = showOfSeason(ctx, tx, w.Type, w.Source, srcID)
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
	return id, false, fillGaps(ctx, tx, id, w, titles)
}

// fillGaps gives catalog work id what it never had from w, its titles
// (as JSON) and metadata: a series entry added before anyone fetched it
// has no snapshot.
func fillGaps(ctx context.Context, tx *sql.Tx, id int64, w CatalogWork, titles any) error {
	_, err := tx.ExecContext(ctx, `UPDATE works SET titles = coalesce(titles, ?),
		metadata = coalesce(metadata, ?), metadata_at = CASE WHEN metadata IS NULL AND ? IS NOT NULL THEN `+nowSQL+` ELSE metadata_at END
		WHERE id = ? AND (titles IS NULL AND ? IS NOT NULL OR metadata IS NULL AND ? IS NOT NULL)`,
		titles, nullJSON(w.Metadata), nullJSON(w.Metadata), id, titles, nullJSON(w.Metadata))
	return err
}

// providerWork returns the live top-level provider work of type typ with
// this ID at source, or sql.ErrNoRows.
func providerWork(ctx context.Context, tx *sql.Tx, typ, source, srcID string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM works
		WHERE type = ? AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0 AND CAST(external_ids ->> ? AS TEXT) = ?
		ORDER BY id LIMIT 1`, typ, "$."+source, srcID).Scan(&id)
	return id, err
}

// showOfSeason returns the live provider show that has the season with this
// ID at source, or sql.ErrNoRows.
func showOfSeason(ctx context.Context, tx *sql.Tx, typ, source, srcID string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT p.id FROM works s JOIN works p ON p.id = s.parent_id
		WHERE p.type = ? AND p.deleted_at IS NULL AND p.is_custom = 0 AND s.deleted_at IS NULL AND CAST(s.external_ids ->> ? AS TEXT) = ?
		ORDER BY p.id LIMIT 1`, typ, "$."+source, srcID).Scan(&id)
	return id, err
}

// ensureSeason returns the show's season with this number (the
// provider's, where an older database also has a custom one), creating
// it.
func ensureSeason(ctx context.Context, tx *sql.Tx, showID int64, se CatalogSeason) (int64, error) {
	ids := []byte("{}")
	if se.ExternalIDs != nil {
		var err error
		if ids, err = json.Marshal(se.ExternalIDs); err != nil {
			return 0, err
		}
	}
	var id int64
	var custom bool
	err := tx.QueryRowContext(ctx, `SELECT id, is_custom FROM works WHERE parent_id = ? AND sort_index = ? AND deleted_at IS NULL ORDER BY is_custom, id LIMIT 1`,
		showID, se.Number).Scan(&id, &custom)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return 0, err
	case !custom:
		return id, nil
	default:
		// A season added by hand (or with an import) before the
		// provider had it: it becomes the provider's, as accepting does.
		_, err = tx.ExecContext(ctx, `UPDATE works SET is_custom = 0, title = ?, release_date = ?,
			external_ids = json_patch(external_ids, ?), updated_at = `+nowSQL+` WHERE id = ?`,
			se.title(), se.ReleaseDate.Null(), string(ids), id)
		return id, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO works (type, title, parent_id, sort_index, release_date, external_ids, is_custom)
		VALUES ('show', ?, ?, ?, ?, ?, 0)`, se.title(), showID, se.Number, se.ReleaseDate.Null(), string(ids))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// title is the season's name, or, sent without one, its number as TMDB
// names seasons by default ("Season 2"): every path that writes a
// provider season's title takes it from here.
func (se CatalogSeason) title() string {
	if strings.TrimSpace(se.Title) == "" {
		return "Season " + strconv.Itoa(se.Number)
	}
	return se.Title
}

func nullJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

// CatalogRef names a work at a provider: its source and its ID there.
type CatalogRef struct{ Source, ID string }

// CatalogEntry returns the user's live entry for a provider work, if any;
// see CatalogEntries.
func (s *Store) CatalogEntry(ctx context.Context, userID int64, typ, source, id string) (int64, error) {
	ids, err := s.CatalogEntries(ctx, userID, typ, []CatalogRef{{source, id}})
	if err != nil {
		return 0, err
	}
	return ids[0], nil
}

// CatalogEntries returns the user's live entry of type typ for each
// provider work in refs, or 0: to mark search results already in the
// library. For a season-keyed source, a show holding the ID as a season
// counts, and so does a work linked to the ID (works.links: an AniList
// anime show for its TMDB ID). A work found by its own ID wins over one
// that is also linked to it, then the oldest entry.
func (s *Store) CatalogEntries(ctx context.Context, userID int64, typ string, refs []CatalogRef) ([]int64, error) {
	out := make([]int64, len(refs))
	if len(refs) == 0 {
		return out, nil
	}
	type ref struct {
		Source   string `json:"s"`
		ID       string `json:"i"`
		Seasonal bool   `json:"k"`
	}
	in := make([]ref, len(refs))
	for i, r := range refs {
		in[i] = ref{r.Source, r.ID, seasonKeyed[r.Source]}
	}
	b, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	type hit struct {
		k     int
		entry int64
	}
	hits, err := queryList(ctx, s.q(ctx), func(r scanner) (hit, error) {
		var h hit
		return h, r.Scan(&h.k, &h.entry)
	}, catalogEntriesSQL, userID, string(b), typ)
	if err != nil {
		return nil, err
	}
	for _, h := range hits {
		out[h.k] = h.entry
	}
	return out, nil
}

// catalogEntriesSQL reads each of the user's works of the type once per
// source asked for: its own ID, its live seasons' (season-keyed sources)
// and its links, each looked up among the refs. CROSS JOIN keeps that
// order.
const catalogEntriesSQL = `WITH c AS MATERIALIZED (SELECT key AS k, value ->> 's' AS src, value ->> 'i' AS id FROM json_each(?2)),
	srcs AS MATERIALIZED (SELECT value ->> 's' AS src, '$.' || (value ->> 's') AS path, max(value ->> 'k') AS seasonal
		FROM json_each(?2) GROUP BY 1),
	hits AS (
		SELECT c.k, e.id AS entry, 0 AS linked
		FROM srcs CROSS JOIN library_entries e CROSS JOIN works w CROSS JOIN c
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND w.id = e.work_id AND w.type = ?3 AND w.parent_id IS NULL
			AND c.src = srcs.src AND c.id = CAST(w.external_ids ->> srcs.path AS TEXT)
		UNION ALL
		SELECT c.k, e.id, 0
		FROM srcs CROSS JOIN library_entries e CROSS JOIN works w CROSS JOIN works se CROSS JOIN c
		WHERE srcs.seasonal AND e.user_id = ?1 AND e.deleted_at IS NULL AND w.id = e.work_id AND w.type = ?3 AND w.parent_id IS NULL
			AND se.parent_id = w.id AND se.deleted_at IS NULL
			AND c.src = srcs.src AND c.id = CAST(se.external_ids ->> srcs.path AS TEXT)
		UNION ALL
		SELECT c.k, e.id, 1
		FROM srcs CROSS JOIN library_entries e CROSS JOIN works w CROSS JOIN json_each(w.links, srcs.path) l CROSS JOIN c
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND w.id = e.work_id AND w.type = ?3 AND w.parent_id IS NULL AND w.links IS NOT NULL
			AND c.src = srcs.src AND c.id = CAST(l.value AS TEXT)),
	ranked AS (SELECT k, entry, row_number() OVER (PARTITION BY k ORDER BY max(linked), entry) AS n FROM hits GROUP BY k, entry)
	SELECT k, entry FROM ranked WHERE n = 1`
