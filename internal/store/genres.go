package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// GenreIDs are Butaca's genres, the ones genre_names maps providers'
// names onto (0035_genres.sql); pages name each by its message,
// genre.<id>. A test keeps the two lists equal.
var GenreIDs = []string{
	"action", "adventure", "animation", "arcade", "biography", "business", "card_game", "comedy", "crime",
	"documentary", "drama", "family", "fantasy", "fighting", "history", "horror", "indie", "kids", "mecha",
	"music", "mystery", "news", "nonfiction", "party", "platform", "psychological", "puzzle",
	"racing", "reality", "role_playing", "romance", "science", "science_fiction", "shooter",
	"simulation", "slice_of_life", "society", "sports", "stealth", "strategy", "supernatural", "survival",
	"technology", "thriller", "trivia", "visual_novel", "war", "western", "young_adult",
}

// IsGenre reports whether id is one of GenreIDs.
func IsGenre(id string) bool { return slices.Contains(GenreIDs, id) }

// Genres returns the genres of the user's live entries' works, the
// most common first.
func (s *Store) Genres(ctx context.Context, userID int64) ([]string, error) {
	return queryList(ctx, s.q(ctx), scanOne[string], `SELECT g.value
		FROM library_entries e JOIN works w ON w.id = e.work_id, json_each(w.genres) g
		WHERE e.user_id = ? AND e.deleted_at IS NULL
		GROUP BY g.value ORDER BY count(*) DESC, g.value`, userID)
}

// customGenres is a custom work's genres as stored: the known ones, sorted
// and once each, as a JSON list; nil (NULL) for none.
func customGenres(ids []string) any {
	var keep []string
	for _, id := range ids {
		if IsGenre(id) && !slices.Contains(keep, id) {
			keep = append(keep, id)
		}
	}
	if len(keep) == 0 {
		return nil
	}
	slices.Sort(keep)
	b, _ := json.Marshal(keep) // a list of strings always marshals
	return string(b)
}

// genresMissing says, for each source asked for genres only since
// 0035_genres.sql, which of its snapshots were fetched without them.
// IGDB leaves out empty fields, so a game with neither genres nor themes
// is told apart by when it was fetched.
var genresMissing = map[string]string{
	"anilist":   `json_type(metadata, '$.Media') = 'object' AND json_type(metadata, '$.Media.genres') IS NULL`,
	"hardcover": `json_type(metadata, '$.books[0]') = 'object' AND json_type(metadata, '$.books[0].cached_tags') IS NULL`,
	"igdb":      `json_type(metadata, '$[0].genres') IS NULL AND json_type(metadata, '$[0].themes') IS NULL`,
}

// GenreSources are the sources whose works fetched before genres were
// asked for are refreshed for them (WorksWithoutGenres).
var GenreSources = []string{"anilist", "hardcover", "igdb"}

// WorksWithoutGenres returns live, top-level works from source (one of
// GenreSources) whose snapshot was fetched before genres were asked for,
// oldest first, at most limit: for the refresh's backfill. AniList shows
// get theirs on their next walk (AnimeShowsToWalk).
func (s *Shared) WorksWithoutGenres(ctx context.Context, source string, limit int) ([]WorkRef, error) {
	missing, ok := genresMissing[source]
	if !ok {
		return nil, fmt.Errorf("no genres backfill for %q", source)
	}
	return queryList(ctx, s.q(ctx), scanWorkRef, `SELECT `+workRefCols("?1")+` FROM works
		WHERE parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> ?1 IS NOT NULL AND metadata IS NOT NULL AND `+missing+`
		AND metadata_at < (SELECT applied_at FROM schema_migrations WHERE name = '0035_genres.sql')
		ORDER BY id LIMIT ?2`, "$."+source, limit) // #nosec G202 -- missing is one of genresMissing's constants
}
