package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

var CollectionKinds = []string{"series", "franchise", "creator", "custom"}

// Collection groups works across types: a series, a franchise, a
// creator's work, or anything else.
type Collection struct {
	ID     int64
	Name   string
	Kind   string
	Notes  string
	Shared bool // filled from a provider, not the user's own
	// Source is the provider a shared collection comes from ("hardcover",
	// "tmdb", "anilist"; "" for the user's own), SourceID its ID there,
	// and Slug its page's slug where the ID alone can't make one.
	Source, SourceID, Slug string
	// Muted: a shared series whose news the user stopped following.
	Muted bool
	Total int // works in it
	Done  int // of them, ones the user has finished
	// Covers are up to three of its works, for the stack on its row:
	// those with a cover first, in the collection's order. Of the user's
	// own collection, a work not in their library shows no cover.
	Covers []CollectionCover
}

// CollectionCover is a work on a collection's row: its cover file ("" for
// none), and its type and title for the placeholder.
type CollectionCover struct{ Path, Type, Title string }

// CollectionItem is a work in a collection, with the user's entry for it
// if there is one.
type CollectionItem struct {
	WorkID   int64
	Position int
	Row      // EntryID 0: not in the library; SeriesNumber set
}

// collectionSelect lists collections with the user's progress and
// covers; ?1 is the user.
const collectionSelect = `SELECT c.id, c.name, c.kind, coalesce(c.notes, ''), c.user_id IS NULL, c.external_ids,
	EXISTS (SELECT 1 FROM series_follows f WHERE f.user_id = ?1 AND f.collection_id = c.id AND f.muted_at IS NOT NULL),
	(SELECT count(*) FROM collection_works cw JOIN works w ON w.id = cw.work_id AND w.deleted_at IS NULL WHERE cw.collection_id = c.id),
	(SELECT count(*) FROM collection_works cw JOIN v_library l ON l.work_id = cw.work_id AND l.user_id = ?1
		WHERE cw.collection_id = c.id AND l.finished),
	(SELECT group_concat(type || char(30) || title || char(30) || cover, char(31)) FROM (SELECT w.type, w.title, CASE WHEN e.work_id IS NULL AND c.user_id IS NOT NULL THEN '' ELSE coalesce(w.cover_path, '') END AS cover
		FROM collection_works cw JOIN works w ON w.id = cw.work_id AND w.deleted_at IS NULL
		LEFT JOIN (SELECT work_id FROM library_entries WHERE user_id = ?1 AND deleted_at IS NULL) e ON e.work_id = w.id
		WHERE cw.collection_id = c.id
		ORDER BY cover = '', cw.position IS NULL, cw.position, w.release_date, w.title, w.id LIMIT 3))
	FROM collections c`

func scanCollection(r scanner) (Collection, error) {
	var c Collection
	var covers sql.NullString
	var ids string
	err := r.Scan(&c.ID, &c.Name, &c.Kind, &c.Notes, &c.Shared, &ids, &c.Muted, &c.Total, &c.Done, &covers)
	if covers.Valid {
		for cover := range strings.SplitSeq(covers.String, "\x1f") {
			f := strings.SplitN(cover, "\x1e", 3)
			if len(f) == 3 {
				c.Covers = append(c.Covers, CollectionCover{Type: f[0], Title: f[1], Path: f[2]})
			}
		}
	}
	if err == nil && c.Shared {
		c.Source, c.SourceID, c.Slug = collectionSource(ids)
	}
	return c, err
}

// Series says whether it's a shared provider series, whose news the
// inbox shows (an AniList chain's news are seasons).
func (c Collection) Series() bool { return c.Source == "hardcover" || c.Source == "tmdb" }

