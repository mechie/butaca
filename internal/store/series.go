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
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

// seriesKeys name, by source, the key under which a work's external_ids
// hold the series it belongs to, and a shared collection's hold the
// series it is.
var seriesKeys = map[string]string{
	"hardcover": "hardcover_series",
	"tmdb":      "tmdb_collection",
}

// SeriesSources are the sources whose series fill shared collections.
func SeriesSources() []string { return []string{"hardcover", "tmdb"} }

// SeriesApplied says what ApplySeries did.
type SeriesApplied struct {
	CollectionID int64
	// Unfetched are member works with no provider snapshot yet (new ones
	// among them), in series order.
	Unfetched []int64
}

// ApplySeries stores a provider series as a shared collection keyed by
// its ID: its members become (or are found as) provider works, shared
// like any, in the series' order with the provider's numbers; works no
// longer in it leave it. Members already in the catalog take the
// series' release date, which is how an announced book's date arrives
// (books are fetched once, not refreshed).
func (s *Shared) ApplySeries(ctx context.Context, source, id string, sr *provider.Series) (SeriesApplied, error) {
	var res SeriesApplied
	key, ok := seriesKeys[source]
	if !ok || id == "" {
		return res, fmt.Errorf("series %s:%s: not a series source", source, id)
	}
	name := strings.TrimSpace(sr.Name)
	if name == "" {
		return res, fmt.Errorf("%w: series %s:%s with no name", ErrIncomplete, source, id)
	}
	// A member the provider sent without a title or ID is left out, not
	// the whole series.
	members := slices.DeleteFunc(slices.Clone(sr.Members), func(m provider.SeriesMember) bool {
		return memberWork(source, m).complete() != nil
	})
	err := s.tx(ctx, func(tx *sql.Tx) error {
		works := make([]int64, len(members))
		for i, m := range members {
			cw := memberWork(source, m)
			w, created, err := catalogWork(ctx, tx, cw)
			if err != nil {
				return err
			}
			works[i] = w
			var date string
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(release_date, '') FROM works WHERE id = ?`, w).Scan(&date); err != nil {
				return err
			}
			if !created && m.ReleaseDate != "" && !daySettled(source, date, m.ReleaseDate) {
				if _, err := tx.ExecContext(ctx, `UPDATE works SET release_date = ?, updated_at = `+nowSQL+`
					WHERE id = ? AND is_custom = 0 AND release_date IS NOT ?`, string(m.ReleaseDate), w, string(m.ReleaseDate)); err != nil {
					return err
				}
			}
			var unfetched bool
			if err := tx.QueryRowContext(ctx, `SELECT metadata IS NULL FROM works WHERE id = ?`, w).Scan(&unfetched); err != nil {
				return err
			}
			if unfetched {
				res.Unfetched = append(res.Unfetched, w)
			}
		}
		ids := map[string]any{key: idValue(id)}
		if sr.Slug != "" {
			ids[source+"_slug"] = sr.Slug
		}
		idsJSON, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT id FROM collections WHERE user_id IS NULL AND deleted_at IS NULL
			AND CAST(external_ids ->> ? AS TEXT) = ? ORDER BY id LIMIT 1`, "$."+key, id).Scan(&res.CollectionID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			r, err := tx.ExecContext(ctx, `INSERT INTO collections (user_id, name, kind, external_ids, synced_at)
				VALUES (NULL, ?, 'series', ?, `+nowSQL+`)`, name, string(idsJSON))
			if err != nil {
				return err
			}
			if res.CollectionID, err = r.LastInsertId(); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			if _, err := tx.ExecContext(ctx, `UPDATE collections SET name = ?, external_ids = json_patch(external_ids, ?),
				synced_at = `+nowSQL+`, updated_at = CASE WHEN name IS NOT ? THEN `+nowSQL+` ELSE updated_at END WHERE id = ?`,
				name, string(idsJSON), name, res.CollectionID); err != nil {
				return err
			}
		}
		for i, w := range works {
			if _, err := tx.ExecContext(ctx, `INSERT INTO collection_works (collection_id, work_id, position, number) VALUES (?, ?, ?, ?)
				ON CONFLICT (collection_id, work_id) DO UPDATE SET position = excluded.position, number = excluded.number
				WHERE position IS NOT excluded.position OR number IS NOT excluded.number`,
				res.CollectionID, w, i+1, nullString(members[i].Number)); err != nil {
				return err
			}
		}
		kept, err := json.Marshal(works)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM collection_works WHERE collection_id = ? AND work_id NOT IN (SELECT value FROM json_each(?))`,
			res.CollectionID, string(kept))
		return err
	})
	return res, err
}

// idValue is a provider ID as external_ids keep it: a number if it is one.
func idValue(id string) any {
	if n, err := strconv.ParseInt(id, 10, 64); err == nil {
		return n
	}
	return id
}

// SeriesToSync returns the source's series due a read: those of works in
// someone's library with no shared collection yet first, then those last
// read before openCutoff with an entry undated or still to come (on
// today), or before allCutoff at all, stalest first.
func (s *Shared) SeriesToSync(ctx context.Context, source string, openCutoff, allCutoff time.Time, today fuzzy.Date) ([]string, error) {
	key, ok := seriesKeys[source]
	if !ok {
		return nil, fmt.Errorf("%s has no series", source)
	}
	return queryList(ctx, s.q(ctx), scanOne[string], `WITH s AS (SELECT DISTINCT CAST(w.external_ids ->> ?1 AS TEXT) AS sid FROM library_entries e
			JOIN works w ON w.id = e.work_id
			WHERE e.deleted_at IS NULL AND w.deleted_at IS NULL AND w.external_ids ->> ?1 IS NOT NULL)
		SELECT s.sid FROM s
		LEFT JOIN collections c ON c.user_id IS NULL AND c.deleted_at IS NULL AND CAST(c.external_ids ->> ?1 AS TEXT) = s.sid
		WHERE c.synced_at IS NULL OR c.synced_at < CASE WHEN EXISTS (SELECT 1 FROM collection_works cw
				JOIN works m ON m.id = cw.work_id
				WHERE cw.collection_id = c.id AND m.deleted_at IS NULL AND (m.release_date IS NULL OR m.release_date > ?4))
			THEN ?2 ELSE ?3 END
		ORDER BY c.synced_at IS NOT NULL, c.synced_at, s.sid`,
		"$."+key, openCutoff.UTC().Format(tsLayout), allCutoff.UTC().Format(tsLayout), today)
}

// UnsyncedSeries returns the series a work belongs to at source, if it
// has one and it isn't a shared collection yet; else "".
func (s *Shared) UnsyncedSeries(ctx context.Context, workID int64, source string) (string, error) {
	key, ok := seriesKeys[source]
	if !ok {
		return "", nil
	}
	var id string
	err := s.q(ctx).QueryRowContext(ctx, `SELECT CAST(w.external_ids ->> ?1 AS TEXT) FROM works w
		WHERE w.id = ?2 AND w.external_ids ->> ?1 IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM collections c WHERE c.user_id IS NULL AND c.deleted_at IS NULL
			AND CAST(c.external_ids ->> ?1 AS TEXT) = CAST(w.external_ids ->> ?1 AS TEXT) AND c.synced_at IS NOT NULL)`,
		"$."+key, workID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// memberWork is a series member as a catalog work, its titles trimmed
// as CatalogFrom's are.
func memberWork(source string, m provider.SeriesMember) CatalogWork {
	return CatalogWork{Type: m.Type, Title: strings.TrimSpace(m.Title), OriginalTitle: strings.TrimSpace(m.OriginalTitle), ReleaseDate: m.ReleaseDate,
		Source: source, ExternalIDs: map[string]any{source: idValue(m.ID)}}
}
