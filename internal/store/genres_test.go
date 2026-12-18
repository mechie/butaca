package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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
	// Names are matched in lower case; IDs keep their names.
	var bad int
	check(t, s.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM genre_names
		WHERE key <> lower(key) OR (vocabulary IN ('tmdb', 'igdb')) <> (name IS NOT NULL)`).Scan(&bad))
	if bad != 0 {
		t.Errorf("%d genre_names rows have an upper-case key, or a name where they shouldn't", bad)
	}
}

// Each provider's fixed list of genres is either mapped or dropped on
// purpose: one in neither is one the vocabulary missed. TMDB and IGDB
// are matched by ID; genre_names keeps their names to check them live.
func TestGenreVocabularies(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	lists := map[string]struct {
		known   []vocabGenre
		dropped []string // keys
	}{
		"tmdb": {
			known: []vocabGenre{{"28", "Action"}, {"12", "Adventure"}, {"16", "Animation"}, {"35", "Comedy"}, {"80", "Crime"},
				{"99", "Documentary"}, {"18", "Drama"}, {"10751", "Family"}, {"14", "Fantasy"}, {"36", "History"},
				{"27", "Horror"}, {"10402", "Music"}, {"9648", "Mystery"}, {"10749", "Romance"}, {"878", "Science Fiction"},
				{"10770", "TV Movie"}, {"53", "Thriller"}, {"10752", "War"}, {"37", "Western"},
				{"10759", "Action & Adventure"}, {"10762", "Kids"}, {"10763", "News"}, {"10764", "Reality"},
				{"10765", "Sci-Fi & Fantasy"}, {"10766", "Soap"}, {"10767", "Talk"}, {"10768", "War & Politics"}},
			dropped: []string{"10770", "10767"},
		},
		"anilist": {
			known: byName("Action", "Adventure", "Comedy", "Drama", "Ecchi", "Fantasy", "Hentai", "Horror",
				"Mahou Shoujo", "Mecha", "Music", "Mystery", "Psychological", "Romance", "Sci-Fi", "Slice of Life",
				"Sports", "Supernatural", "Thriller",
				"Animation"), // not AniList's: v_metadata_genres gives it every anime
			dropped: []string{"ecchi", "hentai"},
		},
		"igdb": {
			known: []vocabGenre{{"genres/2", "Point-and-click"}, {"genres/4", "Fighting"}, {"genres/5", "Shooter"},
				{"genres/7", "Music"}, {"genres/8", "Platform"}, {"genres/9", "Puzzle"}, {"genres/10", "Racing"},
				{"genres/11", "Real Time Strategy (RTS)"}, {"genres/12", "Role-playing (RPG)"}, {"genres/13", "Simulator"},
				{"genres/14", "Sport"}, {"genres/15", "Strategy"}, {"genres/16", "Turn-based strategy (TBS)"},
				{"genres/24", "Tactical"}, {"genres/25", "Hack and slash/Beat 'em up"}, {"genres/26", "Quiz/Trivia"},
				{"genres/30", "Pinball"}, {"genres/31", "Adventure"}, {"genres/32", "Indie"}, {"genres/33", "Arcade"},
				{"genres/34", "Visual Novel"}, {"genres/35", "Card & Board Game"}, {"genres/36", "MOBA"},
				{"themes/1", "Action"}, {"themes/17", "Fantasy"}, {"themes/18", "Science fiction"}, {"themes/19", "Horror"},
				{"themes/20", "Thriller"}, {"themes/21", "Survival"}, {"themes/22", "Historical"}, {"themes/23", "Stealth"},
				{"themes/27", "Comedy"}, {"themes/28", "Business"}, {"themes/31", "Drama"}, {"themes/32", "Non-fiction"},
				{"themes/33", "Sandbox"}, {"themes/34", "Educational"}, {"themes/35", "Kids"}, {"themes/38", "Open world"},
				{"themes/39", "Warfare"}, {"themes/40", "Party"}, {"themes/41", "4X (explore, expand, exploit, and exterminate)"},
				{"themes/42", "Erotic"}, {"themes/43", "Mystery"}, {"themes/44", "Romance"}},
			dropped: []string{"themes/33", "themes/34", "themes/38", "themes/42"},
		},
		// BoardGameGeek's categories (boardgamecategory links).
		"bgg": {
			known: byName("Abstract Strategy", "Action / Dexterity", "Adventure", "Age of Reason", "American Civil War",
				"American Indian Wars", "American Revolutionary War", "American West", "Ancient", "Animals", "Arabian",
				"Aviation / Flight", "Bluffing", "Book", "Card Game", "Children's Game", "City Building", "Civil War",
				"Civilization", "Collectible Components", "Comic Book / Strip", "Deduction", "Dice", "Economic",
				"Educational", "Electronic", "Environmental", "Expansion for Base-game", "Exploration", "Fan Expansion",
				"Fantasy", "Farming", "Fighting", "Game System", "Horror", "Humor", "Industry / Manufacturing",
				"Korean War", "Mafia", "Math", "Mature / Adult", "Maze", "Medical", "Medieval", "Memory", "Miniatures",
				"Modern Warfare", "Movies / TV / Radio theme", "Murder / Mystery", "Music", "Mythology", "Napoleonic",
				"Nautical", "Negotiation", "Novel-based", "Number", "Party Game", "Pike and Shot", "Pirates", "Political",
				"Post-Napoleonic", "Prehistoric", "Print & Play", "Puzzle", "Racing", "Real-time", "Religious",
				"Renaissance", "Science Fiction", "Space Exploration", "Spies / Secret Agents", "Sports",
				"Territory Building", "Trains", "Transportation", "Travel", "Trivia", "Video Game Theme", "Vietnam War",
				"Wargame", "Word Game", "World War I", "World War II", "Zombies"),
			dropped: []string{"action / dexterity", "american indian wars", "arabian", "aviation / flight",
				"bluffing", "book", "city building", "civilization", "collectible components", "comic book / strip", "dice",
				"educational", "electronic", "expansion for base-game", "fan expansion", "farming",
				"game system", "industry / manufacturing", "math", "mature / adult", "maze", "memory",
				"miniatures", "movies / tv / radio theme", "nautical", "negotiation", "novel-based", "number",
				"print & play", "real-time", "religious", "territory building", "trains", "transportation", "travel",
				"video game theme", "word game"},
		},
		// Podcast Index's categories (/categories/list): Apple's, one word
		// each ("TV & Film" comes as "Tv" and "Film").
		"podcastindex": {
			known: byName("Arts", "Books", "Design", "Fashion", "Beauty", "Food", "Performing", "Visual", "Business",
				"Careers", "Entrepreneurship", "Investing", "Management", "Marketing", "Non-Profit", "Comedy",
				"Interviews", "Improv", "Stand-Up", "Education", "Courses", "How-To", "Language", "Learning",
				"Self-Improvement", "Fiction", "Drama", "History", "Health", "Fitness", "Alternative", "Medicine",
				"Mental", "Nutrition", "Sexuality", "Kids", "Family", "Parenting", "Pets", "Animals", "Stories",
				"Leisure", "Animation", "Manga", "Automotive", "Aviation", "Crafts", "Games", "Hobbies", "Home",
				"Garden", "Video-Games", "Music", "Commentary", "News", "Daily", "Entertainment", "Government",
				"Politics", "Buddhism", "Christianity", "Hinduism", "Islam", "Judaism", "Religion", "Spirituality",
				"Science", "Astronomy", "Chemistry", "Earth", "Life", "Mathematics", "Natural", "Nature", "Physics",
				"Social", "Society", "Culture", "Documentary", "Personal", "Journals", "Philosophy", "Places", "Travel",
				"Relationships", "Sports", "Baseball", "Basketball", "Cricket", "Fantasy", "Football", "Golf", "Hockey",
				"Rugby", "Running", "Soccer", "Swimming", "Tennis", "Volleyball", "Wilderness", "Wrestling",
				"Technology", "True Crime", "Tv", "Film", "After-Shows", "Reviews", "Climate", "Weather", "Tabletop",
				"Role-Playing", "Cryptocurrency"),
			// Mapped: animals, business, comedy, true crime, documentary,
			// drama, family, government, history, kids, music, daily,
			// nature, news, politics, science, culture, society, sports,
			// technology.
		},
	}
	for vocab, l := range lists {
		mapped := map[string]bool{}
		for _, g := range l.known {
			var n int
			var name *string
			check(t, s.DB.QueryRowContext(t.Context(), `SELECT count(*), max(name) FROM genre_names WHERE vocabulary = ? AND key = ?`,
				vocab, g.key).Scan(&n, &name))
			if vocab == "podcastindex" {
				// No category is dropped on purpose: most aren't genres.
				mapped[g.key] = n > 0
				continue
			}
			if dropped := slices.Contains(l.dropped, g.key); (n > 0) == dropped {
				t.Errorf("%s %q (%s): mapped %v, dropped %v", vocab, g.name, g.key, n > 0, dropped)
			}
			if name != nil && *name != g.name {
				t.Errorf("%s %s is named %q in genre_names, %q by the provider", vocab, g.key, *name, g.name)
			}
		}
		// Nothing mapped that the provider doesn't send.
		keys := must[[]string](t)(queryList(t.Context(), s.DB, scanOne[string], `SELECT DISTINCT key FROM genre_names WHERE vocabulary = ?`, vocab))
		for _, k := range keys {
			if !slices.ContainsFunc(l.known, func(g vocabGenre) bool { return g.key == k }) {
				t.Errorf("%s: genre_names maps %q, which the provider doesn't list", vocab, k)
			}
		}
	}
}

// vocabGenre is one of a provider's genres: the key genre_names matches
// and its name.
type vocabGenre struct{ key, name string }

// byName are genres matched by name: the key is the name in lower case.
func byName(ns ...string) []vocabGenre {
	out := make([]vocabGenre, len(ns))
	for i, n := range ns {
		out[i] = vocabGenre{strings.ToLower(n), n}
	}
	return out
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
	wantGenres(t, s, "Podcast Index feed", podcast.WorkID, "news", "society")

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

	// The library: all of the genres picked; unknown ones are ignored.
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
	if got, want := titles(Filter{Genres: []string{"science_fiction", "adventure", "nope", "adventure"}}), []string{"book hardcover", "show tmdb"}; !slices.Equal(got, want) {
		t.Errorf("science fiction and adventure: %q, want %q", got, want)
	}
	if got := titles(Filter{Genres: []string{"war", "news"}}); len(got) != 0 {
		t.Errorf("war and news: %q, want none", got)
	}
	if got, all := titles(Filter{Genres: []string{"nope"}}), titles(Filter{}); !slices.Equal(got, all) {
		t.Errorf("unknown genre filtered: %q", got)
	}
	got := must[[]GenreCount](t)(s.Genres(ctx, u, nil))
	if want := []GenreCount{{"fantasy", 3}, {"science_fiction", 3}, {"adventure", 2}, {"animation", 2}, {"comedy", 2}}; len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Errorf("library genres, most common first: %v, want %v first", got, want)
	}
	books := must[[]GenreCount](t)(s.Genres(ctx, u, []string{"book", "nope"}))
	if want := []GenreCount{{"science_fiction", 2}, {"adventure", 1}, {"romance", 1}, {"young_adult", 1}}; !slices.Equal(books, want) {
		t.Errorf("books' genres: %v, want %v", books, want)
	}
	if other := must[[]GenreCount](t)(s.Genres(ctx, user(t, s, "sam@example.com"), nil)); len(other) != 0 {
		t.Errorf("another user's library genres: %v", other)
	}
	wantGenreCounts(t, s)
}

// wantGenreCounts checks that genre_counts holds what counting the live
// entries' works' genres gives.
func wantGenreCounts(t *testing.T, s *Store) {
	t.Helper()
	const kept = `SELECT user_id || ' ' || type || ' ' || genre || ' ' || entries FROM genre_counts WHERE entries <> 0 ORDER BY 1`
	const counted = `SELECT e.user_id || ' ' || w.type || ' ' || g.value || ' ' || count(*)
		FROM library_entries e JOIN works w ON w.id = e.work_id, json_each(w.genres) g
		WHERE e.deleted_at IS NULL GROUP BY e.user_id, w.type, g.value ORDER BY 1`
	got := must[[]string](t)(queryList(t.Context(), s.DB, scanOne[string], kept))
	want := must[[]string](t)(queryList(t.Context(), s.DB, scanOne[string], counted))
	if !slices.Equal(got, want) {
		t.Errorf("genre_counts %q, counted %q", got, want)
	}
}

// A work's genres are read from that work alone: the triggers run this on
// every write to a work, so a scan of works would make each write cost
// the whole catalog.
func TestWorkGenresPlan(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	rows, err := s.DB.QueryContext(t.Context(), `EXPLAIN QUERY PLAN SELECT nullif(json_group_array(DISTINCT n.genre ORDER BY n.genre), '[]')
		FROM v_metadata_genres v JOIN genre_names n ON n.vocabulary = v.vocabulary AND n.key = v.key WHERE v.work_id = ?`, 1)
	check(t, err)
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		check(t, rows.Scan(&id, &parent, &unused, &detail))
		plan = append(plan, detail)
	}
	check(t, rows.Err())
	check(t, rows.Close())
	if p := strings.Join(plan, "\n"); strings.Contains(p, "SCAN w") || !strings.Contains(p, "USING INTEGER PRIMARY KEY") {
		t.Errorf("a work's genres read every work:\n%s", p)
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
		if got := must[[]GenreCount](t)(s.Genres(ctx, userID, nil)); !slices.Equal(got, want) {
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
	exec(`UPDATE works SET custom_genres = '["a_new_one","comedy","drama"]' WHERE id = ?`, a)
	want("one this version doesn't know", u, GenreCount{"comedy", 1}, GenreCount{"drama", 1})
	exec(`UPDATE works SET custom_genres = '["fantasy"]' WHERE id = ?`, none)
	want("the moved-to work's genres", u, GenreCount{"comedy", 1}, GenreCount{"drama", 1}, GenreCount{"fantasy", 1})
	exec(`UPDATE works SET type = 'book' WHERE id = ?`, none)
	want("the work's type changed", u, GenreCount{"comedy", 1}, GenreCount{"drama", 1}, GenreCount{"fantasy", 1})
	if got, want := must[[]GenreCount](t)(s.Genres(ctx, u, []string{"book"})), []GenreCount{{"fantasy", 1}}; !slices.Equal(got, want) {
		t.Errorf("books' genres after the type change: %v, want %v", got, want)
	}
	if got, want := must[[]GenreCount](t)(s.Genres(ctx, u, []string{"movie"})), []GenreCount{{"comedy", 1}, {"drama", 1}}; !slices.Equal(got, want) {
		t.Errorf("films' genres after the type change: %v, want %v", got, want)
	}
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

	// Picked as it's added, a show's seasons too.
	added := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "show", Title: "Low Tide", Seasons: 1, Genres: []string{"mystery", "nope", "crime"}}))
	e = must[Entry](t)(s.Entry(ctx, u, added))
	if want := []string{"crime", "mystery"}; !slices.Equal(e.Work.Genres, want) {
		t.Errorf("custom show added with genres %q, want %q", e.Work.Genres, want)
	}
	for _, se := range e.Seasons {
		wantGenres(t, s, "added custom show's season", se.ID, "crime", "mystery")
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
	add("game", "igdb", 4, `{"id":4}`, true) // not IGDB's shape
	// Refreshed since genres were asked for, or queued: left out. A job
	// from before doesn't count, nor another kind's.
	refreshed := add("comic", "anilist", 5, `{"Media":{"id":5,"type":"MANGA"}}`, true)
	queued := add("comic", "anilist", 6, `{"Media":{"id":6,"type":"MANGA"}}`, true)
	job := func(kind string, workID int64, created string, done any, failed bool) {
		t.Helper()
		check(t, mustAffect(s.DB.ExecContext(ctx, `INSERT INTO jobs (kind, key, created_at, done_at, failed) VALUES (?, ?, ?, ?, ?)`,
			kind, fmt.Sprintf("work:%d", workID), created, done, failed)))
	}
	job("refresh_work", refreshed, "2999-01-01T00:00:00Z", "2999-01-01T00:00:00Z", false)
	job("refresh_work", queued, "2999-01-01T00:00:00Z", nil, false)
	job("refresh_work", manga, "2000-01-01T00:00:00Z", "2000-01-01T00:00:00Z", false)
	job("cover", game, "2999-01-01T00:00:00Z", "2999-01-01T00:00:00Z", false)
	job("refresh_work", game+1000, "2999-01-01T00:00:00Z", "2999-01-01T00:00:00Z", false)
	for src, want := range map[string]int64{"anilist": manga, "igdb": game, "hardcover": book} {
		got := must[[]WorkRef](t)(sh.WorksWithoutGenres(ctx, src, 10))
		if len(got) != 1 || got[0].ID != want || got[0].SourceID != "1" {
			t.Errorf("%s works without genres: %+v, want work %d", src, got, want)
		}
		if got := must[[]WorkRef](t)(sh.WorksWithoutGenres(ctx, src, 0)); len(got) != 0 {
			t.Errorf("%s, none asked for: %+v", src, got)
		}
	}
	// Failed refreshes are tried again after the rest, the oldest
	// failure first.
	later := add("comic", "anilist", 7, `{"Media":{"id":7,"type":"MANGA"}}`, true)
	sooner := add("comic", "anilist", 8, `{"Media":{"id":8,"type":"MANGA"}}`, true)
	job("refresh_work", later, "2999-01-02T00:00:00Z", "2999-01-03T00:00:00Z", true)
	job("refresh_work", sooner, "2999-01-01T00:00:00Z", "2999-01-02T00:00:00Z", true)
	job("refresh_work", manga, "2999-01-01T00:00:00Z", "2999-01-01T00:00:00Z", true)
	// Three failures and it's left alone.
	gone := add("comic", "anilist", 9, `{"Media":{"id":9,"type":"MANGA"}}`, true)
	for _, day := range []string{"2999-01-01T00:00:00Z", "2999-01-02T00:00:00Z", "2999-01-03T00:00:00Z"} {
		job("refresh_work", gone, day, day, true)
	}
	var ids []int64
	for _, w := range must[[]WorkRef](t)(sh.WorksWithoutGenres(ctx, "anilist", 10)) {
		ids = append(ids, w.ID)
	}
	if want := []int64{manga, sooner, later}; !slices.Equal(ids, want) {
		t.Errorf("AniList works with failed refreshes: %v, want %v", ids, want)
	}
	job("refresh_work", sooner, "2999-01-04T00:00:00Z", nil, false)
	if got := must[[]WorkRef](t)(sh.WorksWithoutGenres(ctx, "anilist", 1)); len(got) != 1 || got[0].ID != manga {
		t.Errorf("a failed refresh queued again: %+v, want work %d first and alone", got, manga)
	}
	if _, err := sh.WorksWithoutGenres(ctx, "tmdb", 10); err == nil {
		t.Error("TMDB works were listed for a genres backfill")
	}
}