// collectionSource reads which provider a shared collection's
// external_ids key it by.
func collectionSource(ids string) (source, id, slug string) {
	var m map[string]any
	if json.Unmarshal([]byte(ids), &m) != nil {
		return "", "", ""
	}
	str := func(k string) string {
		switch v := m[k].(type) {
		case float64:
			return strconv.FormatInt(int64(v), 10)
		case string:
			return v
		}
		return ""
	}
	for _, src := range append(SeriesSources(), "anilist") {
		key := src
		if k, ok := seriesKeys[src]; ok {
			key = k
		}
		if id := str(key); id != "" {
			return src, id, str(src + "_slug")
		}
	}
	return "", "", ""
}

// Collections lists the collections the user can see (visibleCollection)
// by name.
func (s *Store) Collections(ctx context.Context, userID int64) ([]Collection, error) {
	cs, _, err := s.FindCollections(ctx, userID, "", "", Window{})
	return cs, err
}

// CollectionNames lists the names of the user's own collections, by name.
func (s *Store) CollectionNames(ctx context.Context, userID int64) ([]string, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (string, error) {
		var name string
		return name, r.Scan(&name)
	}, `SELECT name FROM collections WHERE user_id = ? AND deleted_at IS NULL ORDER BY name COLLATE NOCASE, id`, userID)
}

// Which collections a list shows: all, the user's own, or those linked
// to a provider's series (shared).
const (
	AllCollections    = ""
	OwnCollections    = "yours"
	LinkedCollections = "linked"
)

