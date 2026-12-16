package store

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/mechie/butaca/internal/i18n"
)

func genresOf(t *testing.T, s *Store, workID int64) []string {
	t.Helper()
	var raw *string
	check(t, s.DB.QueryRowContext(t.Context(), `SELECT genres FROM works WHERE id = ?`, workID).Scan(&raw))
	if raw == nil {
		return nil
	}
	var out []string
	check(t, json.Unmarshal([]byte(*raw), &out))
	return out
}

func wantGenres(t *testing.T, s *Store, what string, workID int64, want ...string) {
	t.Helper()
	if got := genresOf(t, s, workID); !slices.Equal(got, want) {
		t.Errorf("%s: genres %q, want %q", what, got, want)
	}
}

// GenreIDs is the vocabulary the migration maps names onto, and each has
// its message.
func TestGenreIDs(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	got := must[[]string](t)(queryList(t.Context(), s.DB, scanOne[string], `SELECT DISTINCT genre FROM genre_names ORDER BY genre`))
	if !slices.Equal(got, GenreIDs) {
		t.Errorf("genre_names maps onto %q, GenreIDs is %q", got, GenreIDs)
	}
	en := i18n.For("en")
	for _, g := range GenreIDs {
		if !en.Has("genre." + g) {
			t.Errorf("no message genre.%s", g)
		}
	}
	// Names are matched in lower case.
	var upper int
	check(t, s.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM genre_names WHERE name <> lower(name)`).Scan(&upper))
	if upper != 0 {
		t.Errorf("%d names in genre_names aren't lower case", upper)
	}
}

// Each provider's fixed list of genres is either mapped or dropped on
// purpose: a name in neither is one the vocabulary missed.
func TestGenreVocabularies(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	lists := map[string]struct{ known, dropped []string }{
		"tmdb": {
			known: []string{"Action", "Adventure", "Animation", "Comedy", "Crime", "Documentary", "Drama", "Family",
				"Fantasy", "History", "Horror", "Music", "Mystery", "Romance", "Science Fiction", "TV Movie", "Thriller",
				"War", "Western", "Action & Adventure", "Kids", "News", "Reality", "Sci-Fi & Fantasy", "Soap", "Talk",
				"War & Politics"},
			dropped: []string{"TV Movie", "Talk"},
		},
		"anilist": {
			known: []string{"Action", "Adventure", "Comedy", "Drama", "Ecchi", "Fantasy", "Hentai", "Horror",
				"Mahou Shoujo", "Mecha", "Music", "Mystery", "Psychological", "Romance", "Sci-Fi", "Slice of Life",
				"Sports", "Supernatural", "Thriller"},
			dropped: []string{"Ecchi", "Hentai"},
		},
		"igdb": {
			known: []string{
				// genres
				"Point-and-click", "Fighting", "Shooter", "Music", "Platform", "Puzzle", "Racing",
				"Real Time Strategy (RTS)", "Role-playing (RPG)", "Simulator", "Sport", "Strategy",
				"Turn-based strategy (TBS)", "Tactical", "Hack and slash/Beat 'em up", "Quiz/Trivia", "Pinball",
				"Adventure", "Indie", "Arcade", "Visual Novel", "Card & Board Game", "MOBA",
				// themes
				"Action", "Fantasy", "Science fiction", "Horror", "Thriller", "Survival", "Historical", "Stealth",
				"Comedy", "Business", "Drama", "Non-fiction", "Sandbox", "Educational", "Kids", "Open world",
				"Warfare", "Party", "4X (explore, expand, exploit, and exterminate)", "Erotic", "Mystery", "Romance"},
			dropped: []string{"Sandbox", "Educational", "Open world", "Erotic"},
		},
	}
	for vocab, l := range lists {
		for _, name := range l.known {
			var n int
			check(t, s.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM genre_names WHERE vocabulary = ? AND name = lower(?)`,
				vocab, name).Scan(&n))
			if dropped := slices.Contains(l.dropped, name); (n > 0) == dropped {
				t.Errorf("%s %q: mapped %v, dropped %v", vocab, name, n > 0, dropped)
			}
		}
	}
}

