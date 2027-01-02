package demo

import (
	"encoding/json"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/bgg"
	"github.com/mechie/butaca/internal/provider/comicvine"
	"github.com/mechie/butaca/internal/provider/hardcover"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/provider/openlibrary"
	"github.com/mechie/butaca/internal/provider/podcastindex"
	"github.com/mechie/butaca/internal/provider/tmdb"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
)

func newStore(t *testing.T) (*store.Store, int64) {
	t.Helper()
	d := dbtest.Migrated(t)
	s := &store.Store{DB: d}
	u, err := (&store.Shared{DB: s.DB}).EnsureUser(t.Context(), "demo@example.com", "Demo")
	if err != nil {
		t.Fatal(err)
	}
	return s, u.ID
}

// dump lists what the library holds, leaving out timestamps.
func dump(t *testing.T, s *store.Store) string {
	t.Helper()
	rows, err := s.DB.QueryContext(t.Context(), `
		SELECT w.type || '|' || w.title || '|' || coalesce(w.release_date, '') || '|' || (e.deleted_at IS NOT NULL) || '|' ||
			coalesce((SELECT group_concat(p.status || ',' || coalesce(p.started, '') || ',' || coalesce(p.finished, '') || ',' ||
				coalesce(p.score, '') || ',' || p.is_repeat, ';') FROM passes p WHERE p.entry_id = e.id), '')
		FROM library_entries e JOIN works w ON w.id = e.work_id ORDER BY e.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func TestSeed(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	a, ua := newStore(t)
	if err := Seed(t.Context(), a, ua, now, ""); err != nil {
		t.Fatal(err)
	}
	b, ub := newStore(t)
	if err := Seed(t.Context(), b, ub, now, ""); err != nil {
		t.Fatal(err)
	}
	if da, db := dump(t, a), dump(t, b); da != db {
		t.Errorf("two seeds with the same now differ:\n%s\n---\n%s", da, db)
	}

	// Every work type is there.
	var types []string
	rows, err := a.DB.QueryContext(t.Context(), `SELECT DISTINCT w.type FROM library_entries e JOIN works w ON w.id = e.work_id WHERE w.parent_id IS NULL ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var typ string
		rows.Scan(&typ)
		types = append(types, typ)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	want := slices.Clone(store.WorkTypes)
	slices.Sort(want)
	if !slices.Equal(types, want) {
		t.Errorf("types = %v, want %v", types, want)
	}

	wantNothingLate(t, a, now)
}

// wantNothingLate checks that nothing the user did is dated after now.
func wantNothingLate(t *testing.T, s *store.Store, now time.Time) {
	t.Helper()
	var late int
	if err := s.DB.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM passes WHERE coalesce(finished, started) > ?1)
		+ (SELECT count(*) FROM plays WHERE date > ?1) + (SELECT count(*) FROM activity WHERE date > ?1)`, now.Format(time.DateOnly)).Scan(&late); err != nil {
		t.Fatal(err)
	}
	if late != 0 {
		t.Errorf("%d passes, plays or activity rows are dated after now", late)
	}
}

// The library can be seeded on any day: around New Year too, when what
// was finished lately was finished last year.
func TestSeedDates(t *testing.T) {
	t.Parallel()
	next := time.Now().Year() + 1
	leap := next + (4-next%4)%4
	for _, c := range []struct {
		name   string
		now    time.Time
		ranked string // how many of each type in the ranking of the year (0) and the one before (-1)
	}{
		{"New Year's Eve", time.Date(next-1, 12, 31, 23, 30, 0, 0, time.UTC), "0 book 3, 0 movie 3"},
		{"New Year's Day", time.Date(next, 1, 1, 0, 30, 0, 0, time.UTC), "-1 book 3, -1 movie 3"},
		{"end of January", time.Date(next, 1, 31, 12, 0, 0, 0, time.UTC), "-1 book 3, -1 movie 2, 0 movie 1"},
		{"leap day", time.Date(leap, 2, 29, 12, 0, 0, 0, time.UTC), "-1 book 3, -1 movie 1, 0 movie 2"},
		{"July", time.Date(next, 7, 1, 12, 0, 0, 0, time.UTC), "0 book 3, 0 movie 3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, u := newStore(t)
			if err := Seed(t.Context(), s, u, c.now, ""); err != nil {
				t.Fatal(err)
			}
			wantNothingLate(t, s, c.now)
			var ranked string
			if err := s.DB.QueryRowContext(t.Context(), `SELECT group_concat(line, ', ') FROM (SELECT concat_ws(' ', r.year - ?, w.type, count(*)) AS line
				FROM year_ranks r JOIN library_entries e ON e.id = r.entry_id JOIN works w ON w.id = e.work_id GROUP BY r.year, w.type ORDER BY r.year, w.type)`, c.now.Year()).Scan(&ranked); err != nil {
				t.Fatal(err)
			}
			if ranked != c.ranked {
				t.Errorf("ranked %q, want %q", ranked, c.ranked)
			}
		})
	}
}

// features are what the demo library must hold so every page and state
// can be seen: each query counts rows of user 1's (the only user) that
// show one feature. A new feature adds its data to the seed and a line
// here; a seed change that drops one fails.
var features = []struct{ name, query string }{
	// Where works come from.
	{"a TMDB movie", `SELECT count(*) FROM v_library l JOIN works w ON w.id = l.work_id WHERE l.type = 'movie' AND w.external_ids ->> '$.tmdb' IS NOT NULL`},
	{"a TMDB movie dated to a year", `SELECT count(*) FROM works WHERE metadata ->> '$.release_date' LIKE '%-01-01' AND length(release_date) = 4`},
	{"a TMDB show with seasons", `SELECT count(*) FROM works w WHERE w.parent_id IS NOT NULL AND w.external_ids ->> '$.tmdb' IS NOT NULL`},
	{"a season added by hand, not started", `SELECT count(*) FROM works s WHERE s.is_custom = 1 AND s.parent_id IS NOT NULL AND s.deleted_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM passes p WHERE p.season_work_id = s.id)`},
	{"a Hardcover book", `SELECT count(*) FROM works WHERE external_ids ->> '$.hardcover_slug' IS NOT NULL AND deleted_at IS NULL`},
	{"an Open Library book", `SELECT count(*) FROM works WHERE external_ids ->> '$.openlibrary' IS NOT NULL AND deleted_at IS NULL`},
	{"an AniList manga", `SELECT count(*) FROM works WHERE type = 'comic' AND external_ids ->> '$.anilist' IS NOT NULL`},
	{"a ComicVine volume", `SELECT count(*) FROM works WHERE external_ids ->> '$.comicvine_url' IS NOT NULL`},
	{"an IGDB game", `SELECT count(*) FROM works WHERE external_ids ->> '$.igdb' IS NOT NULL`},
	{"a Podcast Index podcast", `SELECT count(*) FROM works WHERE external_ids ->> '$.podcastindex' IS NOT NULL`},
	{"a BoardGameGeek game", `SELECT count(*) FROM works WHERE external_ids ->> '$.bgg' IS NOT NULL AND metadata ->> '$.type' = 'boardgame'`},
	{"a BoardGameGeek expansion", `SELECT count(*) FROM works WHERE metadata ->> '$.type' = 'boardgameexpansion'`},
	{"a custom work", `SELECT count(*) FROM works WHERE is_custom AND parent_id IS NULL AND deleted_at IS NULL`},
	// Genres: from each source's snapshot, and picked for a custom work;
	// more than the library filter shows before it's opened.
	{"genres from every source that has them", `SELECT count(DISTINCT v.vocabulary) = 6 FROM v_metadata_genres v JOIN genre_names n ON n.vocabulary = v.vocabulary AND n.key = v.key`},
	{"a show's TV-only genre", `SELECT count(*) FROM v_metadata_genres v JOIN works w ON w.id = v.work_id WHERE v.vocabulary = 'tmdb' AND v.key IN ('10765', '10766') AND w.type = 'show'`},
	{"an anime show's genres from its walk", `SELECT count(*) FROM works WHERE metadata ->> '$.anilist_chain' IS NOT NULL AND genres IS NOT NULL`},
	{"a custom work with genres", `SELECT count(*) FROM works WHERE is_custom AND custom_genres IS NOT NULL AND deleted_at IS NULL`},
	{"more genres than the filter peeks at", `SELECT count(DISTINCT g.value) > 12 FROM v_library l JOIN works w ON w.id = l.work_id, json_each(w.genres) g`},
	{"a provider's genre not on Butaca's list", `SELECT count(*) FROM v_unmapped_genres`},
	{"genres matched by ID, under the provider's names", `SELECT count(*) = 0 FROM v_metadata_genres v JOIN genre_names n ON n.vocabulary = v.vocabulary AND n.key = v.key WHERE n.name IS NOT NULL AND n.name <> v.name`},
	{"a title that wraps three times", `SELECT count(*) FROM v_library WHERE length(title) > 100 AND status = 'in_progress'`},
	{"a title of every type with no cover (the ticket placeholder with each glyph)", `SELECT count(DISTINCT l.type) = 9 FROM v_library l JOIN works w ON w.id = l.work_id WHERE w.cover_path IS NULL`},
	{"a title of two letters, under way with no cover or year", `SELECT count(*) FROM v_library l JOIN works w ON w.id = l.work_id WHERE length(l.title) <= 2 AND l.status = 'in_progress' AND w.cover_path IS NULL AND w.release_date IS NULL`},
	{"a long custom title in the backlog", `SELECT count(*) FROM v_library l JOIN works w ON w.id = l.work_id WHERE w.is_custom AND length(l.title) > 50 AND l.in_backlog`},
	{"a custom work whose type was changed", `SELECT count(*) FROM change_log WHERE table_name = 'works' AND op = 'update' AND before ->> '$.type' <> after ->> '$.type'`},
	{"a custom show with a season added by hand", `SELECT count(*) FROM works s JOIN works p ON p.id = s.parent_id WHERE p.is_custom AND s.sort_index = 2`},
	// What provider works carry.
	{"a Catalan title", `SELECT count(*) FROM works WHERE titles ->> '$.ca' IS NOT NULL`},
	{"titles with accents, to search without them", `SELECT count(*) > 1 FROM v_library WHERE title || coalesce(original_title, '') || coalesce(titles, '') GLOB '*[à-ōÀ-Ö]*'`},
	{"an original title", `SELECT count(*) FROM works WHERE original_title IS NOT NULL AND parent_id IS NULL`},
	{"a long description (folded behind More)", `SELECT count(*) FROM works WHERE length(metadata ->> '$.overview') > 160`},
	{"a description with a bare link", `SELECT count(*) FROM works WHERE metadata ->> '$.overview' LIKE '%https://%'`},
	{"a provider work with no description", `SELECT count(*) FROM works WHERE external_ids ->> '$.tmdb' IS NOT NULL AND metadata ->> '$.overview' = ''`},
	{"an IMDb link", `SELECT count(*) FROM works WHERE external_ids ->> '$.imdb' IS NOT NULL`},
	{"a MyAnimeList link", `SELECT count(*) FROM works WHERE external_ids ->> '$.mal' IS NOT NULL`},
	{"a Steam store link", `SELECT count(*) FROM works WHERE external_ids ->> '$.steam' IS NOT NULL`},
	{"an Apple Podcasts link", `SELECT count(*) FROM works WHERE external_ids ->> '$.itunes' IS NOT NULL`},
	{"links found through Wikidata", `SELECT count(*) FROM works WHERE links ->> '$.imdb' IS NOT NULL AND links_at IS NOT NULL`},
	{"an anime show walked into its chain", `SELECT count(*) FROM works WHERE metadata ->> '$.anilist_chain' IS NOT NULL`},
	{"a shared collection (anime show and film)", `SELECT count(*) FROM collections WHERE user_id IS NULL AND external_ids ->> '$.anilist' IS NOT NULL`},
	{"a shared Hardcover series", `SELECT count(*) FROM collections WHERE user_id IS NULL AND external_ids ->> '$.hardcover_series' IS NOT NULL AND synced_at IS NOT NULL`},
	{"a shared TMDB collection", `SELECT count(*) FROM collections WHERE user_id IS NULL AND external_ids ->> '$.tmdb_collection' IS NOT NULL`},
	{"an entry between a series' books", `SELECT count(*) FROM collection_works WHERE number LIKE '%.%'`},
	{"a series entry announced, undated", `SELECT count(*) FROM collection_works cw JOIN works w ON w.id = cw.work_id
		WHERE cw.number IS NOT NULL AND w.release_date IS NULL`},
	{"news in a series: an entry out since", `SELECT count(*) FROM collection_works cw JOIN works w ON w.id = cw.work_id
		WHERE cw.number = '2.5' AND w.release_date > date('now', '-60 days')`},
	{"a series entry not in the library, fetched (Add's sheet describes it)", `SELECT count(*) FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
		JOIN works w ON w.id = cw.work_id WHERE c.user_id IS NULL AND w.metadata ->> '$.books[0].description' <> ''
		AND NOT EXISTS (SELECT 1 FROM library_entries e WHERE e.work_id = w.id)`},
	{"a series the user stopped following", `SELECT count(*) FROM series_follows WHERE muted_at IS NOT NULL`},
	{"a series entry still to come", `SELECT count(*) FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
		JOIN works w ON w.id = cw.work_id WHERE c.external_ids ->> '$.tmdb_collection' IS NOT NULL AND w.release_date > date('now')`},
	// Passes.
	{"a pass in progress", `SELECT count(*) FROM v_passes WHERE status = 'in_progress' AND NOT ongoing`},
	{"a pass in progress with a companion and a score (the done sheet shows them)", `SELECT count(*) FROM v_passes p
		WHERE status = 'in_progress' AND score IS NOT NULL AND EXISTS (SELECT 1 FROM pass_people pp WHERE pp.pass_id = p.id)`},
	{"an ongoing pass", `SELECT count(*) FROM v_passes WHERE ongoing`},
	{"a paused pass", `SELECT count(*) FROM v_passes WHERE status = 'paused'`},
	{"more stalled passes than Stats lists at first", `SELECT count(*) >= 5 FROM v_passes WHERE status = 'paused' AND CAST(substr(started, 1, 4) AS INT) <= (SELECT max(CAST(substr(started, 1, 4) AS INT)) FROM v_passes) - 3`},
	{"a pass given up", `SELECT count(*) FROM v_passes WHERE status = 'dropped'`},
	{"home's last four finished hold a score, Rate and a pass given up", `SELECT count(DISTINCT CASE WHEN status = 'dropped' THEN 'status'
		WHEN score IS NULL THEN 'rate' ELSE 'score' END) = 3 FROM (SELECT status, score FROM v_passes WHERE status IN ('done', 'dropped')
		ORDER BY coalesce(finished, started) DESC LIMIT 4)`},
	{"an unscored finished pass (for /rate)", `SELECT count(*) FROM v_passes WHERE status = 'done' AND score IS NULL AND NOT score_declined`},
	{"a pass the user won't score", `SELECT count(*) FROM v_passes WHERE score_declined`},
	{"a board game the user won't score", `SELECT count(*) FROM library_entries WHERE score_declined AND deleted_at IS NULL`},
	{"a flagged rewatch", `SELECT count(*) FROM v_passes WHERE is_repeat`},
	{"a recorded rewatch", `SELECT count(*) FROM v_library WHERE repeated AND pass_count > 1`},
	{"pass notes", `SELECT count(*) FROM v_passes WHERE notes IS NOT NULL`},
	{"notes with every kind of Markdown (strong, em, strikethrough, spoiler, lists, links, quote)", `SELECT count(*) FROM passes
		WHERE notes LIKE '%**%**%' AND notes LIKE '%~~%~~%' AND notes LIKE '%||%||%' AND notes LIKE '%' || char(10) || '- %'
		AND notes LIKE '%' || char(10) || '1. %' AND notes LIKE '%](https://%' AND notes LIKE '%<https://%>%'
		AND notes LIKE '%' || char(10) || '> %'`},
	{"notes with markup that stays text (HTML, a javascript: link, a path, a long URL)", `SELECT count(*) FROM collections
		WHERE notes LIKE '%<script>%' AND notes LIKE '%](javascript:%' AND notes LIKE '%](/../%' AND notes LIKE '%https://_______________________________________________________________%'`},
	{"progress", `SELECT count(*) FROM v_passes WHERE progress IS NOT NULL`},
	{"a book format", `SELECT count(*) FROM v_passes WHERE format = 'audio'`},
	{"a film format", `SELECT count(*) FROM v_passes WHERE format = 'cinema'`},
	{"a game beaten", `SELECT count(*) FROM v_passes WHERE completion = 'beaten'`},
	{"a game 100%'d", `SELECT count(*) FROM v_passes WHERE completion = '100%'`},
	{"an endless game", `SELECT count(*) FROM v_passes WHERE completion = 'endless'`},
	{"games on Steam, another store and a disc", `SELECT count(DISTINCT service) >= 3 FROM v_passes WHERE service IN ('steam', 'gog', 'physical')`},
	{"a game owned on three stores, Steam's own list one", `SELECT count(*) FROM (SELECT 1 FROM v_owned GROUP BY user_id, entry_id HAVING count(DISTINCT service) >= 3 AND sum(via = 'sync') > 0)`},
	{"a game in the backlog owned on several stores", `SELECT count(*) FROM (SELECT 1 FROM v_owned o JOIN library_entries e ON e.id = o.entry_id WHERE e.in_backlog GROUP BY o.entry_id HAVING count(DISTINCT service) > 1)`},
	{"a physical copy that says its console", `SELECT count(*) FROM entry_owned WHERE service = 'physical' AND platform IS NOT NULL`},
	{"a game no longer owned where it was played", `SELECT count(*) FROM entry_owned o JOIN v_passes p ON p.entry_id = o.entry_id AND p.service = o.service WHERE o.state = 'not_owned'`},
	{"a game owned nowhere", `SELECT count(*) FROM v_library l WHERE type = 'game' AND entry_id NOT IN (SELECT entry_id FROM v_owned)`},
	{"playthroughs with no store, of a game owned on one and of one on several", `SELECT count(DISTINCT n) > 1 FROM (SELECT min(2, count(DISTINCT o.service)) AS n
		FROM v_passes p JOIN v_owned o ON o.entry_id = p.entry_id WHERE p.service IS NULL GROUP BY p.id)`},
	{"an assistant's action on several games", `SELECT count(*) FROM agent_actions WHERE tool = 'set_owned' AND count > 1`},
	{"a recommender an assistant noted", `SELECT count(*) FROM agent_actions a JOIN change_log c ON c.id BETWEEN a.first_change AND a.last_change
		WHERE a.tool = 'add_recommender' AND c.table_name = 'recommendations'`},
	{"a game over 50 hours", `SELECT count(*) FROM v_passes WHERE hours > 50`},
	{"a person's name with an accent", `SELECT count(*) FROM people WHERE deleted_at IS NULL AND name GLOB '*[à-ō]*'`},
	{"companions", `SELECT count(*) FROM pass_people`},
	{"a live event still to go to", `SELECT count(*) FROM v_library WHERE type = 'live_event' AND in_backlog AND pass_count = 0`},
	{"live events in two cities", `SELECT count(DISTINCT details ->> '$.city') - 1 FROM v_passes WHERE details ->> '$.city' IS NOT NULL`},
	{"activity with a note", `SELECT count(*) FROM activity WHERE note IS NOT NULL AND deleted_at IS NULL`},
	{"activity in a year its pass already gives", `SELECT count(*) FROM activity a JOIN passes p ON p.id = a.pass_id
		WHERE a.year = p.started_year AND a.note IS NULL AND a.deleted_at IS NULL`},
	{"activity in a year no pass gives", `SELECT count(*) FROM activity a WHERE a.note IS NULL AND a.deleted_at IS NULL
		AND a.year NOT IN (SELECT year FROM v_entry_years y WHERE y.entry_id = a.entry_id AND y.via <> 'activity')`},
	{"a season of a show finished and one not", `SELECT count(*) FROM v_library WHERE seasons_done > 0 AND seasons_done < seasons_total`},
	{"a show with seasons watched whole, more than once", `SELECT count(*) FROM v_library l WHERE l.seasons_total > 0 AND l.seasons_done = 0
		AND (SELECT count(*) FROM v_passes p WHERE p.entry_id = l.entry_id AND p.season_work_id IS NULL AND p.status = 'done') > 1`},
	{"a show rewatched after every season was done", `SELECT count(*) FROM v_library WHERE type = 'show' AND seasons_total > 0
		AND seasons_done = seasons_total AND status = 'in_progress'`},
	{"a season watched twice", `SELECT count(*) FROM (SELECT 1 FROM passes WHERE season_work_id IS NOT NULL AND status = 'done' AND deleted_at IS NULL
		GROUP BY season_work_id HAVING count(*) > 1)`},
	{"a season under way that isn't still coming out", `SELECT count(*) FROM passes WHERE season_work_id IS NOT NULL AND status = 'in_progress' AND NOT ongoing AND deleted_at IS NULL`},
	{"a season finished without a score", `SELECT count(*) FROM passes WHERE season_work_id IS NOT NULL AND status = 'done' AND score IS NULL AND deleted_at IS NULL`},

	// Lengths (works.minutes and friends).
	{"a film with a runtime", `SELECT count(*) FROM v_library l JOIN works w ON w.id = l.work_id WHERE l.type = 'movie' AND w.minutes > 0`},
	{"a film with a runtime of hours", `SELECT count(*) FROM works WHERE type = 'movie' AND minutes >= 180`},
	{"a provider film of no known runtime", `SELECT count(*) FROM works WHERE type = 'movie' AND is_custom = 0 AND metadata IS NOT NULL AND minutes IS NULL`},
	{"an anime film with a runtime", `SELECT count(*) FROM works WHERE type = 'movie' AND external_ids ->> '$.anilist' IS NOT NULL AND minutes > 0`},
	{"a season aired whole", `SELECT count(*) FROM works WHERE parent_id IS NOT NULL AND episodes > 0 AND aired_episodes = episodes`},
	{"a season airing, of a known total", `SELECT count(*) FROM works WHERE parent_id IS NOT NULL AND aired_episodes > 0 AND episodes > aired_episodes`},
	{"a season airing, of no known total", `SELECT count(*) FROM works WHERE parent_id IS NOT NULL AND aired_episodes > 0 AND episodes IS NULL`},
	{"a season listed with no episodes out", `SELECT count(*) FROM works WHERE parent_id IS NOT NULL AND aired_episodes = 0`},
	{"a show of ten hours or more", `SELECT count(*) FROM works WHERE type = 'show' AND parent_id IS NULL AND minutes >= 600`},
	{"a season announced, not out yet", `SELECT count(*) FROM works WHERE parent_id IS NOT NULL AND release_date > '2026-10-31' AND deleted_at IS NULL`},
	{"a TMDB season announced with no air date or episodes", `SELECT count(*) FROM works sh, json_each(sh.metadata, '$.seasons') j
		WHERE j.value ->> 'season_number' > 0 AND j.value ->> 'air_date' = '' AND j.value ->> 'episode_count' = 0`},
	{"a show picked on AniList in Fix match, whose seasons are split otherwise", `SELECT count(*) FROM works a JOIN works t ON t.title = a.title AND t.external_ids ->> '$.tmdb' IS NOT NULL
		JOIN library_entries e ON e.work_id = t.id JOIN v_passes p ON p.entry_id = e.id AND p.season_work_id IS NOT NULL
		WHERE a.type = 'show' AND a.external_ids ->> '$.anilist' IS NOT NULL AND NOT EXISTS (SELECT 1 FROM library_entries x WHERE x.work_id = a.id)
			AND (SELECT count(*) FROM works s WHERE s.parent_id = a.id) > (SELECT count(*) FROM works s WHERE s.parent_id = t.id)`},
	{"an anime show whose walk is still to run", `SELECT count(*) FROM jobs j JOIN works w ON j.key = 'work:' || w.id
		WHERE j.kind = 'anilist_walk' AND j.done_at IS NULL AND w.metadata ->> '$.anilist_chain' IS NULL`},
	// Stats over time (internal/store/stats_time.go).
	{"a book finished this year with a page count (pages read)", `SELECT count(*) FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE w.type = 'book' AND p.status = 'done' AND p.finished_year = 2026 AND CAST(w.metadata ->> '$.books[0].pages' AS INTEGER) > 0`},
	{"a book finished this year with no page count (pages read is partial)", `SELECT count(*) FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE w.type = 'book' AND p.status = 'done' AND p.finished_year = 2026 AND w.metadata ->> '$.books[0].pages' IS NULL`},
	{"an audiobook finished this year with hours logged (audiobook time, not pages)", `SELECT count(*) FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE w.type = 'book' AND p.status = 'done' AND p.finished_year = 2026 AND p.format = 'audio' AND p.hours > 0`},
	{"a Hardcover book with no page count, sent as null", `SELECT count(*) FROM works
		WHERE external_ids ->> '$.hardcover' IS NOT NULL AND json_type(metadata, '$.books[0].pages') = 'null'`},
	{"a finish with only a year (a review's undated finishes)", `SELECT count(*) FROM v_passes WHERE status = 'done' AND length(finished) = 4`},
	{"a title finished this year with only the year (this year's undated line)", `SELECT count(*) FROM v_passes p
		WHERE p.status = 'done' AND p.finished = '2026' AND NOT EXISTS (SELECT 1 FROM v_passes q
			WHERE q.entry_id = p.entry_id AND q.status = 'done' AND q.finished_year = 2026 AND length(q.finished) > 4)`},
	{"a type with three items scored this year (scores by type)", `SELECT count(*) FROM (SELECT w.type FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE p.score IS NOT NULL AND p.finished_year = 2026 GROUP BY w.type HAVING count(DISTINCT p.entry_id) >= 3)`},
	{"days logged in weeks in a row this year (the longest streak)", `WITH d AS (SELECT DISTINCT date(x, '-6 days', 'weekday 1') AS wk FROM (
		SELECT started AS x FROM v_passes UNION SELECT finished FROM v_passes UNION SELECT date FROM activity UNION SELECT date FROM plays)
		WHERE length(x) = 10 AND x LIKE '2026-%') SELECT count(*) FROM d a JOIN d b ON b.wk = date(a.wk, '+7 days')`},
	{"three people shared titles this year (Wrapped's people; TestSeedCovers checks one has a photo)", `SELECT count(*) >= 3 FROM (
		SELECT DISTINCT pp.person_id FROM v_passes p JOIN pass_people pp ON pp.pass_id = p.id WHERE p.finished_year = 2026)`},
	{"9s and 10s this year (Wrapped's score histogram)", `SELECT count(*) FROM v_passes WHERE finished_year = 2026 AND score >= 9`},
	{"a first and a latest finish this year (Wrapped's first and latest)", `SELECT count(DISTINCT finished) >= 2 FROM v_passes
		WHERE status = 'done' AND finished_year = 2026 AND length(finished) = 10`},
	{"a cover download given up", `SELECT count(*) FROM jobs WHERE kind = 'cover' AND failed AND done_at IS NOT NULL`},
	{"provider data months old (the menu offers a refresh)", `SELECT count(*) FROM works
		WHERE external_ids ->> '$.tmdb' IS NOT NULL AND metadata_at < date('now', '-90 days')`},
	{"an AniList candidate as a search lists it (format, episodes, studio)", `SELECT count(*) FROM matches m, json_each(m.candidates) c
		WHERE c.value ->> '$.source' = 'anilist' AND c.value ->> '$.format' = 'TV' AND c.value ->> '$.episodes' > 0 AND c.value ->> '$.hint' <> ''`},
	{"an AniList film candidate (a format with a name per language)", `SELECT count(*) FROM matches m, json_each(m.candidates) c
		WHERE c.value ->> '$.source' = 'anilist' AND c.value ->> '$.format' = 'MOVIE'`},
	{"an AniList season with only a romaji title", `SELECT count(*) FROM works sh, json_each(sh.metadata, '$.anilist_chain.Seasons') j
		JOIN works se ON se.parent_id = sh.id AND se.external_ids ->> '$.anilist' = j.value ->> 'id'
		WHERE j.value ->> 'english' IS NULL AND se.title = j.value ->> 'romaji'`},
	{"a season without a title of its own (shown as Season N, translated)", `SELECT count(*) FROM works
		WHERE parent_id IS NOT NULL AND deleted_at IS NULL AND title = 'Season ' || sort_index`},
	{"an AniList season not yet released, undated", `SELECT count(*) FROM works sh, json_each(sh.metadata, '$.anilist_chain.Seasons') j
		JOIN works se ON se.parent_id = sh.id AND se.external_ids ->> '$.anilist' = j.value ->> 'id'
		WHERE j.value ->> 'status' = 'NOT_YET_RELEASED' AND se.release_date IS NULL`},
	// Board games.
	{"a board game with more plays than its page lists at first", `SELECT count(*) FROM (SELECT 1 FROM plays WHERE deleted_at IS NULL GROUP BY entry_id HAVING count(*) > 3)`}, {"a competitive play won", `SELECT count(*) FROM plays p JOIN play_players pp ON pp.play_id = p.id WHERE pp.is_self AND pp.is_winner`},
	{"a competitive play lost", `SELECT count(*) FROM plays p JOIN play_players pp ON pp.play_id = p.id WHERE p.outcome = 'competitive' AND pp.is_self AND NOT pp.is_winner`},
	{"a co-op win", `SELECT count(*) FROM plays WHERE outcome = 'coop_win' AND deleted_at IS NULL`},
	{"a co-op loss", `SELECT count(*) FROM plays WHERE outcome = 'coop_loss'`},
	{"a play corrected since", `SELECT count(*) FROM change_log WHERE table_name = 'play_players' AND op = 'delete' AND entry_id IS NOT NULL`},
	{"an unfinished play", `SELECT count(*) FROM plays WHERE outcome = 'unfinished'`},
	{"a board game score", `SELECT count(*) FROM library_entries WHERE score IS NOT NULL`},
	{"a score with a decimal (a show's seasons scored apart)", `SELECT count(*) FROM v_library WHERE score <> CAST(score AS INTEGER)`},
	{"a year's score unlike the entry's (rewatched another year)", `SELECT count(*) FROM v_year_score y JOIN v_library l ON l.entry_id = y.entry_id
		WHERE y.score <> l.score`},
	// Around the entries.
	{"a backlog of several types", `SELECT count(DISTINCT type) - 3 FROM v_library WHERE in_backlog`},
	{"a backlog longer than e2e's batch of ten, so it grows", `SELECT count(*) - 10 FROM v_library WHERE in_backlog`},
	{"a film on it that fits in an evening", `SELECT count(*) FROM v_library l JOIN works w ON w.id = l.work_id WHERE l.in_backlog AND l.type = 'movie' AND w.minutes <= 120 AND w.release_date <= date('now')`},
	{"a film on it that doesn't fit in two hours", `SELECT count(*) FROM v_library l JOIN works w ON w.id = l.work_id WHERE l.in_backlog AND l.type = 'movie' AND w.minutes > 120`},
	{"a film on it that would fit but isn't out yet", `SELECT count(*) FROM v_library l JOIN works w ON w.id = l.work_id WHERE l.in_backlog AND l.type = 'movie' AND w.minutes <= 120 AND w.release_date > date('now')`},
	{"a show on it of episodes of known length", `SELECT count(*) FROM v_library l JOIN works w ON w.id = l.work_id WHERE l.in_backlog AND l.type = 'show' AND w.minutes > 0`},
	{"a board game on it of known playing time", `SELECT count(*) FROM v_library l JOIN works w ON w.id = l.work_id WHERE l.in_backlog AND l.type = 'board_game' AND w.metadata ->> '$.playingtime' > 0`},
	{"tags", `SELECT count(*) FROM entry_tags`},
	{"a recommendation by a person", `SELECT count(*) FROM recommendations WHERE person_id IS NOT NULL`},
	{"a recommendation by something else", `SELECT count(*) FROM recommendations WHERE free_text IS NOT NULL`},
	{"a series", `SELECT count(*) FROM collections WHERE kind = 'series' AND user_id IS NOT NULL`},
	{"a franchise", `SELECT count(*) FROM collections WHERE kind = 'franchise'`},
	{"a creator", `SELECT count(*) FROM collections WHERE kind = 'creator'`},
	{"a game announced for a year, no day yet", `SELECT count(*) FROM works WHERE external_ids ->> '$.igdb' IS NOT NULL AND length(release_date) = 4 AND release_date > strftime('%Y', 'now')`},
	{"a game with its IGDB page", `SELECT count(*) FROM works WHERE external_ids ->> '$.igdb_url' IS NOT NULL`},
	{"a custom collection with notes", `SELECT count(*) FROM collections WHERE kind = 'custom' AND notes IS NOT NULL`},
	{"a person with notes", `SELECT count(*) FROM people WHERE notes IS NOT NULL AND deleted_at IS NULL`},
	{"an alias", `SELECT count(*) FROM person_aliases`},
	{"an alias for a group", `SELECT count(*) FROM (SELECT alias FROM person_aliases GROUP BY alias HAVING count(*) > 1)`},
	{"a group that usually comes along (its alias suggested first)", `SELECT count(*) FROM (SELECT pp.pass_id FROM pass_people pp
		JOIN person_aliases a ON a.person_id = pp.person_id AND a.alias = 'the twins' GROUP BY pp.pass_id HAVING count(*) = 2) HAVING count(*) >= 2`},
	{"a merged person, whose notes the other kept", `SELECT count(*) FROM people f JOIN people i ON i.id = f.merged_into
		WHERE f.notes IS NOT NULL AND instr(i.notes, f.notes) > 0`},
	{"this year's ranking", `SELECT count(*) FROM year_ranks WHERE year = 2026`},
	{"saved views", `SELECT count(*) - 1 FROM saved_views`},
	{"an edit to undo", `SELECT count(*) FROM change_log WHERE table_name = 'library_entries' AND op = 'update' AND json_extract(after, '$.notes') IS NOT NULL`},
	{"a backlog move in a history", `SELECT count(*) FROM change_log WHERE table_name = 'library_entries' AND op = 'update'
		AND before ->> 'backlog_rank' IS NOT after ->> 'backlog_rank' AND before ->> 'in_backlog' = after ->> 'in_backlog'`},
	{"news marked seen in a history", `SELECT count(*) FROM change_log WHERE table_name = 'library_entries' AND after ->> 'news_seen_at' IS NOT NULL`},
	{"a rematch in a history", `SELECT count(*) FROM change_log WHERE table_name = 'library_entries' AND op = 'update'
		AND before ->> 'work_id' IS NOT after ->> 'work_id'`},
	{"a change a later one rewrote, with no Undo in its history", `SELECT count(*) FROM change_log a JOIN change_log b ON b.table_name = a.table_name AND b.row_id = a.row_id AND b.id > a.id
		WHERE a.table_name = 'passes' AND a.op = 'update' AND b.op = 'update'
			AND a.before ->> 'score' IS NOT a.after ->> 'score' AND b.before ->> 'score' IS NOT b.after ->> 'score'`},
	{"a history over several days", `SELECT count(DISTINCT substr(at, 1, 10)) - 1 FROM change_log`},
	{"an entry in the Trash", `SELECT count(*) FROM library_entries WHERE deleted_at IS NOT NULL AND merged_into IS NULL`},
	{"a pass in the Trash", `SELECT count(*) FROM passes WHERE deleted_at IS NOT NULL`},
	{"a play in the Trash", `SELECT count(*) FROM plays WHERE deleted_at IS NOT NULL`},
	// Library health (store/health.go).
	{"a pass started before its title came out", `SELECT count(*) FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works w ON w.id = e.work_id
		WHERE p.deleted_at IS NULL AND w.release_date IS NOT NULL AND substr(p.started, 1, 4) < substr(w.release_date, 1, 4)`},
	{"two people with one name, but for an accent", `SELECT count(*) FROM people a JOIN people b ON b.user_id = a.user_id AND b.id > a.id
		AND replace(a.name, 'ë', 'e') = replace(b.name, 'ë', 'e') WHERE a.deleted_at IS NULL AND b.deleted_at IS NULL`},
	{"a person named like another's alias", `SELECT count(*) FROM person_aliases a JOIN people p ON p.user_id = a.user_id
		AND p.name = a.alias AND p.id <> a.person_id AND p.deleted_at IS NULL`},
	{"a title in the library twice, from TMDB and by hand", `SELECT count(*) FROM v_library a JOIN works aw ON aw.id = a.work_id
		JOIN v_library b ON b.title = a.title AND b.type = a.type JOIN works bw ON bw.id = b.work_id AND bw.is_custom AND NOT aw.is_custom
		WHERE aw.external_ids ->> '$.tmdb' IS NOT NULL`},
	{"a watch on both of those, scored otherwise", `SELECT count(*) FROM v_library a JOIN works aw ON aw.id = a.work_id AND NOT aw.is_custom
		JOIN v_library b ON b.title = a.title AND b.type = a.type JOIN works bw ON bw.id = b.work_id AND bw.is_custom
		JOIN v_passes ap ON ap.entry_id = a.entry_id JOIN v_passes bp ON bp.entry_id = b.entry_id AND bp.finished = ap.finished AND bp.score <> ap.score`},
	{"an anime show in the library twice, a season on both and one AniList lacks", `SELECT count(*) FROM library_entries a JOIN works aw ON aw.id = a.work_id AND aw.external_ids ->> '$.anilist' IS NOT NULL
		JOIN works hw ON hw.title = aw.title AND hw.type = 'show' AND hw.is_custom JOIN library_entries h ON h.work_id = hw.id
		JOIN v_passes ap ON ap.entry_id = a.id JOIN v_passes hp ON hp.entry_id = h.id AND hp.finished = ap.finished AND hp.score <> ap.score
		WHERE EXISTS (SELECT 1 FROM v_passes l JOIN works s ON s.id = l.season_work_id WHERE l.entry_id = h.id
			AND s.sort_index > (SELECT max(sort_index) FROM works WHERE parent_id = aw.id AND deleted_at IS NULL))`},
	{"a book in the library from both of its sources", `SELECT count(*) FROM v_library a JOIN works aw ON aw.id = a.work_id
		JOIN v_library b ON b.title = a.title AND b.type = a.type JOIN works bw ON bw.id = b.work_id
		WHERE aw.external_ids ->> '$.openlibrary' IS NOT NULL AND bw.external_ids ->> '$.hardcover' IS NOT NULL`},
	{"a Steam playthrough with no hours", `SELECT count(*) FROM steam_games g JOIN works w ON w.external_ids ->> '$.steam' = g.app_id JOIN library_entries e ON e.work_id = w.id
		JOIN passes p ON p.entry_id = e.id WHERE g.minutes > 0 AND p.status = 'done' AND p.hours IS NULL AND p.started IS NULL`},
	{"a game in progress not played for months", `SELECT count(*) FROM steam_games g JOIN works w ON w.external_ids ->> '$.steam' = g.app_id JOIN library_entries e ON e.work_id = w.id
		JOIN passes p ON p.entry_id = e.id WHERE p.status = 'in_progress' AND julianday('now') - julianday(g.last_played) > 62`},
	{"a finished game with a long break", `SELECT count(*) FROM (SELECT month, lag(month) OVER (PARTITION BY app_id ORDER BY month) AS before FROM steam_months WHERE app_id = 3910017)
		WHERE julianday(month || '-01') - julianday(before || '-01') > 210`},
	{"a problem the user said isn't one", `SELECT count(*) FROM health_dismissals WHERE deleted_at IS NULL`},
	// Imports, matching, Steam.
	{"history from the Keep import", `SELECT count(*) FROM library_entries WHERE source_ref LIKE 'keep:work:%'`},
	{"an AntennaPod import", `SELECT count(*) FROM library_entries WHERE source_ref LIKE 'antennapod:%'`},
	{"a match pending, its job still to run", `SELECT count(*) FROM matches m JOIN jobs j ON j.payload ->> '$.match_id' = m.id AND j.done_at IS NULL WHERE m.status = 'pending'`},
	{"no match pending without a job", `SELECT count(*) = 0 FROM matches m WHERE m.status = 'pending'
		AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.payload ->> '$.match_id' = m.id AND j.done_at IS NULL)`},
	{"matches in review", `SELECT count(*) - 1 FROM matches WHERE status = 'review'`},
	{"a match accepted by the job", `SELECT count(*) FROM matches WHERE status = 'accepted' AND decided_by = 'auto'`},
	{"a match accepted by the user", `SELECT count(*) FROM matches WHERE status = 'accepted' AND decided_by = 'user'`},
	{"a match kept custom", `SELECT count(*) FROM matches WHERE status = 'kept_custom'`},
	{"a match failed", `SELECT count(*) FROM matches WHERE status = 'failed' AND error IS NOT NULL`},
	{"a review candidate with its page by slug", `SELECT count(*) FROM matches m, json_each(m.candidates) c WHERE c.value ->> '$.url' IS NOT NULL`},
	{"a match with a note", `SELECT count(*) FROM matches WHERE status = 'review' AND error IS NOT NULL`},
	{"review candidates the demo site can pick (real Open Library and AniList IDs)", `SELECT count(*) = 2 FROM matches m,
		json_each(m.candidates) c WHERE m.status = 'review' AND c.value ->> '$.id' IN ('OL28570037W', '3990')`},
	{"an anime match with its seasons proposed", `SELECT count(*) FROM matches WHERE proposal ->> '$.chain' IS NOT NULL`},
	{"an anime match whose walk left a note", `SELECT count(*) FROM matches WHERE status = 'review' AND proposal ->> '$.error' IS NOT NULL`},
	{"an anime TMDB work to move to AniList", `SELECT count(*) FROM matches WHERE status = 'review' AND hints ->> '$.from_tmdb' = 1`},
	{"an entry merged into another", `SELECT count(*) FROM library_entries WHERE merged_into IS NOT NULL`},
	{"a finished show with a new season out (the inbox)", `SELECT count(*) FROM v_library l JOIN works s ON s.parent_id = l.work_id
		WHERE l.type = 'show' AND l.status = 'done' AND s.release_date <= date('now') AND s.release_date > l.last_finished
			AND NOT EXISTS (SELECT 1 FROM passes p WHERE p.season_work_id = s.id)`},
	{"a finished show with a season announced, no date yet", `SELECT count(*) FROM v_library l JOIN works s ON s.parent_id = l.work_id
		WHERE l.type = 'show' AND l.status = 'done' AND s.release_date IS NULL AND s.is_custom = 0`},
	{"a Steam ID", `SELECT count(*) FROM users WHERE steam_id IS NOT NULL`},
	{"a Steam game tracked", `SELECT count(*) FROM steam_games g WHERE EXISTS (SELECT 1 FROM works w WHERE CAST(w.external_ids ->> '$.steam' AS TEXT) = CAST(g.app_id AS TEXT))`},
	{"a Steam game in the inbox", `SELECT count(*) FROM steam_games WHERE minutes > 0 AND igdb_id = 9910010`},
	{"a Steam game never played", `SELECT count(*) FROM steam_games WHERE minutes = 0 AND igdb_id IS NOT NULL AND app_id NOT IN (SELECT CAST(external_ids ->> '$.steam' AS INTEGER) FROM works WHERE external_ids ->> '$.steam' IS NOT NULL)`},
	{"more played Steam games in the inbox than All previews", `SELECT count(*) > 3 FROM steam_games WHERE minutes > 0 AND ignored_at IS NULL AND app_id NOT IN (SELECT CAST(external_ids ->> '$.steam' AS INTEGER) FROM works WHERE external_ids ->> '$.steam' IS NOT NULL)`},
	{"Steam play recorded", `SELECT count(*) > 3 FROM steam_playtime`},
	{"Steam play added to a playthrough", `SELECT count(*) FROM steam_playtime WHERE state = 'added'`},
	{"Steam play of a finished game", `SELECT count(*) FROM steam_playtime WHERE state = 'waiting' AND app_id = 3910001`},
	{"Steam play of a paused one", `SELECT count(*) FROM steam_playtime WHERE state = 'waiting' AND app_id = 3910004`},
	{"Steam play that could go to two playthroughs", `SELECT count(*) FROM steam_playtime WHERE state = 'waiting' AND app_id = 3910016`},
	{"Steam play of a game with no playthrough", `SELECT count(*) FROM steam_playtime WHERE state = 'waiting' AND app_id = 3910007`},
	{"a Steam game played in several years", `SELECT count(*) FROM (SELECT app_id FROM steam_months GROUP BY app_id HAVING count(DISTINCT substr(month, 1, 4)) > 1)`},
	{"a Steam game played on one day alone", `SELECT count(*) FROM (SELECT app_id FROM steam_playtime GROUP BY app_id HAVING count(*) = 1 AND sum(minutes) = (SELECT minutes FROM steam_games g WHERE g.app_id = steam_playtime.app_id))`},
	{"a Steam game played on two", `SELECT count(*) FROM (SELECT app_id FROM steam_playtime GROUP BY app_id HAVING count(*) = 2 AND sum(minutes) = (SELECT minutes FROM steam_games g WHERE g.app_id = steam_playtime.app_id))`},
	{"a Steam game played in one month, before days were recorded", `SELECT count(*) FROM (SELECT app_id FROM steam_months GROUP BY app_id HAVING count(*) = 1) WHERE app_id NOT IN (SELECT app_id FROM steam_playtime)`},
	{"a Steam game played nearly every month, and most days", `SELECT count(*) FROM (SELECT app_id FROM steam_months GROUP BY app_id HAVING count(*) > 40) WHERE app_id IN (SELECT app_id FROM steam_playtime GROUP BY app_id HAVING count(*) > 20)`},
	{"a Steam game with a year without play", `SELECT count(*) FROM (SELECT app_id FROM steam_months GROUP BY app_id
		HAVING count(DISTINCT substr(month, 1, 4)) <= max(substr(month, 1, 4)) - min(substr(month, 1, 4)))`},
	{"a Steam game played mostly in one month", `SELECT count(*) FROM (SELECT app_id FROM steam_months GROUP BY app_id HAVING count(*) > 5 AND max(minutes) > 0.9 * sum(minutes))`},
	{"a Steam game played mostly before Steam's months", `SELECT count(*) FROM steam_games g WHERE minutes > 2 * (SELECT sum(minutes) FROM steam_months m WHERE m.app_id = g.app_id)`},
	{"Steam play while syncs were missed", `SELECT count(*) FROM steam_playtime WHERE julianday(seen_at) - julianday(since) > 3`},
	{"a Steam game ignored", `SELECT count(*) FROM steam_games WHERE ignored_at IS NOT NULL`},
	{"a wishlist game out since it was first seen", `SELECT count(*) FROM steam_wishlist WHERE release <= date('now') AND release > seen_at AND app_id = 3910021`},
	{"one out and on the backlog", `SELECT count(*) FROM steam_wishlist g JOIN works w ON w.external_ids ->> '$.steam' = CAST(g.app_id AS TEXT)
		JOIN library_entries e ON e.work_id = w.id AND e.in_backlog = 1 WHERE g.release <= date('now') AND g.release > g.seen_at`},
	{"more wishlist games to offer than All previews", `SELECT count(*) > 3 FROM steam_wishlist WHERE release < seen_at AND skipped_at IS NULL`},
	{"a wishlist game with its day", `SELECT count(*) FROM steam_wishlist WHERE length(release) = 10 AND release > date('now')`},
	{"one with only a quarter", `SELECT count(*) FROM steam_wishlist WHERE quarter IS NOT NULL`},
	{"one to be announced", `SELECT count(*) FROM steam_wishlist WHERE unreleased = 1`},
	{"one skipped", `SELECT count(*) FROM steam_wishlist WHERE skipped_at IS NOT NULL`},
	{"a wishlist game on another store too", `SELECT count(*) FROM store_wishes g JOIN steam_wishlist s USING (user_id, igdb_id)`},
	{"one out there since it was first seen", `SELECT count(*) FROM store_wishes WHERE out_at IS NOT NULL`},
	{"one out there already", `SELECT count(*) FROM store_wishes WHERE NOT coming AND out_at IS NULL AND skipped_at IS NULL`},
	{"one with its day there, and the store's own cover", `SELECT count(*) FROM store_wishes WHERE coming AND release > date('now') AND igdb_id IS NULL AND store_cover IS NOT NULL`},
	{"one there to be announced", `SELECT count(*) FROM store_wishes WHERE coming AND release IS NULL`},
	{"one there skipped", `SELECT count(*) FROM store_wishes WHERE skipped_at IS NOT NULL`},
	{"a Steam game IGDB wasn't asked about", `SELECT count(*) FROM steam_games WHERE matched_at IS NULL`},
	{"a game with achievements locked and unlocked", `SELECT count(*) FROM v_steam_progress WHERE unlocked > 0 AND NOT complete`},
	{"a game with every achievement unlocked, and no pass at 100%", `SELECT count(*) FROM v_steam_progress sp WHERE sp.complete
		AND EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = sp.entry_id AND p.status = 'done')
		AND NOT EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = sp.entry_id AND p.completion = '100%')`},
	{"a game played on Steam with nothing logged", `SELECT count(*) FROM v_steam_games g WHERE g.minutes > 0
		AND NOT EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = g.entry_id)`},
	{"a game close to 100%", `SELECT count(*) FROM v_steam_progress WHERE NOT complete AND unlocked * 100 >= achievements * 80`},
	{"a game with more achievements than a list shows at once", `SELECT count(*) FROM v_steam_progress WHERE achievements > 50`},
	{"a rare achievement unlocked", `SELECT count(*) FROM steam_unlocks u JOIN steam_achievements a USING (app_id, key) WHERE a.rarity >= 1 AND a.rarity < 10`},
	{"one of the rarest unlocked", `SELECT count(*) FROM steam_unlocks u JOIN steam_achievements a USING (app_id, key) WHERE a.rarity < 1`},
	{"an achievement next to no one has", `SELECT count(*) FROM steam_achievements WHERE rarity = 0`},
	{"an achievement of unknown rarity", `SELECT count(*) FROM steam_achievements WHERE rarity IS NULL`},
	{"a hidden achievement locked", `SELECT count(*) FROM steam_achievements a WHERE a.hidden = 1 AND NOT EXISTS (SELECT 1 FROM steam_unlocks u WHERE u.app_id = a.app_id AND u.key = a.key)`},
	{"an achievement unlocked without a date", `SELECT count(*) FROM steam_unlocks WHERE unlocked_at IS NULL`},
	{"a Steam game in the inbox with every achievement unlocked", `SELECT count(*) FROM steam_games WHERE app_id = 3910014 AND unlocked = achievements AND unlocked > 0`},
	{"Steam hours on a pass", `SELECT count(*) FROM v_passes WHERE platform = 'PC' AND hours = 13.5`},
	{"a finished game with no hours", `SELECT count(*) FROM v_passes p JOIN works w ON w.id = p.work_id WHERE w.type = 'game' AND p.status = 'done' AND p.hours IS NULL`},
	{"hours on a playthrough with no platform", `SELECT count(*) FROM v_passes WHERE coalesce(platform, '') = '' AND hours > 0`},
	{"a game gone back to this month after more than a year, the Replays between read", `SELECT (SELECT count(DISTINCT year) FROM steam_years WHERE read_at IS NOT NULL) >= 3
		AND count(*) FROM steam_months m WHERE julianday('now') - julianday(m.month || '-01') > 400
		AND EXISTS (SELECT 1 FROM steam_playtime p WHERE p.app_id = m.app_id)
		AND NOT EXISTS (SELECT 1 FROM steam_months n WHERE n.app_id = m.app_id AND n.month > m.month)`},
	{"a game gone back to after a year or two", `SELECT count(*) FROM steam_months m WHERE 12 < (SELECT 12 * (substr(n.month, 1, 4) - substr(m.month, 1, 4)) + substr(n.month, 6) - substr(m.month, 6)
		FROM steam_months n WHERE n.app_id = m.app_id AND n.month > m.month ORDER BY n.month LIMIT 1)`},
	{"an assistant connected for a while", `SELECT count(*) FROM oauth_grants WHERE client_id IS NOT NULL AND expires_at < '9999'`},
	{"a token without an end", `SELECT count(*) FROM oauth_grants WHERE client_id IS NULL AND expires_at >= '9999'`},
	{"two tokens with one name", `SELECT count(*) FROM (SELECT name FROM oauth_grants WHERE client_id IS NULL GROUP BY name HAVING count(*) > 1)`},
	{"a token never used", `SELECT count(*) FROM oauth_grants WHERE client_id IS NULL AND used_at IS NULL`},
	{"an assistant that may change the library", `SELECT count(*) FROM oauth_grants WHERE scope LIKE '%library:write%'`},
	{"a revoked assistant with activity", `SELECT count(*) FROM oauth_grants g WHERE revoked_at IS NOT NULL AND client_id IS NOT NULL AND EXISTS (SELECT 1 FROM agent_actions a WHERE a.grant_id = g.id)`},
	{"an expired token", `SELECT count(*) FROM oauth_grants WHERE client_id IS NULL AND revoked_at IS NULL AND expires_at < '9999' AND julianday(expires_at) < julianday('now')`},
	{"an assistant's action, and one undone", `SELECT count(*) = 2 FROM (SELECT DISTINCT undone_at IS NULL FROM agent_actions)`},
	{"an assistant's action changed since, with no Undo", `SELECT count(*) FROM agent_actions a JOIN change_log c ON c.id > a.last_change AND c.table_name = 'passes' AND c.op = 'update'
		AND c.row_id IN (SELECT row_id FROM change_log r WHERE r.id BETWEEN a.first_change AND a.last_change AND r.table_name = 'passes' AND r.op = 'insert') WHERE a.undone_at IS NULL`},
	{"an assistant's change in an entry's history", `SELECT count(*) FROM agent_actions a JOIN change_log c ON c.id BETWEEN a.first_change AND a.last_change WHERE c.table_name = 'pass_people'`},
	{"a Steam game in the inbox with its IGDB cover", `SELECT count(*) FROM steam_games WHERE minutes > 0 AND igdb_id = 9910010 AND cover_url <> ''`},
	{"store accounts read, signed out and brought in a file", `SELECT count(*) = 1 AND sum(connected) >= 3 FROM (SELECT user_id, sum(secret IS NOT NULL) AS connected
		FROM store_accounts GROUP BY user_id HAVING max(signed_out_at IS NOT NULL) AND max(secret IS NULL))`},
	{"a store account last read days ago", `SELECT count(*) FROM store_accounts WHERE signed_out_at IS NOT NULL AND date(synced_at) < date('now')`},
	{"a game owned on another store by its account's list", `SELECT count(*) FROM v_owned WHERE via = 'sync' AND service = 'gog'`},
	{"a game owned on another store by a file", `SELECT count(*) FROM v_owned o WHERE via = 'sync' AND service <> 'steam' AND service NOT IN (SELECT service FROM store_accounts WHERE secret IS NOT NULL)`},
	{"a game tracked that's only in a bundle", `SELECT count(*) FROM v_store_games v JOIN store_games g USING (user_id, service, game_id) WHERE g.bundled`},
	{"an untracked game on two stores", `SELECT count(*) FROM (SELECT 1 FROM store_games WHERE igdb_id = 9910020 GROUP BY user_id HAVING count(*) = 2)`},
	{"an untracked game on Steam and another store", `SELECT count(*) FROM store_games g JOIN steam_games s USING (user_id, igdb_id) WHERE s.igdb_id = 9910010`},
	{"an untracked store game with a cover", `SELECT count(*) FROM store_games WHERE igdb_cover IS NOT NULL AND (igdb_id, user_id) NOT IN (SELECT CAST(w.external_ids ->> '$.igdb' AS INTEGER), e.user_id
		FROM works w JOIN library_entries e ON e.work_id = w.id WHERE w.external_ids ->> '$.igdb' IS NOT NULL)`},
	{"a store game with the store's own cover", `SELECT count(*) FROM store_games WHERE igdb_id IS NULL AND store_cover IS NOT NULL`},
	{"a store game IGDB doesn't have", `SELECT count(*) FROM store_games WHERE matched_at IS NOT NULL AND igdb_id IS NULL AND NOT bundled`},
	{"a store game IGDB wasn't asked about", `SELECT count(*) FROM store_games WHERE matched_at IS NULL`},
	{"a store game ignored", `SELECT count(*) FROM store_games WHERE ignored_at IS NOT NULL`},
	{"a store game never played", `SELECT count(*) FROM store_games WHERE minutes = 0 AND ignored_at IS NULL AND NOT bundled`},
	{"an untracked game that's only in a bundle", `SELECT count(*) FROM store_games g WHERE bundled AND NOT EXISTS (SELECT 1 FROM v_store_games v WHERE v.service = g.service AND v.game_id = g.game_id)`},
	{"a Steam game in the inbox matched, IGDB has no cover", `SELECT count(*) FROM steam_games WHERE minutes > 0 AND igdb_id IS NOT NULL AND cover_url = ''
		AND app_id NOT IN (SELECT CAST(external_ids ->> '$.steam' AS INTEGER) FROM works WHERE external_ids ->> '$.steam' IS NOT NULL)`},
}

func TestSeedFeatures(t *testing.T) {
	t.Parallel()
	s, u := newStore(t)
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	if err := Seed(t.Context(), s, u, now, ""); err != nil {
		t.Fatal(err)
	}
	// The library is seeded at a fixed date, so a query's 'now' is that
	// date rather than the clock's: dates relative to it don't go stale.
	today := "'" + now.Format(time.DateOnly) + "'"
	for _, f := range features {
		var n int
		query := strings.ReplaceAll(f.query, "'now'", today)
		if err := s.DB.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
			t.Errorf("%s: %v", f.name, err)
			continue
		}
		if n <= 0 {
			t.Errorf("the demo has no %s", f.name)
		}
	}
	// What's missing, as Library's filters find it.
	for name, f := range map[string]store.Filter{
		"service": {Service: store.None}, "platform": {Platform: store.None}, "completion": {Completion: store.None},
		"format": {Format: store.None}, "city": {City: store.None}, "finish date": {NoFinish: true}, "hours": {NoHours: true},
	} {
		if rows, err := s.Library(t.Context(), u, f); err != nil || len(rows) == 0 {
			t.Errorf("the demo has nothing with no %s (%v)", name, err)
		}
	}
}

// Each title, name and collection in the demo is found however it's typed:
// in capitals, without its accents, with either apostrophe, its words in
// another order.
func TestSearchAsTyped(t *testing.T) {
	t.Parallel()
	s, u := newStore(t)
	if err := Seed(t.Context(), s, u, time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	typed := func(name string) []string {
		var bare strings.Builder
		for _, r := range norm.NFD.String(name) {
			if !unicode.Is(unicode.Mn, r) {
				bare.WriteRune(r)
			}
		}
		words := strings.Fields(name)
		slices.Reverse(words)
		return []string{name, strings.ToUpper(name), bare.String(), strings.ReplaceAll(name, "'", "’"), strings.ReplaceAll(name, "’", "'"), strings.Join(words, " ")}
	}
	check := func(list string, names map[int64][]string, find func(q string) ([]int64, error)) {
		t.Helper()
		if len(names) == 0 {
			t.Errorf("no %s to search", list)
		}
		for id, ns := range names {
			for _, n := range ns {
				for _, q := range typed(n) {
					if ids, err := find(q); err != nil || !slices.Contains(ids, id) {
						t.Errorf("%s: %q doesn't find %q (%v)", list, q, n, err)
					}
				}
			}
		}
	}
	names := func(query string) map[int64][]string {
		t.Helper()
		rows, err := s.DB.QueryContext(t.Context(), query, u)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[int64][]string{}
		for rows.Next() {
			var id int64
			var n string
			if err := rows.Scan(&id, &n); err != nil {
				t.Fatal(err)
			}
			out[id] = append(out[id], n)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	check("titles", names(`SELECT entry_id, title FROM v_library WHERE user_id = ?1
		UNION SELECT entry_id, original_title FROM v_library WHERE user_id = ?1 AND original_title <> ''
		UNION SELECT entry_id, value FROM v_library l, json_each(l.titles) WHERE user_id = ?1`), func(q string) (ids []int64, err error) {
		rows, err := s.Library(t.Context(), u, store.Filter{Query: q})
		for _, r := range rows {
			ids = append(ids, r.EntryID)
		}
		return ids, err
	})
	check("people", names(`SELECT id, name FROM people WHERE user_id = ?1 AND deleted_at IS NULL
		UNION SELECT person_id, alias FROM person_aliases WHERE user_id = ?1`), func(q string) (ids []int64, err error) {
		ps, _, err := s.FindPeople(t.Context(), u, q, store.Window{})
		for _, p := range ps {
			ids = append(ids, p.ID)
		}
		return ids, err
	})
	check("collections", names(`SELECT id, name FROM collections WHERE user_id = ?1 AND deleted_at IS NULL`), func(q string) (ids []int64, err error) {
		cs, _, err := s.FindCollections(t.Context(), u, q, store.AllCollections, store.Window{})
		for _, c := range cs {
			ids = append(ids, c.ID)
		}
		return ids, err
	})
}

// Each provider's snapshots are in the shape its Describe reads, so the
// entry pages show the descriptions the seed wrote. All of them, but
// the TMDB film left without one.
func TestSeedDescriptions(t *testing.T) {
	t.Parallel()
	s, u := newStore(t)
	if err := Seed(t.Context(), s, u, time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	describe := map[string]func(json.RawMessage) string{
		"tmdb": tmdb.Describe, "hardcover": hardcover.Describe, "anilist": anilist.Describe, "comicvine": comicvine.Describe,
		"podcastindex": podcastindex.Describe, "bgg": bgg.Describe, "igdb": igdb.Describe, "openlibrary": openlibrary.Describe,
	}
	rows, err := s.DB.QueryContext(t.Context(), `SELECT w.title, w.external_ids, coalesce(w.metadata, '')
		FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.deleted_at IS NULL AND NOT w.is_custom AND w.title <> 'Second Breakfast Club'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]int{}
	for rows.Next() {
		var title, ids, meta string
		if err := rows.Scan(&title, &ids, &meta); err != nil {
			t.Fatal(err)
		}
		var ext map[string]any
		if err := json.Unmarshal([]byte(ids), &ext); err != nil {
			t.Fatal(err)
		}
		found := false
		for src, d := range describe {
			if ext[src] != nil && d(json.RawMessage(meta)) != "" {
				found = true
				seen[src]++
			}
		}
		if !found {
			t.Errorf("%s: no description in its snapshot", title)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for src := range describe {
		if seen[src] == 0 {
			t.Errorf("no %s work with a description", src)
		}
	}
}

// The stand-in covers are files the app can serve, shrunk from each
// shape's size as a download would be, recorded on their works; podcasts
// get none.
func TestSeedCovers(t *testing.T) {
	t.Parallel()
	s, u := newStore(t)
	dir := filepath.Join(t.TempDir(), "covers")
	if err := Seed(t.Context(), s, u, time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC), dir); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DB.QueryContext(t.Context(), `SELECT title, type, coalesce(cover_path, '') FROM works WHERE parent_id IS NULL AND deleted_at IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	covered := map[string]bool{}
	var bare []string
	for rows.Next() {
		var title, typ, file string
		if err := rows.Scan(&title, &typ, &file); err != nil {
			t.Fatal(err)
		}
		shape, want := demoCovers[title]
		if !want {
			if file != "" {
				t.Errorf("%s has a cover, %s", title, file)
			}
			continue
		}
		if typ == "podcast" {
			t.Errorf("podcast %s has a stand-in", title)
		}
		if file == "" {
			bare = append(bare, title)
			continue
		}
		covered[title] = true
		if !covers.FileName.MatchString(file) || !strings.HasSuffix(file, ".jpg") {
			t.Errorf("%s: cover %q, want a .jpg", title, file)
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, covers.Thumb(file))); err != nil {
			t.Errorf("%s: no thumbnail: %v", title, err)
		}
		f, err := os.Open(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		cfg, format, err := image.DecodeConfig(f)
		f.Close()
		if err != nil {
			t.Fatalf("%s: %v", title, err)
		}
		w := min(shape.w, 400)
		if cfg.Width != w || cfg.Height != shape.h*w/shape.w || format != "jpeg" {
			t.Errorf("%s: %dx%d %s, want %dx%d jpeg", title, cfg.Width, cfg.Height, format, w, shape.h*w/shape.w)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, title := range bare { // fine for a title in the library twice, on one of the two
		if !covered[title] {
			t.Errorf("%s has no cover", title)
		}
	}
	if len(covered) != len(demoCovers) {
		t.Errorf("%d titles have stand-ins, want %d", len(covered), len(demoCovers))
	}
	var photos int
	if err := s.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM people WHERE photo_path IS NOT NULL AND deleted_at IS NULL`).Scan(&photos); err != nil {
		t.Fatal(err)
	}
	if photos != len(demoPhotos) {
		t.Errorf("%d people have photos, want %d", photos, len(demoPhotos))
	}
	if todo, err := s.StoreCoversToFetch(t.Context(), u); err != nil || len(todo) != 0 {
		t.Errorf("%d store games have no stand-in, %v", len(todo), err)
	}
	// Wrapped's people card shows this year's three most frequent
	// companions; one of them has a photo.
	var top int
	if err := s.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM (
		SELECT pe.photo_path FROM v_passes p JOIN pass_people pp ON pp.pass_id = p.id JOIN people pe ON pe.id = pp.person_id
		WHERE p.finished_year = 2026 AND pe.deleted_at IS NULL
		GROUP BY pe.id ORDER BY count(*) DESC LIMIT 3) WHERE photo_path IS NOT NULL`).Scan(&top); err != nil {
		t.Fatal(err)
	}
	if top == 0 {
		t.Error("none of this year's three most frequent companions has a photo")
	}
	var mixed int
	if err := s.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM collections c WHERE
		EXISTS (SELECT 1 FROM collection_works cw JOIN works w ON w.id = cw.work_id WHERE cw.collection_id = c.id AND w.cover_path IS NOT NULL)
		AND EXISTS (SELECT 1 FROM collection_works cw JOIN works w ON w.id = cw.work_id WHERE cw.collection_id = c.id AND w.cover_path IS NULL)`).Scan(&mixed); err != nil {
		t.Fatal(err)
	}
	if mixed == 0 {
		t.Error("no collection's hand has a ticket behind its covers")
	}
}

