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
	"music", "mystery", "nature", "news", "nonfiction", "party", "platform", "psychological", "puzzle",
	"racing", "reality", "role_playing", "romance", "science", "science_fiction", "shooter",
	"simulation", "slice_of_life", "society", "sports", "stealth", "strategy", "supernatural", "survival",
	"technology", "thriller", "trivia", "visual_novel", "war", "western", "young_adult",
}

// IsGenre reports whether id is one of GenreIDs.
func IsGenre(id string) bool { return slices.Contains(GenreIDs, id) }

// GenreCount is how many of a user's live entries have a genre.
type GenreCount struct {
	Genre   string
	Entries int
}

// Genres returns the genres of the user's live entries' works of types
// (any type when none), with how many entries have each, the most common
// first. genre_counts keeps the numbers, so this doesn't read the entries.
func (s *Store) Genres(ctx context.Context, userID int64, types []string) ([]GenreCount, error) {
	where, args := "", []any{userID}
	if len(types) > 0 {
		where = " AND type IN (" + placeholders(len(types)) + ")"
		for _, t := range types {
			args = append(args, t)
		}
	}
	counts, err := queryList(ctx, s.q(ctx), func(r scanner) (GenreCount, error) {
		var g GenreCount
		return g, r.Scan(&g.Genre, &g.Entries)
	}, `SELECT genre, sum(entries) FROM genre_counts WHERE user_id = ?`+where+`
		GROUP BY genre HAVING sum(entries) > 0 ORDER BY 2 DESC, genre`, args...) // #nosec G202 -- where holds placeholders only
	// A work's genres can hold IDs this version doesn't know, from an
	// import or a newer release's mapping; the filter has no name for them.
	return slices.DeleteFunc(counts, func(c GenreCount) bool { return !IsGenre(c.Genre) }), err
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
	"igdb":      `json_type(metadata, '$[0]') = 'object' AND json_type(metadata, '$[0].genres') IS NULL AND json_type(metadata, '$[0].themes') IS NULL`,
}

// GenreSources are the sources whose works fetched before genres were
// asked for are refreshed for them (WorksWithoutGenres).
var GenreSources = []string{"anilist", "hardcover", "igdb"}

// WorksWithoutGenres returns live, top-level works from source (one of
// GenreSources) whose snapshot was fetched before genres were asked for,
// at most limit: for the refresh's backfill. A work with a refresh job
// (internal/refresh's refresh_work, keyed work:<id>) queued or done since
// then is left out. One whose refresh failed (its provider was down, or
// no longer has it) is tried again, after the works not yet tried, the
// oldest failure first, so ones that keep failing don't hold up the rest;
// after three failures it isn't (until those jobs are pruned).
// AniList shows get theirs on their next walk (AnimeShowsToWalk).
func (s *Shared) WorksWithoutGenres(ctx context.Context, source string, limit int) ([]WorkRef, error) {
	missing, ok := genresMissing[source]
	if !ok {
		return nil, fmt.Errorf("no genres backfill for %q", source)
	}
	return queryList(ctx, s.q(ctx), scanWorkRef, `WITH since AS (SELECT applied_at FROM schema_migrations WHERE name = '0035_genres.sql'),
		tried AS (SELECT CAST(substr(key, 6) AS INTEGER) AS work_id, max(done_at IS NULL OR NOT failed) AS settled, max(done_at) AS failed_at, count(*) AS tries
			FROM jobs WHERE kind = 'refresh_work' AND key GLOB 'work:*' AND created_at >= (SELECT applied_at FROM since)
			GROUP BY 1)
		SELECT `+workRefCols("?1")+` FROM works LEFT JOIN tried ON tried.work_id = works.id
		WHERE parent_id IS NULL AND deleted_at IS NULL AND is_custom = 0
		AND external_ids ->> ?1 IS NOT NULL AND metadata IS NOT NULL AND `+missing+`
		AND metadata_at < (SELECT applied_at FROM since) AND NOT coalesce(tried.settled, 0) AND coalesce(tried.tries, 0) < 3
		ORDER BY tried.failed_at NULLS FIRST, id LIMIT ?2`, "$."+source, limit) // #nosec G202 -- missing is one of genresMissing's constants
}