// Genres follow provider data by trigger, whatever the provider; seasons
// carry their show's; the library filters on them and lists them.
func TestWorkGenres(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	var logged int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log`).Scan(&logged))
	add := func(typ, source string, id any, meta string) Added {
		t.Helper()
		return must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: typ, Title: typ + " " + source, Source: source,
			ExternalIDs: map[string]any{source: id}, Metadata: json.RawMessage(meta)}, false))
	}

	film := add("movie", "tmdb", 101, `{"genres":[{"id":878,"name":"Science Fiction"},{"id":18,"name":"Drama"},{"id":10770,"name":"TV Movie"}]}`)
	wantGenres(t, s, "TMDB film", film.WorkID, "drama", "science_fiction")
	tv := add("show", "tmdb", 201, `{"genres":[{"id":10759,"name":"Action & Adventure"},{"id":10765,"name":"Sci-Fi & Fantasy"}]}`)
	wantGenres(t, s, "TMDB show", tv.WorkID, "action", "adventure", "fantasy", "science_fiction")
	none := add("movie", "tmdb", 102, `{"genres":[{"id":10770,"name":"TV Movie"}]}`)
	wantGenres(t, s, "TMDB film of genres all dropped", none.WorkID)
	manga := add("comic", "anilist", 9001, `{"Media":{"type":"MANGA","genres":["Slice of Life","Ecchi","Comedy"]}}`)
	wantGenres(t, s, "AniList manga", manga.WorkID, "comedy", "slice_of_life")
	animeFilm := add("movie", "anilist", 20, `{"Media":{"type":"ANIME","genres":["Mahou Shoujo","Fantasy"]}}`)
	wantGenres(t, s, "AniList film", animeFilm.WorkID, "animation", "fantasy")
	game := add("game", "igdb", 7001, `[{"id":7001,"genres":[{"id":12,"name":"Role-playing (RPG)"},{"id":32,"name":"Indie"}],
		"themes":[{"id":17,"name":"Fantasy"},{"id":38,"name":"Open world"}]}]`)
	wantGenres(t, s, "IGDB game", game.WorkID, "fantasy", "indie", "role_playing")
	book := add("book", "hardcover", 501, `{"books":[{"id":501,"cached_tags":{
		"Genre":[{"tag":"Science fiction","count":90},{"tag":"Fiction","count":80},{"tag":"Space Opera","count":40},
			{"tag":"Adventure","count":30},{"tag":"Young Adult","count":20},{"tag":"Romance","count":2}],
		"Mood":[{"tag":"adventurous","count":50}]}}]}`)
	wantGenres(t, s, "Hardcover book, its five most tagged genres", book.WorkID, "adventure", "science_fiction", "young_adult")
	olBook := add("book", "openlibrary", "OL1001W", `{"work":{"subjects":["Science fiction","Fiction","Love stories"]}}`)
	wantGenres(t, s, "Open Library book", olBook.WorkID, "romance", "science_fiction")
	boardGame := add("board_game", "bgg", 1, `{"links":[{"type":"boardgamecategory","id":1,"value":"Napoleonic"},
		{"type":"boardgamecategory","id":2,"value":"Nautical"},{"type":"boardgamemechanic","id":3,"value":"Racing"}]}`)
	wantGenres(t, s, "BGG game, by its categories alone", boardGame.WorkID, "history", "war")
	podcast := add("podcast", "podcastindex", 5001, `{"feed":{"id":5001,"categories":{"55":"News","59":"Politics","104":"Tv"}}}`)
	wantGenres(t, s, "Podcast Index feed", podcast.WorkID, "news")

	// An AniList show: the genres of its walk's seasons, and animation;
	// its seasons carry them.
	an := anime(t, s, u, 10)
	wantGenres(t, s, "anime show before its walk", an.WorkID)
	c := chain([]int64{10, 11})
	c.Snapshot = json.RawMessage(`{"Seasons":[{"id":10,"genres":["Drama"]},{"id":11,"genres":["Drama","Sports"]}]}`)
	sh := shared(s)
	must[ChainApplied](t)(sh.ApplyAnimeChain(ctx, an.WorkID, c))
	wantGenres(t, s, "walked anime show", an.WorkID, "animation", "drama", "sports")
	seasons := must[[]int64](t)(queryList(ctx, s.DB, scanOne[int64], `SELECT id FROM works WHERE parent_id = ? ORDER BY sort_index`, an.WorkID))
	if len(seasons) != 2 {
		t.Fatalf("anime seasons %v", seasons)
	}
	for _, se := range seasons {
		wantGenres(t, s, "anime season", se, "animation", "drama", "sports")
	}
	// A new walk changes the show's and its seasons'.
	c.Snapshot = json.RawMessage(`{"Seasons":[{"id":10,"genres":["Comedy"]},{"id":11,"genres":[]}]}`)
	must[ChainApplied](t)(sh.ApplyAnimeChain(ctx, an.WorkID, c))
	wantGenres(t, s, "walked again", an.WorkID, "animation", "comedy")
	wantGenres(t, s, "its season", seasons[1], "animation", "comedy")

	// Metadata dropped at the age limit takes them along.
	check(t, mustAffect(s.DB.ExecContext(ctx, `UPDATE works SET metadata = NULL WHERE id = ?`, film.WorkID)))
	wantGenres(t, s, "TMDB film without its data", film.WorkID)
	check(t, mustAffect(s.DB.ExecContext(ctx, `UPDATE works SET metadata = ? WHERE id = ?`,
		`{"genres":[{"id":27,"name":"Horror"}]}`, film.WorkID)))
	wantGenres(t, s, "TMDB film fetched again", film.WorkID, "horror")

	var after int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE table_name = 'works' AND (before LIKE '%"genres"%' OR after LIKE '%"genres"%')`).Scan(&after))
	if after != 0 {
		t.Errorf("%d change_log rows name genres", after)
	}

	// The library: any of the genres picked; unknown ones are ignored.
	titles := func(f Filter) []string {
		t.Helper()
		var out []string
		for _, r := range must[[]Row](t)(s.Library(ctx, u, f)) {
			out = append(out, r.Title)
		}
		slices.Sort(out)
		return out
	}
	if got, want := titles(Filter{Genres: []string{"science_fiction"}}), []string{"book hardcover", "book openlibrary", "show tmdb"}; !slices.Equal(got, want) {
		t.Errorf("science fiction: %q, want %q", got, want)
	}
	if got, want := titles(Filter{Genres: []string{"war", "news", "nope"}}), []string{"board_game bgg", "podcast podcastindex"}; !slices.Equal(got, want) {
		t.Errorf("war or news: %q, want %q", got, want)
	}
	if got, all := titles(Filter{Genres: []string{"nope"}}), titles(Filter{}); !slices.Equal(got, all) {
		t.Errorf("unknown genre filtered: %q", got)
	}
	got := must[[]GenreCount](t)(s.Genres(ctx, u))
	if want := []GenreCount{{"fantasy", 3}, {"science_fiction", 3}, {"adventure", 2}, {"animation", 2}, {"comedy", 2}}; len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Errorf("library genres, most common first: %v, want %v first", got, want)
	}
	if other := must[[]GenreCount](t)(s.Genres(ctx, user(t, s, "sam@example.com"))); len(other) != 0 {
		t.Errorf("another user's library genres: %v", other)
	}
	wantGenreCounts(t, s)
}