// FindCollections lists the window w of the collections the user can see
// of those which picks (AllCollections, OwnCollections or
// LinkedCollections), whose name holds q (titles.Search; all, with q ""),
// by name, and counts them all.
func (s *Store) FindCollections(ctx context.Context, userID int64, q, which string, w Window) ([]Collection, int, error) {
	where := visibleCollection + ` AND c.deleted_at IS NULL`
	switch which {
	case OwnCollections:
		where += ` AND c.user_id IS NOT NULL`
	case LinkedCollections:
		where += ` AND c.user_id IS NULL`
	}
	args := []any{userID}
	if q = strings.TrimSpace(q); q != "" {
		where += ` AND holds(c.name, ?2)`
		args = append(args, q)
	}
	var total int
	if err := s.q(ctx).QueryRowContext(ctx, `SELECT count(*) FROM collections c WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit, largs := w.sql()
	cs, err := queryList(ctx, s.q(ctx), scanCollection, collectionSelect+`
		WHERE `+where+` ORDER BY c.name COLLATE NOCASE, c.id`+limit, append(args, largs...)...)
	return cs, total, err
}

// CollectionCounts counts the collections the user can see: their own,
// and those linked to a provider's series.
func (s *Store) CollectionCounts(ctx context.Context, userID int64) (own, linked int, err error) {
	err = s.q(ctx).QueryRowContext(ctx, `SELECT count(c.user_id), count(*) - count(c.user_id)
		FROM collections c WHERE `+visibleCollection+` AND c.deleted_at IS NULL`, userID).Scan(&own, &linked)
	return own, linked, err
}

// visibleCollection says whether collection c is one user ?1 can see:
// their own, or a shared one holding the work of one of their entries. A
// shared collection exists because someone added one of its works, so
// showing it to anyone would say what others have.
const visibleCollection = `(c.user_id = ?1 OR (c.user_id IS NULL AND EXISTS (
	SELECT 1 FROM collection_works vcw JOIN library_entries ve ON ve.work_id = vcw.work_id
	WHERE vcw.collection_id = c.id AND ve.user_id = ?1 AND ve.deleted_at IS NULL)))`

// WorkCollections lists the collections (the user's own, or shared) that
// hold a work.
func (s *Store) WorkCollections(ctx context.Context, userID, workID int64) ([]Collection, error) {
	return queryList(ctx, s.q(ctx), scanCollection, collectionSelect+`
		WHERE `+visibleCollection+` AND c.deleted_at IS NULL
			AND c.id IN (SELECT collection_id FROM collection_works WHERE work_id = ?2)
		ORDER BY c.name COLLATE NOCASE, c.id`, userID, workID)
}

// Collection returns one collection the user can see (visibleCollection)
// and its works in order.
func (s *Store) Collection(ctx context.Context, userID, id int64) (Collection, []CollectionItem, error) {
	c, err := scanCollection(s.q(ctx).QueryRowContext(ctx, collectionSelect+`
		WHERE c.id = ?2 AND `+visibleCollection+` AND c.deleted_at IS NULL`, userID, id))
	if err != nil {
		return c, nil, notFound(err)
	}
	// mine is the user's rows for the collection's works, worked out for
	// those alone: a LEFT JOIN on v_library would work out the whole
	// library first.
	items, err := queryList(ctx, s.q(ctx), func(r scanner) (CollectionItem, error) {
		var it CollectionItem
		var entryID sql.NullInt64
		var status, typ, title sql.NullString
		var release, ongoing sql.NullInt64
		var score sql.NullFloat64
		err := r.Scan(&it.WorkID, &it.Position, &it.SeriesNumber, &entryID, &typ, &title, &release, &status, &ongoing, &score, &it.CoverPath)
		it.EntryID, it.Type, it.Title = entryID.Int64, typ.String, title.String
		it.ReleaseYear, it.Status, it.Ongoing, it.Score = int(release.Int64), status.String, ongoing.Int64 == 1, score.Float64
		return it, err
	}, `WITH mine AS MATERIALIZED (SELECT l.work_id, l.entry_id, l.status, l.ongoing, l.score
			FROM collection_works cw JOIN v_library l ON l.work_id = cw.work_id AND l.user_id = ?1 WHERE cw.collection_id = ?2)
		SELECT w.id, coalesce(cw.position, 0), coalesce(cw.number, ''), l.entry_id, w.type, `+shownTitle(ctx, "w")+`, w.release_year,
			l.status, l.ongoing, l.score, CASE WHEN l.entry_id IS NULL AND NOT ?3 THEN '' ELSE coalesce(w.cover_path, '') END
		FROM collection_works cw JOIN works w ON w.id = cw.work_id AND w.deleted_at IS NULL
		LEFT JOIN mine l ON l.work_id = w.id
		WHERE cw.collection_id = ?2
		ORDER BY `+collectionOrder(ctx), userID, id, c.Shared)
	return c, items, err
}

// AbsentWork is a provider work of a shared collection that the user has
// no entry for, with its provider snapshot (works.metadata) to describe it.
type AbsentWork struct {
	Work     Work
	Metadata json.RawMessage
}

// sharedCollection is the SQL test that collection c is live and shared,
// where works the user hasn't added can be added from.
const sharedCollection = `c.user_id IS NULL AND c.deleted_at IS NULL`

// CollectionAbsent lists the works of a shared collection the user can
// see that they could add (TrackCollectionWork): provider works with no
// entry of theirs.
func (s *Store) CollectionAbsent(ctx context.Context, userID, id int64) ([]AbsentWork, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (AbsentWork, error) {
		var a AbsentWork
		var date, ids, links string
		var raw sql.NullString
		err := r.Scan(&a.Work.ID, &a.Work.Type, &a.Work.Title, &a.Work.OriginalTitle, &a.Work.LocalTitle, &date,
			&a.Work.CoverPath, &ids, &links, &raw)
		a.Work.ReleaseDate = fuzzy.Date(date)
		if raw.Valid {
			a.Metadata = json.RawMessage(raw.String)
		}
		if err == nil {
			err = json.Unmarshal([]byte(ids), &a.Work.ExternalIDs)
		}
		if err == nil {
			err = json.Unmarshal([]byte(links), &a.Work.Links)
		}
		return a, err
	}, `SELECT w.id, w.type, w.title, coalesce(w.original_title, ''), coalesce(`+localTitle(ctx, "w")+`, ''),
			coalesce(w.release_date, ''), coalesce(w.cover_path, ''), w.external_ids, coalesce(w.links, '{}'), w.metadata
		FROM collections c JOIN collection_works cw ON cw.collection_id = c.id
		JOIN works w ON w.id = cw.work_id AND w.deleted_at IS NULL AND w.is_custom = 0
		WHERE c.id = ?2 AND `+sharedCollection+` AND `+visibleCollection+`
			AND NOT EXISTS (SELECT 1 FROM library_entries e WHERE e.user_id = ?1 AND e.work_id = w.id AND e.deleted_at IS NULL)`,
		userID, id)
}

// TrackCollectionWork adds a work CollectionAbsent lists to the user's
// library (on the backlog if asked), or finds the entry they have. It
// returns the entry.
func (s *Store) TrackCollectionWork(ctx context.Context, userID, collectionID, workID int64, backlog bool) (int64, error) {
	return s.trackWork(ctx, userID, workID, backlog, `c.id = ?3 AND `+sharedCollection, collectionID)
}

// ownCollection checks the collection is the user's own (shared ones
// aren't edited by hand).
func ownCollection(ctx context.Context, tx *sql.Tx, userID, id int64) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM collections WHERE id = ? AND user_id = ? AND deleted_at IS NULL`,
		id, userID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CollectionByName finds the user's collection with this name (ignoring
// case), creating it with kind if there's none.
func (s *Store) CollectionByName(ctx context.Context, userID int64, name, kind string) (int64, error) {
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = collectionByName(ctx, tx, userID, name, kind)
		return err
	})
	return id, err
}

