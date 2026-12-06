package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/mechie/butaca/internal/fuzzy"
)

// SeriesNews is a series the user follows with entries since they last
// read in it.
type SeriesNews struct {
	CollectionID int64
	Name         string
	Out          []SeriesEntry // out, in series order
	Coming       *SeriesEntry  // the next announced one
}

// SeriesEntry is one entry of a series, not in the user's library.
type SeriesEntry struct {
	WorkID  int64
	Type    string
	Title   string
	Number  string // the provider's ("2.5"); "" for a TMDB collection's films
	Release fuzzy.Date
	Cover   string // its cover file, "" if none
}

// seriesCollection is the SQL test that collection c is a shared one
// filled from a provider series (not an AniList chain: its news are
// seasons).
const seriesCollection = `c.user_id IS NULL AND c.deleted_at IS NULL
	AND (c.external_ids ->> '$.hardcover_series' IS NOT NULL OR c.external_ids ->> '$.tmdb_collection' IS NOT NULL)`

// NewInSeries lists the user's series news: those with entries out first
// (latest first), then those with only an announced one (soonest first).
// A series is followed once the user has finished one of its works,
// until they stop following it. Its news are the entries after the last
// one the user has (in series order) that came out after the later of
// when they last finished one and when they last skipped its news, and
// the next entry still to come, unless the catalog knew of it when they
// skipped. Entries already out when the user last read in the series
// were their choice, as with a show's seasons.
func (s *Store) NewInSeries(ctx context.Context, userID int64, today fuzzy.Date) ([]SeriesNews, error) {
	type candidate struct {
		collection     int64
		name           string
		entry          SeriesEntry
		since          fuzzy.Date
		known, skipped string
	}
	cands, err := queryList(ctx, s.DB, func(r scanner) (candidate, error) {
		var c candidate
		var rel, fin string
		err := r.Scan(&c.collection, &c.name, &fin, &c.skipped, &c.entry.WorkID, &c.entry.Type, &c.entry.Title,
			&c.entry.Number, &rel, &c.known, &c.entry.Cover)
		c.entry.Release, c.since = fuzzy.Date(rel), fuzzy.Date(fin)
		if len(c.skipped) >= 10 {
			if seen := fuzzy.Date(c.skipped[:10]); c.since == "" || c.since.Before(seen) {
				c.since = seen
			}
		}
		return c, err
	}, `WITH followed AS (SELECT c.id, c.name, coalesce(f.news_seen_at, '') AS skipped,
			(SELECT max(cw.position) FROM collection_works cw JOIN library_entries e ON e.work_id = cw.work_id
				WHERE cw.collection_id = c.id AND e.user_id = ?1 AND e.deleted_at IS NULL) AS last_had,
			(SELECT max(coalesce(l.last_finished, (SELECT substr(max(p.created_at), 1, 10) FROM v_passes p
					WHERE p.entry_id = l.entry_id AND p.status = 'done'))) FROM collection_works cw
				JOIN v_library l ON l.work_id = cw.work_id AND l.user_id = ?1
				WHERE cw.collection_id = c.id AND l.status = 'done') AS finished
		FROM collections c
		LEFT JOIN series_follows f ON f.user_id = ?1 AND f.collection_id = c.id
		WHERE `+seriesCollection+` AND f.muted_at IS NULL)
		SELECT fo.id, fo.name, fo.finished, fo.skipped, w.id, w.type, `+shownTitle(ctx, "w")+`,
			coalesce(cw.number, ''), coalesce(w.release_date, ''), w.created_at, coalesce(w.cover_path, '')
		FROM followed fo
		JOIN collection_works cw ON cw.collection_id = fo.id AND cw.position > fo.last_had
		JOIN works w ON w.id = cw.work_id AND w.deleted_at IS NULL
		WHERE fo.finished IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM library_entries e WHERE e.work_id = w.id AND e.user_id = ?1 AND e.deleted_at IS NULL)
		ORDER BY fo.id, cw.position`, userID)
	if err != nil {
		return nil, err
	}
	var out, coming []SeriesNews
	byID := map[int64]*SeriesNews{}
	for _, c := range cands {
		n := byID[c.collection]
		if n == nil {
			n = &SeriesNews{CollectionID: c.collection, Name: c.name}
			byID[c.collection] = n
		}
		aired := c.entry.Release != "" && !today.Before(c.entry.Release)
		switch {
		case aired && c.since.Before(c.entry.Release):
			n.Out = append(n.Out, c.entry)
		case !aired && n.Coming == nil && (c.skipped == "" || c.known > c.skipped):
			e := c.entry
			n.Coming = &e
		}
	}
	for _, c := range cands {
		n := byID[c.collection]
		if n == nil {
			continue
		}
		delete(byID, c.collection)
		switch {
		case len(n.Out) > 0:
			out = append(out, *n)
		case n.Coming != nil:
			coming = append(coming, *n)
		}
	}
	sortNews(out, func(n SeriesNews) fuzzy.Date { return n.Out[len(n.Out)-1].Release }, true)
	sortNews(coming, func(n SeriesNews) fuzzy.Date { return n.Coming.Release }, false)
	return append(out, coming...), nil
}