// wantGenreCounts checks that genre_counts holds what counting the live
// entries' works' genres gives.
func wantGenreCounts(t *testing.T, s *Store) {
	t.Helper()
	const kept = `SELECT user_id || ' ' || genre || ' ' || entries FROM genre_counts WHERE entries <> 0 ORDER BY 1`
	const counted = `SELECT e.user_id || ' ' || g.value || ' ' || count(*)
		FROM library_entries e JOIN works w ON w.id = e.work_id, json_each(w.genres) g
		WHERE e.deleted_at IS NULL GROUP BY e.user_id, g.value ORDER BY 1`
	got := must[[]string](t)(queryList(t.Context(), s.DB, scanOne[string], kept))
	want := must[[]string](t)(queryList(t.Context(), s.DB, scanOne[string], counted))
	if !slices.Equal(got, want) {
		t.Errorf("genre_counts %q, counted %q", got, want)
	}
}

// genre_counts follows entries added, trashed, restored, moved to
// another work and deleted, and works whose genres change.
func TestGenreCounts(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, v := user(t, s, "alex@example.com"), user(t, s, "sam@example.com")
	work := func(genres any) int64 {
		t.Helper()
		var id int64
		check(t, s.DB.QueryRowContext(ctx, `INSERT INTO works (type, title, is_custom, custom_genres) VALUES ('movie', 'Film', 1, ?) RETURNING id`, genres).Scan(&id))
		return id
	}
	entry := func(userID, workID int64) int64 {
		t.Helper()
		var id int64
		check(t, s.DB.QueryRowContext(ctx, `INSERT INTO library_entries (user_id, work_id) VALUES (?, ?) RETURNING id`, userID, workID).Scan(&id))
		return id
	}
	exec := func(q string, args ...any) {
		t.Helper()
		check(t, mustAffect(s.DB.ExecContext(ctx, q, args...)))
	}
	want := func(what string, userID int64, want ...GenreCount) {
		t.Helper()
		if got := must[[]GenreCount](t)(s.Genres(ctx, userID)); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
		wantGenreCounts(t, s)
	}
	a, b, none := work(`["drama","music"]`), work(`["drama"]`), work(nil)
	ea := entry(u, a)
	want("one entry", u, GenreCount{"drama", 1}, GenreCount{"music", 1})
	eb := entry(u, b)
	entry(v, a)
	want("two entries", u, GenreCount{"drama", 2}, GenreCount{"music", 1})
	want("another user's", v, GenreCount{"drama", 1}, GenreCount{"music", 1})
	exec(`UPDATE library_entries SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, ea)
	want("trashed", u, GenreCount{"drama", 1})
	exec(`UPDATE library_entries SET notes = 'x' WHERE id = ?`, ea)
	want("a trashed entry edited", u, GenreCount{"drama", 1})
	exec(`UPDATE library_entries SET deleted_at = NULL WHERE id = ?`, ea)
	want("restored", u, GenreCount{"drama", 2}, GenreCount{"music", 1})
	exec(`UPDATE library_entries SET work_id = ? WHERE id = ?`, none, eb)
	want("moved to a work with none", u, GenreCount{"drama", 1}, GenreCount{"music", 1})
	exec(`UPDATE works SET custom_genres = '["comedy","drama"]' WHERE id = ?`, a)
	want("the work's genres changed", u, GenreCount{"comedy", 1}, GenreCount{"drama", 1})
	want("for everyone with it", v, GenreCount{"comedy", 1}, GenreCount{"drama", 1})
	exec(`UPDATE works SET custom_genres = '["fantasy"]' WHERE id = ?`, none)
	want("the moved-to work's genres", u, GenreCount{"comedy", 1}, GenreCount{"drama", 1}, GenreCount{"fantasy", 1})
	exec(`DELETE FROM library_entries WHERE id = ?`, ea)
	want("deleted", u, GenreCount{"fantasy", 1})
	exec(`UPDATE library_entries SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, eb)
	exec(`UPDATE works SET custom_genres = '["war"]' WHERE id = ?`, none)
	want("a trashed entry's work changed", u)
}

