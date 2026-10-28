package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Anime shows come from AniList, one season per AniList entry; the
// entries of a show are found by walking their relations
// (internal/provider/anilist). A show is added at once with the picked
// entry as its only season, and the walk's result is stored later by
// ApplyAnimeChain.

// seasonKeyed lists the sources whose IDs name seasons as well as shows,
// so a show can be found by one of its seasons' IDs.
var seasonKeyed = map[string]bool{"anilist": true}

// ChainEntry is one AniList entry of a walked show.
type ChainEntry struct {
	AniList       int64
	Mal           int64 // 0 if none
	Title         string
	OriginalTitle string
	ReleaseDate   fuzzy.Date
}

func (e ChainEntry) ids() string {
	m := map[string]any{"anilist": e.AniList, "mal": nil}
	if e.Mal != 0 {
		m["mal"] = e.Mal
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// AnimeChain is a walked show, ready to store.
type AnimeChain struct {
	Root    ChainEntry   // names and keys the show
	Seasons []ChainEntry // in order, numbered from 1; Seasons[0] is the root
	Films   []ChainEntry // become movie works, in a collection with the show
	// Open: the walk should run again (something is airing or unknown).
	Open     bool
	Snapshot json.RawMessage // stored as the show's metadata
}

// ChainApplied says what ApplyAnimeChain did.
type ChainApplied struct {
	ShowID     int64           // the show the chain now lives in; 0 if there was none
	NeedsCover bool            // the show is newly keyed by its root, or has no cover
	NewFilms   map[int64]int64 // film works created: AniList ID → work ID
	Merged     []int64         // shows merged into ShowID
}

// ApplyAnimeChain stores a walked chain for show showID. Every live show
// that holds one of the chain's seasons (keyed by it, or as a season) ends
// up as one show: the one keyed by the root if there is one, else showID.
// The others are merged into it: their seasons and users' entries move
// over, and they're soft-deleted with merged_into set. Seasons are
// renumbered in chain order; seasons the chain doesn't name stay, after
// them (passes may point at them). Films become movie works, shared like
// any provider work, in a shared collection with the show.
func (s *Store) ApplyAnimeChain(ctx context.Context, showID int64, ch AnimeChain) (ChainApplied, error) {
	res := ChainApplied{NewFilms: map[int64]int64{}}
	if len(ch.Seasons) == 0 || ch.Root.AniList == 0 || ch.Root.Title == "" {
		return res, errors.New("anime chain without seasons")
	}
	seasonIDs := make([]int64, len(ch.Seasons))
	for i, se := range ch.Seasons {
		seasonIDs[i] = se.AniList
	}
	inChain, _ := json.Marshal(seasonIDs)
	err := s.tx(ctx, func(tx *sql.Tx) error {
		type show struct {
			id, key int64
			cover   string
		}
		shows, err := queryList(ctx, tx, func(r scanner) (show, error) {
			var sh show
			return sh, r.Scan(&sh.id, &sh.key, &sh.cover)
		}, `SELECT id, coalesce(external_ids ->> '$.anilist', 0), coalesce(cover_path, '') FROM works
			WHERE type = 'show' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0 AND (
				external_ids ->> '$.anilist' IN (SELECT value FROM json_each(?1))
				OR id IN (SELECT parent_id FROM works WHERE parent_id IS NOT NULL AND deleted_at IS NULL
					AND external_ids ->> '$.anilist' IN (SELECT value FROM json_each(?1))))
			ORDER BY external_ids ->> '$.anilist' = ?2 DESC, id = ?3 DESC, id`, string(inChain), ch.Root.AniList, showID)
		if err != nil || len(shows) == 0 {
			return err
		}
		target := shows[0]
		res.ShowID = target.id
		res.NeedsCover = target.key != ch.Root.AniList || target.cover == ""
		all := make([]int64, len(shows))
		for i, sh := range shows {
			all[i] = sh.id
		}
		holders, _ := json.Marshal(all)

		// Seasons, in order: an existing season work (the target's first)
		// moves into place; a missing one is created.
		placed := map[int64]int64{} // AniList ID → season work
		for i, se := range ch.Seasons {
			var id int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id IN (SELECT value FROM json_each(?))
				AND deleted_at IS NULL AND external_ids ->> '$.anilist' = ? ORDER BY parent_id = ? DESC, id LIMIT 1`,
				string(holders), se.AniList, target.id).Scan(&id)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				r, err := tx.ExecContext(ctx, `INSERT INTO works (type, title, original_title, parent_id, sort_index, release_date, external_ids, is_custom)
					VALUES ('show', ?, ?, ?, ?, ?, ?, 0)`, se.Title, nullString(se.OriginalTitle), target.id, i+1, se.ReleaseDate.Null(), se.ids())
				if err != nil {
					return err
				}
				if id, err = r.LastInsertId(); err != nil {
					return err
				}
			case err != nil:
				return err
			default:
				if _, err := tx.ExecContext(ctx, `UPDATE works SET parent_id = ?, sort_index = ?, title = ?, original_title = ?, release_date = ?,
					external_ids = json_patch(external_ids, ?), updated_at = `+nowSQL+` WHERE id = ?`,
					target.id, i+1, se.Title, nullString(se.OriginalTitle), se.ReleaseDate.Null(), se.ids(), id); err != nil {
					return err
				}
			}
			placed[se.AniList] = id
		}
		// The rest: duplicates of a placed season (from a merged show)
		// hand their passes over and go; others stay, after the chain.
		type rest struct{ id, key int64 }
		rests, err := queryList(ctx, tx, func(r scanner) (rest, error) {
			var x rest
			return x, r.Scan(&x.id, &x.key)
		}, `SELECT id, coalesce(external_ids ->> '$.anilist', 0) FROM works
			WHERE parent_id IN (SELECT value FROM json_each(?1)) AND deleted_at IS NULL
			AND id NOT IN (SELECT value FROM json_each(?2))
			ORDER BY parent_id = ?3 DESC, sort_index, id`, string(holders), jsonValues(placed), target.id)
		if err != nil {
			return err
		}
		n := len(ch.Seasons)
		for _, x := range rests {
			if into, ok := placed[x.key]; ok {
				if _, err := tx.ExecContext(ctx, `UPDATE passes SET season_work_id = ?, updated_at = `+nowSQL+` WHERE season_work_id = ?`, into, x.id); err != nil {
					return err
				}
				if err := mergeWork(ctx, tx, into, x.id); err != nil {
					return err
				}
				continue
			}
			n++
			if _, err := tx.ExecContext(ctx, `UPDATE works SET parent_id = ?, sort_index = ?, updated_at = `+nowSQL+` WHERE id = ?`,
				target.id, n, x.id); err != nil {
				return err
			}
		}
		for _, sh := range shows[1:] {
			if err := mergeShow(ctx, tx, target.id, sh.id); err != nil {
				return err
			}
			res.Merged = append(res.Merged, sh.id)
		}

		meta := map[string]any{"anilist_chain": ch.Snapshot, "open": ch.Open}
		metaJSON, err := json.Marshal(meta)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE works SET title = ?, original_title = ?, release_date = ?,
			external_ids = json_patch(external_ids, ?), metadata = ?, metadata_at = `+nowSQL+`, updated_at = `+nowSQL+`
			WHERE id = ?`, ch.Root.Title, nullString(ch.Root.OriginalTitle), ch.Root.ReleaseDate.Null(), ch.Root.ids(),
			string(metaJSON), target.id); err != nil {
			return err
		}

		// Films, shared by AniList ID like any provider work.
		films := make([]int64, len(ch.Films))
		for i, f := range ch.Films {
			err := tx.QueryRowContext(ctx, `SELECT id FROM works WHERE type = 'movie' AND parent_id IS NULL AND deleted_at IS NULL
				AND external_ids ->> '$.anilist' = ? ORDER BY id LIMIT 1`, f.AniList).Scan(&films[i])
			if errors.Is(err, sql.ErrNoRows) {
				r, err := tx.ExecContext(ctx, `INSERT INTO works (type, title, original_title, release_date, external_ids, is_custom)
					VALUES ('movie', ?, ?, ?, ?, 0)`, f.Title, nullString(f.OriginalTitle), f.ReleaseDate.Null(), f.ids())
				if err != nil {
					return err
				}
				if films[i], err = r.LastInsertId(); err != nil {
					return err
				}
				res.NewFilms[f.AniList] = films[i]
			} else if err != nil {
				return err
			}
		}
		if len(films) == 0 {
			return nil
		}
		return showCollection(ctx, tx, target.id, ch, string(inChain), films)
	})
	return res, err
}

// SetAnimeChainSnapshot records a walk that changed nothing (the picked
// entry turned out not to be a season of its chain), so the show is only
// walked again if the chain is open.
func (s *Store) SetAnimeChainSnapshot(ctx context.Context, showID int64, snapshot json.RawMessage, open bool) error {
	meta, err := json.Marshal(map[string]any{"anilist_chain": snapshot, "open": open})
	if err != nil {
		return err
	}
	return mustAffect(s.DB.ExecContext(ctx, `UPDATE works SET metadata = ?, metadata_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ? AND type = 'show' AND parent_id IS NULL AND is_custom = 0`, string(meta), showID))
}

// showCollection keeps the shared collection of a show and its films:
// the show first, then the films by date, undated last.
func showCollection(ctx context.Context, tx *sql.Tx, showID int64, ch AnimeChain, inChain string, films []int64) error {
	key, _ := json.Marshal(map[string]any{"anilist": ch.Root.AniList})
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM collections WHERE user_id IS NULL AND deleted_at IS NULL
		AND external_ids ->> '$.anilist' IN (SELECT value FROM json_each(?)) ORDER BY id LIMIT 1`, inChain).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		r, err := tx.ExecContext(ctx, `INSERT INTO collections (user_id, name, kind, external_ids) VALUES (NULL, ?, 'series', ?)`,
			ch.Root.Title, string(key))
		if err != nil {
			return err
		}
		if id, err = r.LastInsertId(); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		if _, err := tx.ExecContext(ctx, `UPDATE collections SET name = ?, external_ids = json_patch(external_ids, ?), updated_at = `+nowSQL+`
			WHERE id = ?`, ch.Root.Title, string(key), id); err != nil {
			return err
		}
	}
	type item struct {
		work int64
		date fuzzy.Date
	}
	items := []item{{showID, ch.Root.ReleaseDate}}
	for i, f := range ch.Films {
		items = append(items, item{films[i], f.ReleaseDate})
	}
	slices.SortStableFunc(items[1:], func(a, b item) int { return a.date.Compare(b.date) })
	for i, it := range items {
		if _, err := tx.ExecContext(ctx, `INSERT INTO collection_works (collection_id, work_id, position) VALUES (?, ?, ?)
			ON CONFLICT (collection_id, work_id) DO UPDATE SET position = excluded.position WHERE position IS NOT excluded.position`,
			id, it.work, i+1); err != nil {
			return err
		}
	}
	return nil
}

func jsonValues(m map[int64]int64) string {
	vals := make([]int64, 0, len(m))
	for _, v := range m {
		vals = append(vals, v)
	}
	b, _ := json.Marshal(vals)
	return string(b)
}

// mergeWork soft-deletes work from as merged into work into.
func mergeWork(ctx context.Context, tx *sql.Tx, into, from int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE works SET merged_into = ?, deleted_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE id = ?`, into, from)
	return err
}

// mergeShow folds show from into show into, once their seasons are
// sorted out: each user's entry moves over, or, if the user has one for
// both, everything hanging off it moves into the other; collections that
// held from hold into.
func mergeShow(ctx context.Context, tx *sql.Tx, into, from int64) error {
	type entry struct{ id, user, other int64 }
	entries, err := queryList(ctx, tx, func(r scanner) (entry, error) {
		var e entry
		var other sql.NullInt64
		err := r.Scan(&e.id, &e.user, &other)
		e.other = other.Int64
		return e, err
	}, `SELECT f.id, f.user_id, (SELECT i.id FROM library_entries i WHERE i.user_id = f.user_id AND i.work_id = ?1 AND i.deleted_at IS NULL)
		FROM library_entries f WHERE f.work_id = ?2 AND f.deleted_at IS NULL`, into, from)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.other == 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE library_entries SET work_id = ?, updated_at = `+nowSQL+` WHERE id = ?`, into, e.id); err != nil {
				return err
			}
			continue
		}
		if err := mergeEntry(ctx, tx, e.other, e.id); err != nil {
			return err
		}
	}
	for _, q := range []string{
		// Entries in the Trash follow, so restoring one finds its show.
		`UPDATE library_entries SET work_id = :into, updated_at = ` + nowSQL + ` WHERE work_id = :from AND deleted_at IS NOT NULL AND merged_into IS NULL`,
		`INSERT OR IGNORE INTO collection_works (collection_id, work_id, position) SELECT collection_id, :into, position FROM collection_works WHERE work_id = :from`,
		`DELETE FROM collection_works WHERE work_id = :from`,
	} {
		if _, err := tx.ExecContext(ctx, q, sql.Named("into", into), sql.Named("from", from)); err != nil {
			return err
		}
	}
	return mergeWork(ctx, tx, into, from)
}

// mergeEntry moves everything hanging off entry from (one user's) into
// entry into, the way a person merge does: passes, activity,
// recommendations, plays and tags move; into keeps its own notes, score
// and backlog place, taking from's where it has none; from is
// soft-deleted with merged_into set.
func mergeEntry(ctx context.Context, tx *sql.Tx, into, from int64) error {
	for _, q := range []string{
		`UPDATE passes SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`UPDATE activity SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`UPDATE recommendations SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`UPDATE plays SET entry_id = :into, updated_at = ` + nowSQL + ` WHERE entry_id = :from`,
		`INSERT OR IGNORE INTO entry_tags (entry_id, tag_id) SELECT :into, tag_id FROM entry_tags WHERE entry_id = :from`,
		`DELETE FROM entry_tags WHERE entry_id = :from`,
		`UPDATE library_entries AS i SET
			notes = CASE WHEN coalesce(i.notes, '') = '' THEN f.notes
				WHEN coalesce(f.notes, '') IN ('', i.notes) THEN i.notes ELSE i.notes || char(10) || char(10) || f.notes END,
			score = coalesce(i.score, f.score),
			backlog_rank = CASE WHEN i.in_backlog = 0 AND f.in_backlog = 1 THEN f.backlog_rank ELSE i.backlog_rank END,
			in_backlog = max(i.in_backlog, f.in_backlog),
			updated_at = ` + nowSQL + `
			FROM (SELECT notes, score, in_backlog, backlog_rank FROM library_entries WHERE id = :from) AS f
			WHERE i.id = :into`,
		`UPDATE library_entries SET merged_into = :into, deleted_at = ` + nowSQL + `, updated_at = ` + nowSQL + ` WHERE id = :from`,
	} {
		if _, err := tx.ExecContext(ctx, q, sql.Named("into", into), sql.Named("from", from)); err != nil {
			return err
		}
	}
	return nil
}

// AnimeShowsToWalk returns the AniList shows due a walk, never walked
// first (their first walk failed for good), then the stalest: walked
// before openCutoff with something still open (airing, announced,
// unknown), or before allCutoff at all. SourceID is the AniList ID each
// is keyed by.
func (s *Store) AnimeShowsToWalk(ctx context.Context, openCutoff, allCutoff time.Time) ([]WorkRef, error) {
	return queryList(ctx, s.DB, func(r scanner) (WorkRef, error) {
		var w WorkRef
		return w, r.Scan(&w.ID, &w.Type, &w.SourceID, &w.Cover)
	}, `SELECT id, type, CAST(external_ids ->> '$.anilist' AS TEXT), coalesce(cover_path, '') FROM works
		WHERE type = 'show' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.anilist' IS NOT NULL
		AND (metadata ->> '$.anilist_chain' IS NULL
			OR (metadata ->> '$.open' = 1 AND metadata_at < ?1)
			OR metadata_at < ?2)
		ORDER BY metadata ->> '$.anilist_chain' IS NOT NULL, metadata_at, id`,
		openCutoff.UTC().Format(tsLayout), allCutoff.UTC().Format(tsLayout))
}
