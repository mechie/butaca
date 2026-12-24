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
	"github.com/mechie/butaca/internal/provider/anilist"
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

// AnimeChainFrom turns a walked chain into what the store keeps: seasons
// titled and numbered in order, the root naming the show, the films with
// a title, and the walk itself as the show's snapshot. A chain without
// seasons, or whose root has no title, is ErrIncomplete.
func AnimeChainFrom(ch *anilist.Chain) (AnimeChain, error) {
	if len(ch.Seasons) == 0 {
		return AnimeChain{}, fmt.Errorf("%w: anime chain without seasons", ErrIncomplete)
	}
	ac := AnimeChain{Open: ch.Open, Root: chainEntry(ch.Seasons[0])}
	if ac.Root.Title == "" {
		return AnimeChain{}, fmt.Errorf("%w: anime chain whose first season has no title", ErrIncomplete)
	}
	var err error
	if ac.Snapshot, err = json.Marshal(ch); err != nil {
		return AnimeChain{}, err
	}
	for i, e := range ch.Seasons {
		ce := chainEntry(e)
		ce.Title = ch.SeasonTitle(i)
		ac.Seasons = append(ac.Seasons, ce)
	}
	for _, e := range ch.Films {
		if f := chainEntry(e); f.Title != "" {
			ac.Films = append(ac.Films, f)
		}
	}
	return ac, nil
}

func chainEntry(e anilist.Entry) ChainEntry {
	title, original := e.Titles()
	return ChainEntry{AniList: e.ID, Mal: e.MalID, Title: title, OriginalTitle: original, ReleaseDate: e.Start}
}

// ChainApplied says what ApplyAnimeChain did.
type ChainApplied struct {
	ShowID     int64 // the show the chain now lives in; 0 if there was none
	NeedsCover bool  // the show is newly keyed by its root, or has no cover
	// Unfetched films have no provider snapshot yet (new ones among
	// them): AniList ID → work ID.
	Unfetched map[int64]int64
	Merged    []int64 // shows merged into ShowID
}

// ApplyAnimeChain stores a walked chain for show showID. Every live show
// that holds one of the chain's seasons (keyed by it, or as a season) ends
// up as one show: the one keyed by the root if there is one, else showID.
// The others are merged into it: their seasons and users' entries move
// over, and they're soft-deleted with merged_into set. Seasons are
// renumbered in chain order; seasons the chain doesn't name stay, after
// them (passes may point at them). Films become movie works, shared like
// any provider work, in a shared collection with the show.
func (s *Shared) ApplyAnimeChain(ctx context.Context, showID int64, ch AnimeChain) (ChainApplied, error) {
	var res ChainApplied
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		res, err = applyAnimeChain(ctx, tx, showID, ch, true)
		return err
	})
	return res, err
}

// applyAnimeChain is ApplyAnimeChain in a transaction. Of the shows keyed
// by the root (else of all), showID wins if own, else the oldest other.
func applyAnimeChain(ctx context.Context, tx *sql.Tx, showID int64, ch AnimeChain, own bool) (ChainApplied, error) {
	res := ChainApplied{Unfetched: map[int64]int64{}}
	if len(ch.Seasons) == 0 || ch.Root.AniList == 0 || ch.Root.Title == "" {
		return res, errors.New("anime chain without seasons")
	}
	seasonIDs := make([]int64, len(ch.Seasons))
	for i, se := range ch.Seasons {
		seasonIDs[i] = se.AniList
	}
	inChain, _ := json.Marshal(seasonIDs)
	shows, err := chainShows(ctx, tx, ch, string(inChain), showID, own)
	if err != nil || len(shows) == 0 {
		return res, err
	}
	target := shows[0]
	res.ShowID = target.id
	res.NeedsCover = target.key != ch.Root.AniList || target.cover == ""
	all := make([]int64, len(shows))
	for i, sh := range shows {
		all[i] = sh.id
	}
	holders, _ := json.Marshal(all)

	placed, err := placeSeasons(ctx, tx, ch, target.id, string(holders))
	if err != nil {
		return res, err
	}
	if err := foldRest(ctx, tx, ch, target.id, string(holders), placed); err != nil {
		return res, err
	}
	for _, sh := range shows[1:] {
		if err := mergeWorks(ctx, tx, target.id, sh.id); err != nil {
			return res, err
		}
		res.Merged = append(res.Merged, sh.id)
	}
	if err := writeRoot(ctx, tx, ch, target.id); err != nil {
		return res, err
	}
	films, err := upsertFilms(ctx, tx, ch, res.Unfetched)
	if err != nil || len(films) == 0 {
		return res, err
	}
	return res, showCollection(ctx, tx, target.id, ch, string(inChain), films)
}