// sortNews orders news by a date: latest first, or soonest first with
// undated ones last.
func sortNews(ns []SeriesNews, date func(SeriesNews) fuzzy.Date, latest bool) {
	slices.SortStableFunc(ns, func(a, b SeriesNews) int {
		da, db := date(a), date(b)
		switch {
		case latest:
			return db.Compare(da)
		case da == "" || db == "":
			return len(db) - len(da)
		}
		return da.Compare(db)
	})
}

// SkipSeriesNews marks a series' news as seen now: they leave the inbox
// until something newer comes.
func (s *Store) SkipSeriesNews(ctx context.Context, userID, collectionID int64) error {
	return s.setFollow(ctx, userID, collectionID, true, sql.NullBool{})
}

// FollowSeries follows a series again, or stops following it: its news
// leave the inbox for good.
func (s *Store) FollowSeries(ctx context.Context, userID, collectionID int64, follow bool) error {
	return s.setFollow(ctx, userID, collectionID, false, sql.NullBool{Bool: !follow, Valid: true})
}

// setFollow updates the user's row for a series they can see, making it
// if need be: skip sets news_seen_at, a valid mute sets or clears
// muted_at.
func (s *Store) setFollow(ctx context.Context, userID, collectionID int64, skip bool, mute sql.NullBool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := seriesVisible(ctx, tx, userID, collectionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO series_follows (user_id, collection_id) VALUES (?, ?)
			ON CONFLICT DO NOTHING`, userID, collectionID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE series_follows SET
			news_seen_at = CASE WHEN ?3 THEN `+nowSQL+` ELSE news_seen_at END,
			muted_at = CASE WHEN ?4 IS NULL THEN muted_at WHEN ?4 THEN coalesce(muted_at, `+nowSQL+`) END,
			updated_at = `+nowSQL+`
			WHERE user_id = ?1 AND collection_id = ?2`, userID, collectionID, skip, mute)
		return err
	})
}

// seriesVisible checks the collection is a provider series the user can
// see (visibleCollection).
func seriesVisible(ctx context.Context, tx *sql.Tx, userID, collectionID int64) error {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM collections c WHERE c.id = ?2 AND `+seriesCollection+`
		AND `+visibleCollection+`)`, userID, collectionID).Scan(&ok)
	if err == nil && !ok {
		err = ErrNotFound
	}
	return err
}

// TrackSeriesEntry adds an entry of a series the user can see to their
// library (on the backlog if asked), or finds the one they have. It
// returns the entry.
func (s *Store) TrackSeriesEntry(ctx context.Context, userID, workID int64, backlog bool) (int64, error) {
	return s.trackWork(ctx, userID, workID, backlog, seriesCollection)
}

// trackWork adds a provider work to the user's library (on the backlog
// if asked), or finds the entry they have, when a collection the user can
// see that passes where (SQL on c; ?1 is the user, then args) holds it.
func (s *Store) trackWork(ctx context.Context, userID, workID int64, backlog bool, where string, args ...any) (int64, error) {
	var entryID int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
			JOIN works w ON w.id = cw.work_id AND w.deleted_at IS NULL AND w.is_custom = 0
			WHERE cw.work_id = ?2 AND `+where+` AND `+visibleCollection+`)`, append([]any{userID, workID}, args...)...).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		err := tx.QueryRowContext(ctx, `SELECT id FROM library_entries WHERE user_id = ? AND work_id = ? AND deleted_at IS NULL`,
			userID, workID).Scan(&entryID)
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
		r, err := tx.ExecContext(ctx, `INSERT INTO library_entries (user_id, work_id, in_backlog, backlog_rank) VALUES (?, ?, ?, ?)`,
			userID, workID, boolInt(backlog), key)
		if err != nil {
			return err
		}
		entryID, err = r.LastInsertId()
		return err
	})
	return entryID, err
}
