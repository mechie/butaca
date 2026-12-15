package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Links are a work's IDs at other sites, found through Wikidata
// (works.links): by key, "wikidata", "tmdb", "imdb". They never say where
// the work's data comes from (external_ids does), so refreshes and adds
// ignore them; CatalogEntries uses them to spot a work already in the
// library under another provider.
type Links map[string][]any

// LinkWork is an AniList anime work waiting for its links.
type LinkWork struct {
	ID      int64
	Type    string   // show or movie
	AniList []string // its AniList IDs: the work's, then its seasons'
}

// AnimeWorksToLink returns up to limit live AniList shows and films whose
// links were never looked up, or not since cutoff; never-asked first.
func (s *Shared) AnimeWorksToLink(ctx context.Context, cutoff time.Time, limit int) ([]LinkWork, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (LinkWork, error) {
		var w LinkWork
		var own, seasons string
		if err := r.Scan(&w.ID, &w.Type, &own, &seasons); err != nil {
			return w, err
		}
		w.AniList = []string{own}
		for _, id := range strings.Split(seasons, ",") {
			if id != "" && id != own {
				w.AniList = append(w.AniList, id)
			}
		}
		return w, nil
	}, `SELECT w.id, w.type, CAST(w.external_ids ->> '$.anilist' AS TEXT),
			coalesce((SELECT group_concat(CAST(s.external_ids ->> '$.anilist' AS TEXT)) FROM works s
				WHERE s.parent_id = w.id AND s.deleted_at IS NULL AND s.external_ids ->> '$.anilist' IS NOT NULL), '')
		FROM works w
		WHERE w.type IN ('show', 'movie') AND w.parent_id IS NULL AND w.deleted_at IS NULL AND w.is_custom = 0
		AND w.external_ids ->> '$.anilist' IS NOT NULL
		AND (w.links_at IS NULL OR w.links_at < ?)
		ORDER BY w.links_at IS NOT NULL, w.links_at, w.id
		LIMIT ?`, cutoff.UTC().Format(tsLayout), limit)
}

// SetLinks stores what Wikidata knows of a work's IDs elsewhere, replacing
// what was there; empty links record that it was asked and knew nothing.
func (s *Shared) SetLinks(ctx context.Context, workID int64, links Links) error {
	var v any
	if len(links) > 0 {
		b, err := json.Marshal(links)
		if err != nil {
			return err
		}
		v = string(b)
	}
	_, err := s.q(ctx).ExecContext(ctx, `UPDATE works SET links = ?, links_at = `+nowSQL+` WHERE id = ?`, v, workID)
	return err
}