type chainShow struct {
	id, key int64
	cover   string
}

// chainShows lists the live shows holding one of the chain's seasons, the
// one to keep first.
func chainShows(ctx context.Context, tx *sql.Tx, ch AnimeChain, inChain string, showID int64, own bool) ([]chainShow, error) {
	return queryList(ctx, tx, func(r scanner) (chainShow, error) {
		var sh chainShow
		return sh, r.Scan(&sh.id, &sh.key, &sh.cover)
	}, `SELECT id, coalesce(external_ids ->> '$.anilist', 0), coalesce(cover_path, '') FROM works
		WHERE type = 'show' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0 AND (
			external_ids ->> '$.anilist' IN (SELECT value FROM json_each(?1))
			OR id IN (SELECT parent_id FROM works WHERE parent_id IS NOT NULL AND deleted_at IS NULL
				AND external_ids ->> '$.anilist' IN (SELECT value FROM json_each(?1))))
		ORDER BY external_ids ->> '$.anilist' = ?2 DESC, (id = ?3) = ?4 DESC, id`, inChain, ch.Root.AniList, showID, own)
}

// placeSeasons puts the chain's seasons in order under the target: an
// existing season work (the target's first) moves into place; a missing
// one is created. It returns AniList ID → season work.
func placeSeasons(ctx context.Context, tx *sql.Tx, ch AnimeChain, targetID int64, holders string) (map[int64]int64, error) {
	placed := map[int64]int64{}
	for i, se := range ch.Seasons {
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM works WHERE parent_id IN (SELECT value FROM json_each(?))
			AND deleted_at IS NULL AND external_ids ->> '$.anilist' = ? ORDER BY parent_id = ? DESC, id LIMIT 1`,
			holders, se.AniList, targetID).Scan(&id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			r, err := tx.ExecContext(ctx, `INSERT INTO works (type, title, original_title, parent_id, sort_index, release_date, external_ids, is_custom)
				VALUES ('show', ?, ?, ?, ?, ?, ?, 0)`, se.Title, nullString(se.OriginalTitle), targetID, i+1, se.ReleaseDate.Null(), se.ids())
			if err != nil {
				return nil, err
			}
			if id, err = r.LastInsertId(); err != nil {
				return nil, err
			}
		case err != nil:
			return nil, err
		default:
			if _, err := tx.ExecContext(ctx, `UPDATE works SET parent_id = ?, sort_index = ?, title = ?, original_title = ?, release_date = ?,
				external_ids = json_patch(external_ids, ?), updated_at = `+nowSQL+` WHERE id = ?`,
				targetID, i+1, se.Title, nullString(se.OriginalTitle), se.ReleaseDate.Null(), se.ids(), id); err != nil {
				return nil, err
			}
		}
		placed[se.AniList] = id
	}
	return placed, nil
}

// foldRest handles the seasons under the holders that placeSeasons didn't
// place: duplicates of a placed season (from a merged show) hand their
// passes over and go; others stay, after the chain.
func foldRest(ctx context.Context, tx *sql.Tx, ch AnimeChain, targetID int64, holders string, placed map[int64]int64) error {
	type rest struct{ id, key int64 }
	rests, err := queryList(ctx, tx, func(r scanner) (rest, error) {
		var x rest
		return x, r.Scan(&x.id, &x.key)
	}, `SELECT id, coalesce(external_ids ->> '$.anilist', 0) FROM works
		WHERE parent_id IN (SELECT value FROM json_each(?1)) AND deleted_at IS NULL
		AND id NOT IN (SELECT value FROM json_each(?2))
		ORDER BY parent_id = ?3 DESC, sort_index, id`, holders, jsonValues(placed), targetID)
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
			targetID, n, x.id); err != nil {
			return err
		}
	}
	return nil
}

// writeRoot makes the target the chain's show. Its date stays if the chain
// has none, unless it's another season's.
func writeRoot(ctx context.Context, tx *sql.Tx, ch AnimeChain, targetID int64) error {
	meta := map[string]any{"anilist_chain": ch.Snapshot, "open": ch.Open}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE works SET title = ?1, original_title = ?2,
		release_date = coalesce(?3, CASE WHEN coalesce(external_ids ->> '$.anilist', ?5) = ?5 THEN release_date END),
		external_ids = json_patch(external_ids, ?4), metadata = ?6, metadata_at = `+nowSQL+`, updated_at = `+nowSQL+`
		WHERE id = ?7`, ch.Root.Title, nullString(ch.Root.OriginalTitle), ch.Root.ReleaseDate.Null(), ch.Root.ids(), ch.Root.AniList,
		string(metaJSON), targetID)
	return err
}