// The walk the demo leaves queued is one the app sees as still to run.
func TestSeedWalking(t *testing.T) {
	t.Parallel()
	s, u := newStore(t)
	if err := Seed(t.Context(), s, u, time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	var work int64
	if err := s.DB.QueryRowContext(t.Context(), `SELECT id FROM works WHERE title = 'Moonlit Relay' AND parent_id IS NULL`).Scan(&work); err != nil {
		t.Fatal(err)
	}
	r := &refresh.Refresher{Queue: &jobs.Queue{DB: s.DB}}
	if walking, err := r.Walking(t.Context(), work); err != nil || !walking {
		t.Errorf("Moonlit Relay walking = %v, %v; want true", walking, err)
	}
}

// The hints the demo's review candidates carry are those the AniList
// client makes of the same entries.
func TestAniListHints(t *testing.T) {
	t.Parallel()
	media := []aniListMedia{
		{ID: 1, Format: "TV", English: "A", Romaji: "A", Episodes: 12, Studio: "Studio Example", Start: [3]int{2020, 1, 1}},
		{ID: 2, Format: "MOVIE", English: "B", Romaji: "B", Episodes: 1, Studio: "Studio Example", Start: [3]int{2020, 1, 1}},
		{ID: 3, Format: "TV_SHORT", English: "C", Romaji: "C", Episodes: 24, Start: [3]int{2020, 1, 1}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var found []any
		for _, m := range media {
			found = append(found, m.raw("ANIME")["Media"])
		}
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"Page": map[string]any{"media": found}}})
	}))
	t.Cleanup(srv.Close)
	src := anilist.New(provider.NewClient("anilist", "Butaca/test", provider.Limits{}, nil, slog.New(slog.DiscardHandler)))
	src.Endpoint = srv.URL
	for _, typ := range []string{"show", "movie"} {
		got, err := src.Search(t.Context(), typ, "x")
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range got {
			for _, m := range media {
				if c.ID != strconv.FormatInt(m.ID, 10) {
					continue
				}
				got := store.MatchCandidate{Format: c.Format, Episodes: c.Episodes, Hint: c.Hint}
				if want := m.described(store.MatchCandidate{}, typ); got != want {
					t.Errorf("%s %s: the client says %+v, the demo %+v", typ, m.Format, got, want)
				}
			}
		}
		if len(got) == 0 {
			t.Errorf("no %s found", typ)
		}
	}
}