// A custom work's genres are the ones picked on its edit form; a show's
// seasons carry them; a provider's work keeps its own.
func TestCustomGenres(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	show := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Harbor Lights", Seasons: 2}))
	e := must[Entry](t)(s.Entry(ctx, u, show))
	if len(e.Work.Genres) != 0 {
		t.Errorf("new custom show has genres %q", e.Work.Genres)
	}
	edit := func(genres ...string) Entry {
		t.Helper()
		must[*QueuedMatch](t)(s.UpdateEntry(ctx, u, show, EntryEdit{Title: "Harbor Lights", Genres: genres}))
		return must[Entry](t)(s.Entry(ctx, u, show))
	}
	e = edit("drama", "nope", "comedy", "drama")
	if want := []string{"comedy", "drama"}; !slices.Equal(e.Work.Genres, want) {
		t.Errorf("custom show's genres %q, want %q", e.Work.Genres, want)
	}
	var stored string
	check(t, s.DB.QueryRowContext(ctx, `SELECT custom_genres FROM works WHERE id = ?`, e.Work.ID).Scan(&stored))
	if stored != `["comedy","drama"]` {
		t.Errorf("custom_genres %s", stored)
	}
	for _, se := range e.Seasons {
		wantGenres(t, s, "custom show's season", se.ID, "comedy", "drama")
	}
	var logged int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM change_log WHERE table_name = 'works' AND row_id = ? AND op = 'update' AND after LIKE '%"custom_genres"%'`,
		e.Work.ID).Scan(&logged))
	if logged != 1 {
		t.Errorf("%d change_log rows for the custom genres, want 1", logged)
	}
	e = edit()
	if len(e.Work.Genres) != 0 {
		t.Errorf("genres all unpicked: %q", e.Work.Genres)
	}
	var null *string
	check(t, s.DB.QueryRowContext(ctx, `SELECT custom_genres FROM works WHERE id = ?`, e.Work.ID).Scan(&null))
	if null != nil {
		t.Errorf("custom_genres for none %q, want NULL", *null)
	}

	// A provider's work: the form's genres are ignored.
	film := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: "movie", Title: "Northbound", Source: "tmdb",
		ExternalIDs: map[string]any{"tmdb": 101}, Metadata: json.RawMessage(`{"genres":[{"id":18,"name":"Drama"}]}`)}, false))
	must[*QueuedMatch](t)(s.UpdateEntry(ctx, u, film.EntryID, EntryEdit{Title: "Northbound", Genres: []string{"horror"}}))
	wantGenres(t, s, "provider work edited", film.WorkID, "drama")
}

// Works fetched before genres were asked for are listed for a refresh;
// those fetched since, or with them, aren't.
func TestWorksWithoutGenres(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	sh := shared(s)
	add := func(typ, source string, id any, meta string, old bool) int64 {
		t.Helper()
		a := must[Added](t)(s.AddFromCatalog(ctx, u, CatalogWork{Type: typ, Title: typ + " " + source, Source: source,
			ExternalIDs: map[string]any{source: id}, Metadata: json.RawMessage(meta)}, false))
		if old {
			check(t, mustAffect(s.DB.ExecContext(ctx, `UPDATE works SET metadata_at = '2025-01-01T00:00:00Z' WHERE id = ?`, a.WorkID)))
		}
		return a.WorkID
	}
	manga := add("comic", "anilist", 1, `{"Media":{"id":1,"type":"MANGA"}}`, true)
	add("comic", "anilist", 2, `{"Media":{"id":2,"type":"MANGA","genres":[]}}`, true)
	add("comic", "anilist", 3, `{"Media":{"id":3,"type":"MANGA"}}`, false)
	add("show", "anilist", 4, `{"anilist_chain":{"Seasons":[]}}`, true)
	game := add("game", "igdb", 1, `[{"id":1}]`, true)
	add("game", "igdb", 2, `[{"id":2,"themes":[{"id":1,"name":"Fantasy"}]}]`, true)
	add("game", "igdb", 3, `[{"id":3}]`, false)
	book := add("book", "hardcover", 1, `{"books":[{"id":1}]}`, true)
	add("book", "hardcover", 2, `{"books":[{"id":2,"cached_tags":null}]}`, true)
	add("book", "tmdb", 3, `{"books":[{"id":3}]}`, true)
	for src, want := range map[string]int64{"anilist": manga, "igdb": game, "hardcover": book} {
		got := must[[]WorkRef](t)(sh.WorksWithoutGenres(ctx, src, 10))
		if len(got) != 1 || got[0].ID != want || got[0].SourceID != "1" {
			t.Errorf("%s works without genres: %+v, want work %d", src, got, want)
		}
		if got := must[[]WorkRef](t)(sh.WorksWithoutGenres(ctx, src, 0)); len(got) != 0 {
			t.Errorf("%s, none asked for: %+v", src, got)
		}
	}
	if _, err := sh.WorksWithoutGenres(ctx, "tmdb", 10); err == nil {
		t.Error("TMDB works were listed for a genres backfill")
	}
}