// CollectEntry adds an entry's work to the user's collection with this
// name, creating it with kind if there's none. A missing entry creates
// nothing.
func (s *Store) CollectEntry(ctx context.Context, userID, entryID int64, name, kind string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		workID, _, err := entryWork(ctx, tx, userID, entryID)
		if err != nil {
			return err
		}
		cid, err := collectionByName(ctx, tx, userID, name, kind)
		if err != nil {
			return err
		}
		_, err = addToCollection(ctx, tx, cid, workID)
		return err
	})
}

// CollectionNamed is the collection CollectEntry adds to by this name.
func (s *Store) CollectionNamed(ctx context.Context, userID int64, name string) (Collection, error) {
	id, err := namedCollection(ctx, s.q(ctx), userID, strings.Join(strings.Fields(name), " "))
	if err != nil {
		return Collection{}, notFound(err)
	}
	c, _, err := s.Collection(ctx, userID, id)
	return c, err
}

// namedCollection finds the user's collection with this name, the very
// name before one with other capitals (SameName).
func namedCollection(ctx context.Context, q querier, userID int64, name string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM collections WHERE user_id = ? AND name = ? COLLATE NOCASE AND deleted_at IS NULL
		ORDER BY name = ? DESC, id LIMIT 1`, userID, name, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return first(sameNamed(ctx, q, userID, name, `SELECT id, name FROM collections WHERE user_id = ? AND deleted_at IS NULL ORDER BY id`))
	}
	return id, err
}

// CollectEntries adds the works of entries, in order, to one of the user's
// own collections, after what it holds, and returns how many it didn't
// hold yet. A missing entry adds nothing.
func (s *Store) CollectEntries(ctx context.Context, userID, collectionID int64, entryIDs []int64) (int, error) {
	added := 0
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := ownCollection(ctx, tx, userID, collectionID); err != nil {
			return err
		}
		for _, id := range entryIDs {
			workID, _, err := entryWork(ctx, tx, userID, id)
			if err != nil {
				return err
			}
			n, err := addToCollection(ctx, tx, collectionID, workID)
			if err != nil {
				return err
			}
			added += n
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return added, nil
}

// addToCollection puts a work after a collection's others, and returns
// how many that added: 0 if it was there.
func addToCollection(ctx context.Context, tx *sql.Tx, collectionID, workID int64) (int, error) {
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO collection_works (collection_id, work_id, position)
		VALUES (?1, ?2, (SELECT coalesce(max(position), 0) + 1 FROM collection_works WHERE collection_id = ?1))`, collectionID, workID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

func collectionByName(ctx context.Context, tx *sql.Tx, userID int64, name, kind string) (int64, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return 0, invalid("name", "error.required")
	}
	if !slices.Contains(CollectionKinds, kind) {
		return 0, invalid("kind", "error.collection_kind")
	}
	id, err := namedCollection(ctx, tx, userID, name)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO collections (user_id, name, kind) VALUES (?, ?, ?)`, userID, name, kind)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateCollection(ctx context.Context, userID, id int64, name, kind, notes string) error {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return invalid("name", "error.required")
	}
	if !slices.Contains(CollectionKinds, kind) {
		return invalid("kind", "error.collection_kind")
	}
	if err := checkNotes(notes); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := ownCollection(ctx, tx, userID, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE collections SET name = ?, kind = ?, notes = ?, updated_at = `+nowSQL+` WHERE id = ?`,
			name, kind, nullString(strings.TrimSpace(notes)), id)
		return err
	})
}