// The achievements are as a sync would have left them: unlocked in the
// past, but for two without a date, each one described, all with their
// icon but one, and two of them without a share of players: 0, and unknown.
func TestSeedAchievements(t *testing.T) {
	t.Parallel()
	s, u := newStore(t)
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	if err := Seed(t.Context(), s, u, now, filepath.Join(t.TempDir(), "covers")); err != nil {
		t.Fatal(err)
	}
	for what, c := range map[string]struct {
		query string
		want  int
	}{
		"unlocks without a date":  {`SELECT count(*) FROM steam_unlocks WHERE unlocked_at IS NULL AND ?1 <> ''`, 2},
		"unlocks yet to come":     {`SELECT count(*) FROM steam_unlocks WHERE unlocked_at > ?1`, 0},
		"unlocks of nothing":      {`SELECT count(*) FROM steam_unlocks u WHERE ?1 <> '' AND app_id < 3910010 AND NOT EXISTS (SELECT 1 FROM steam_achievements a WHERE a.app_id = u.app_id AND a.key = u.key)`, 0},
		"unlocks in the inbox":    {`SELECT count(*) FROM steam_unlocks WHERE ?1 <> '' AND app_id >= 3910010 AND key BETWEEN 'ACH_01' AND 'ACH_24'`, 29},
		"icons that couldn't be":  {`SELECT count(*) FROM steam_achievements WHERE icon_path = '' AND icon = '3910003_ACH_04.jpg' AND ?1 <> ''`, 1},
		"achievements by no icon": {`SELECT count(*) FROM steam_achievements WHERE coalesce(icon_path, '') = '' AND ?1 <> ''`, 1},
		"rarities not a share":    {`SELECT count(*) FROM steam_achievements WHERE (rarity IS NULL OR rarity = 0) AND ?1 <> ''`, 2},
	} {
		var n int
		if err := s.DB.QueryRowContext(t.Context(), c.query, now.Format(time.RFC3339)).Scan(&n); err != nil || n != c.want {
			t.Errorf("%s: %d, want %d (%v)", what, n, c.want, err)
		}
	}
}