// upsertFilms finds or creates the chain's films, shared by AniList ID like
// any provider work, and records the ones without a snapshot in unfetched.
func upsertFilms(ctx context.Context, tx *sql.Tx, ch AnimeChain, unfetched map[int64]int64) ([]int64, error) {
	films := make([]int64, len(ch.Films))
	for i, f := range ch.Films {
		var isNew bool
		err := tx.QueryRowContext(ctx, `SELECT id, metadata IS NULL FROM works WHERE type = 'movie' AND parent_id IS NULL AND is_custom = 0 AND deleted_at IS NULL
			AND external_ids ->> '$.anilist' = ? ORDER BY id LIMIT 1`, f.AniList).Scan(&films[i], &isNew)
		if errors.Is(err, sql.ErrNoRows) {
			r, err := tx.ExecContext(ctx, `INSERT INTO works (type, title, original_title, release_date, external_ids, is_custom)
				VALUES ('movie', ?, ?, ?, ?, 0)`, f.Title, nullString(f.OriginalTitle), f.ReleaseDate.Null(), f.ids())
			if err != nil {
				return nil, err
			}
			if films[i], err = r.LastInsertId(); err != nil {
				return nil, err
			}
			isNew = true
		} else if err != nil {
			return nil, err
		}
		if isNew {
			unfetched[f.AniList] = films[i]
		}
	}
	return films, nil
}

// SetAnimeChainSnapshot records a walk that changed nothing (the picked
// entry turned out not to be a season of its chain), so the show is only
// walked again if the chain is open.
func (s *Shared) SetAnimeChainSnapshot(ctx context.Context, showID int64, snapshot json.RawMessage, open bool) error {
	meta, err := json.Marshal(map[string]any{"anilist_chain": snapshot, "open": open})
	if err != nil {
		return err
	}
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE works SET metadata = ?, metadata_at = `+nowSQL+`, updated_at = `+nowSQL+`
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

// AnimeShowsToWalk returns the AniList shows due a walk, never walked
// first (their first walk failed for good), then the stalest: walked
// before openCutoff with something still open (airing, announced,
// unknown), before allCutoff at all, or before walks fetched
// descriptions, durations or genres. SourceID is the AniList ID each is keyed by.
func (s *Shared) AnimeShowsToWalk(ctx context.Context, openCutoff, allCutoff time.Time) ([]WorkRef, error) {
	return queryList(ctx, s.q(ctx), scanWorkRef, `SELECT `+workRefCols("'$.anilist'")+` FROM works
		WHERE type = 'show' AND parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> '$.anilist' IS NOT NULL
		AND (metadata ->> '$.anilist_chain' IS NULL
			OR (metadata ->> '$.open' = 1 AND metadata_at < ?1)
			OR metadata_at < ?2
			OR NOT EXISTS (SELECT 1 FROM json_tree(metadata, '$.anilist_chain') WHERE key = 'description')
			OR NOT EXISTS (SELECT 1 FROM json_tree(metadata, '$.anilist_chain') WHERE key = 'duration')
			OR NOT EXISTS (SELECT 1 FROM json_tree(metadata, '$.anilist_chain') WHERE key = 'genres' AND type <> 'null'))
		ORDER BY metadata ->> '$.anilist_chain' IS NOT NULL, metadata_at, id`,
		openCutoff.UTC().Format(tsLayout), allCutoff.UTC().Format(tsLayout))
}