// TrashCollection moves a collection to the Trash; its works stay.
func (s *Store) TrashCollection(ctx context.Context, userID, id int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := ownCollection(ctx, tx, userID, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE collections SET deleted_at = `+nowSQL+`, updated_at = `+nowSQL+` WHERE id = ?`, id)
		return err
	})
}

// collectionOrder orders a collection's works (cw, w) as its page shows
// them, so a move swaps the neighbours the viewer sees.
func collectionOrder(ctx context.Context) string {
	return `cw.position IS NULL, cw.position, w.release_date, ` + shownTitle(ctx, "w") + `, w.id`
}

func (s *Store) RemoveFromCollection(ctx context.Context, userID, collectionID, workID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := ownCollection(ctx, tx, userID, collectionID); err != nil {
			return err
		}
		return mustAffect(tx.ExecContext(ctx, `DELETE FROM collection_works WHERE collection_id = ? AND work_id = ?`, collectionID, workID))
	})
}

// MoveInCollection moves a work one place up or down in the user's own
// collection, or to the top or bottom (MoveTop, …).
func (s *Store) MoveInCollection(ctx context.Context, userID, collectionID, workID int64, move string) error {
	where, err := moved(move)
	if err != nil {
		return err
	}
	return s.placeInCollection(ctx, userID, collectionID, workID, where)
}

// PlaceInCollection moves a work just above another of the collection (a
// drag and drop), or to the bottom when before is 0.
func (s *Store) PlaceInCollection(ctx context.Context, userID, collectionID, workID, before int64) error {
	return s.placeInCollection(ctx, userID, collectionID, workID, above(workID, before))
}

// placeInCollection moves a work where where says, as reorder does.
// Positions are renumbered 1, 2, 3…, so ties and gaps (from an import's
// series numbers) don't get in the way. Deleted works, which the page
// doesn't show, stay last.
func (s *Store) placeInCollection(ctx context.Context, userID, collectionID, workID int64,
	where func(others []ordered, pos int) (int, bool)) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := ownCollection(ctx, tx, userID, collectionID); err != nil {
			return err
		}
		list := func(deleted string) ([]ordered, error) {
			return queryList(ctx, tx, func(r scanner) (ordered, error) {
				var x ordered
				return x, r.Scan(&x.id)
			}, `SELECT cw.work_id FROM collection_works cw JOIN works w ON w.id = cw.work_id
				WHERE cw.collection_id = ? AND w.deleted_at IS `+deleted+` ORDER BY `+collectionOrder(ctx), collectionID)
		}
		works, err := list("NULL")
		if err != nil {
			return err
		}
		gone, err := list("NOT NULL")
		if err != nil {
			return err
		}
		pos := slices.IndexFunc(works, func(x ordered) bool { return x.id == workID })
		if pos < 0 {
			return ErrNotFound
		}
		works = slices.Delete(works, pos, pos+1)
		to, ok := where(works, pos)
		if !ok {
			return ErrNotFound
		}
		for i, w := range append(slices.Insert(works, to, ordered{id: workID}), gone...) {
			if _, err := tx.ExecContext(ctx, `UPDATE collection_works SET position = ? WHERE collection_id = ? AND work_id = ? AND position IS NOT ?`,
				i+1, collectionID, w.id, i+1); err != nil {
				return err
			}
		}
		return nil
	})
}
