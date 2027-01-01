package demo

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/hardcover"
	"github.com/mechie/butaca/internal/provider/tmdb"
	"github.com/mechie/butaca/internal/store"
)

// Provider works, as each provider's Fetch would return them: the same
// external IDs, seasons and other-language titles, and a snapshot (Raw,
// kept in works.metadata) in the provider's response shape, with the
// fields Butaca reads (descriptions above all) and a few around them.
// Titles, people and IDs are invented; links built from the IDs lead to
// whatever the real site has under that number. demo_test.go checks that
// each provider's Describe finds the description in its snapshot, so a
// change to a response shape shows up there.

// catalogWork is a provider work ready to add.
type catalogWork struct {
	store.CatalogWork
	description string // what the snapshot should describe it as ("" for none)
	// episodes are a TMDB show's seasons' episodes, by number from 1, as
	// the episodes job stores them.
	episodes []json.RawMessage
}

func catalog(typ, source string, w provider.Work, raw any, description string) catalogWork {
	b, err := json.Marshal(raw)
	if err != nil {
		panic(err) // only maps and slices of plain values
	}
	w.Raw = b
	return catalogWork{CatalogWork: store.CatalogFrom(typ, source, &w), description: description}
}

// date is a provider's full date: yearsAgo years and days days before now.
func (sd *seeder) date(yearsAgo, days int) string {
	return sd.now.AddDate(-yearsAgo, 0, -days).Format(time.DateOnly)
}

// tmdbWork is a TMDB movie or show: /movie/{id} or /tv/{id} with
// append_to_response=external_ids.
type tmdbWork struct {
	ID       int64
	Title    string
	Original string // original_title / original_name, when it differs
	Lang     string // original_language
	Released string // YYYY-MM-DD
	Overview string
	IMDb     string
	Catalan  string // TMDB's Catalan title, when it differs (works.titles)
	// Anime: Japanese animation (genre 16), which the anime_off_tmdb job
	// offers to move to AniList.
	Anime bool
	// Movies: the TMDB collection it belongs to.
	Collection   int64
	CollectionOf string
	// The runtime in minutes: a film's (0: 104; -1: none known), or a
	// show's episodes', give or take (0: one of its own).
	Runtime int
	// Shows.
	TVDB    int64
	Status  string // "Returning Series", "Ended", "Canceled"
	Seasons []tmdbSeason
}

// Genres, as TMDB names them, that the demo's works take turns at.
var (
	tmdbMovieGenres = [][]string{{"Drama"}, {"Comedy", "Romance"}, {"Science Fiction", "Adventure"}, {"Mystery", "Thriller"},
		{"Drama", "History"}, {"Documentary"}, {"Fantasy", "Family"}, {"Crime", "Drama"}, {"Comedy"}, {"TV Movie", "Drama"}}
	tmdbShowGenres = [][]string{{"Drama"}, {"Comedy"}, {"Mystery", "Drama"}, {"Sci-Fi & Fantasy", "Drama"},
		{"Documentary"}, {"Crime", "Drama"}, {"Soap"}}
	tmdbGenreIDs = map[string]int{"Action": 28, "Adventure": 12, "Animation": 16, "Comedy": 35, "Crime": 80,
		"Documentary": 99, "Drama": 18, "Family": 10751, "Fantasy": 14, "History": 36, "Mystery": 9648, "Romance": 10749,
		"Science Fiction": 878, "Thriller": 53, "TV Movie": 10770, "Sci-Fi & Fantasy": 10765, "Soap": 10766}
	// IGDB's genre and theme IDs, which genre_names matches.
	igdbGenreIDs = map[string]int{"genres/Simulator": 13, "genres/Indie": 32, "genres/Adventure": 31, "genres/Puzzle": 9,
		"genres/Role-playing (RPG)": 12, "genres/Strategy": 15, "genres/Platform": 8, "themes/Fantasy": 17,
		"themes/Open world": 38, "themes/Science fiction": 18, "themes/Comedy": 27}
)

// pick is the demo work id's turn of choices.
func pick[T any](id int64, choices []T) T { return choices[id%int64(len(choices))] }

// tmdbSeason is a show's season; its episodes air weekly from AirDate.
type tmdbSeason struct {
	ID       int64
	Name     string
	AirDate  string
	Episodes int
}

// episodes is the season as the episodes job stores it: those aired by
// now with their runtimes, base minutes give or take, the rest with none.
func (se tmdbSeason) episodes(now time.Time, base int) json.RawMessage {
	eps := []tmdb.Episode{}
	first, err := time.Parse(time.DateOnly, se.AirDate)
	for i := range se.Episodes {
		e := tmdb.Episode{Number: i + 1}
		if err == nil {
			at := first.AddDate(0, 0, 7*i)
			e.AirDate = at.Format(time.DateOnly)
			if !at.After(now) {
				minutes := base + []int{0, 3, -2}[i%3]
				e.Runtime = &minutes
			}
		}
		eps = append(eps, e)
	}
	b, err := json.Marshal(tmdb.SeasonEpisodes{Episodes: eps})
	if err != nil {
		panic(err)
	}
	return b
}

func (t tmdbWork) movie() catalogWork { return t.work("movie", time.Time{}) }

// show is the show with its seasons' episodes as of now.
func (t tmdbWork) show(now time.Time) catalogWork { return t.work("show", now) }

func (t tmdbWork) work(typ string, now time.Time) catalogWork {
	lang := t.Lang
	if lang == "" {
		lang = "en"
	}
	original := t.Original
	if original == "" {
		original = t.Title
	}
	poster := fmt.Sprintf("/demo%d.jpg", t.ID)
	names := pick(t.ID, tmdbMovieGenres)
	if typ == "show" {
		names = pick(t.ID, tmdbShowGenres)
	}
	country := "US"
	if t.Anime {
		names = []string{"Animation", "Fantasy"}
		country = "JP"
	}
	var genres []any
	for _, n := range names {
		genres = append(genres, map[string]any{"id": tmdbGenreIDs[n], "name": n})
	}
	raw := map[string]any{
		"id": t.ID, "overview": t.Overview, "original_language": lang, "poster_path": poster, "genres": genres,
		"origin_country": []string{country},
		"external_ids":   map[string]any{"imdb_id": nullIfEmpty(t.IMDb), "tvdb_id": nullIfZero(t.TVDB)},
	}
	w := provider.Work{
		Candidate: provider.Candidate{
			Source: "tmdb", ID: strconv.FormatInt(t.ID, 10), Type: typ, Title: t.Title, OriginalTitle: t.Original,
			ReleaseDate: provider.DateOrYear(t.Released), Overview: t.Overview, CoverURL: "https://image.tmdb.org/t/p/w500" + poster,
		},
		ExternalIDs: map[string]any{"tmdb": t.ID},
		// A fetch asks for the Catalan title too: empty when it's the same.
		Titles: map[string]string{},
	}
	if t.Catalan != "" {
		w.Titles["ca"] = t.Catalan
	}
	if t.IMDb != "" {
		w.ExternalIDs["imdb"] = t.IMDb
	}
	if typ == "movie" {
		raw["title"], raw["original_title"], raw["release_date"], raw["imdb_id"] = t.Title, original, t.Released, t.IMDb
		raw["runtime"], raw["status"] = max(cmp.Or(t.Runtime, 104), 0), "Released"
		if t.Collection != 0 {
			raw["belongs_to_collection"] = map[string]any{"id": t.Collection, "name": t.CollectionOf}
			w.ExternalIDs["tmdb_collection"] = t.Collection
		}
		return catalog(typ, "tmdb", w, raw, t.Overview)
	}
	raw["name"], raw["original_name"], raw["first_air_date"], raw["status"] = t.Title, original, t.Released, t.Status
	raw["in_production"] = t.Status == "Returning Series"
	if t.TVDB != 0 {
		w.ExternalIDs["tvdb"] = t.TVDB
	}
	// Season 0 (specials) is in the response, and left out of the show.
	seasons := []map[string]any{{"id": t.ID * 100, "season_number": 0, "name": "Specials", "air_date": t.Released, "episode_count": 2}}
	for i, se := range t.Seasons {
		seasons = append(seasons, map[string]any{"id": se.ID, "season_number": i + 1, "name": se.Name, "air_date": se.AirDate,
			"episode_count": se.Episodes, "poster_path": fmt.Sprintf("/demo%d.jpg", se.ID)})
		w.Seasons = append(w.Seasons, provider.Season{Number: i + 1, Title: se.Name, ReleaseDate: provider.Date(se.AirDate),
			ExternalIDs: map[string]any{"tmdb": se.ID}})
	}
	raw["seasons"] = seasons
	raw["number_of_seasons"] = len(t.Seasons)
	cw := catalog(typ, "tmdb", w, raw, t.Overview)
	for _, se := range t.Seasons {
		cw.episodes = append(cw.episodes, se.episodes(now, cmp.Or(t.Runtime, 22+int(t.ID%5)*8)))
	}
	return cw
}

// hardcoverBook is a Hardcover book, from its books(where: {id}) query.
type hardcoverBook struct {
	ID          int
	Title       string
	Slug        string
	Released    string // YYYY-MM-DD
	Pages       int    // 0: Hardcover has no count (null)
	Description string
	Authors     []string
	Translator  string // a contribution that isn't the author's
	Series      string
	SeriesID    int
	Position    float64
}

func (b hardcoverBook) work() catalogWork {
	var contribs []map[string]any
	for _, a := range b.Authors {
		contribs = append(contribs, map[string]any{"author": map[string]any{"name": a}, "contribution": nil})
	}
	if b.Translator != "" {
		contribs = append(contribs, map[string]any{"author": map[string]any{"name": b.Translator}, "contribution": "Translator"})
	}
	book := map[string]any{
		"id": b.ID, "title": b.Title, "subtitle": nil, "release_date": b.Released,
		"description": b.Description, "slug": b.Slug, "contributions": contribs,
		"image": map[string]any{"url": fmt.Sprintf("https://assets.hardcover.app/edition/%d/demo.jpg", b.ID)},
	}
	ids := map[string]any{"hardcover": b.ID, "hardcover_slug": b.Slug}
	var series []map[string]any
	if b.Series != "" {
		series = append(series, map[string]any{"position": b.Position, "series": map[string]any{"id": b.SeriesID, "name": b.Series}})
		ids["hardcover_series"] = b.SeriesID
	}
	book["book_series"] = series
	book["release_year"], _ = strconv.Atoi(b.Released[:4])
	if b.Pages > 0 {
		book["pages"] = b.Pages
	} else {
		book["pages"] = nil
	}
	// Its readers' tags, the most used first; genres it shares with its
	// first author's other books.
	var tags []any
	for i, g := range pick(int64(b.ID), hardcoverGenres) {
		tags = append(tags, map[string]any{"tag": g, "tagSlug": strings.ToLower(strings.ReplaceAll(g, " ", "-")), "category": "Genre", "count": 40 - 9*i})
	}
	book["cached_tags"] = map[string]any{"Genre": tags, "Mood": []any{map[string]any{"tag": "reflective", "tagSlug": "reflective", "category": "Mood", "count": 12}}}
	w := provider.Work{
		Candidate: provider.Candidate{Source: "hardcover", ID: strconv.Itoa(b.ID), Type: "book", Title: b.Title,
			ReleaseDate: provider.Date(b.Released), Overview: b.Description},
		ExternalIDs: ids,
	}
	return catalog("book", "hardcover", w, map[string]any{"books": []any{book}}, b.Description)
}

// hardcoverGenres are Hardcover genre tags the demo's books take turns at.
var hardcoverGenres = [][]string{{"Fiction", "Fantasy"}, {"Science Fiction", "Fiction", "Space Opera"}, {"Mystery", "Thriller"},
	{"Nonfiction", "History"}, {"Fiction", "Romance"}, {"Young Adult", "Fantasy", "Adventure"}, {"Nonfiction", "Science"}}

// hardcoverSeries is a Hardcover series, from its series(where: {id})
// query: every edition-level book in it, translations and split editions
// too, which SeriesFrom leaves out.
type hardcoverSeries struct {
	ID    int
	Name  string
	Slug  string
	Books []seriesBook
}

type seriesBook struct {
	ID       int
	Title    string
	Position float64
	Released string // YYYY-MM-DD, or "" for announced
	Readers  int    // users_count: 0 for a translation nobody logged
}

func (h hardcoverSeries) series() (*provider.Series, error) {
	var rows []map[string]any
	for _, b := range h.Books {
		var rel, year any
		if b.Released != "" {
			rel = b.Released
			year, _ = strconv.Atoi(b.Released[:4])
		}
		rows = append(rows, map[string]any{"position": b.Position, "book": map[string]any{
			"id": b.ID, "title": b.Title, "slug": fmt.Sprintf("demo-%d", b.ID), "release_date": rel, "release_year": year,
			"users_count": b.Readers, "image": map[string]any{"url": fmt.Sprintf("https://assets.hardcover.app/edition/%d/demo.jpg", b.ID)},
		}})
	}
	raw, err := json.Marshal(map[string]any{"series": []any{map[string]any{"name": h.Name, "slug": h.Slug, "book_series": rows}}})
	if err != nil {
		return nil, err
	}
	return hardcover.SeriesFrom(raw)
}

// tmdbCollection is a TMDB /collection/{id}: its films.
type tmdbCollection struct {
	ID    int64
	Name  string
	Parts []tmdbWork // ID, Title, Released, Overview
}

func (c tmdbCollection) series() (*provider.Series, error) {
	var parts []map[string]any
	for _, p := range c.Parts {
		parts = append(parts, map[string]any{"id": p.ID, "title": p.Title, "original_title": p.Title, "release_date": p.Released,
			"overview": p.Overview, "poster_path": fmt.Sprintf("/demo%d.jpg", p.ID), "media_type": "movie"})
	}
	raw, err := json.Marshal(map[string]any{"id": c.ID, "name": c.Name, "parts": parts})
	if err != nil {
		return nil, err
	}
	return tmdb.CollectionFrom(raw)
}

// openLibraryBook is an Open Library work: a search for its key, and
// its record, which holds the description.
type openLibraryBook struct {
	Key         string // OL…W
	Title       string
	Author      string
	Year        int
	Cover       int64
	Description string
}

func (b openLibraryBook) work() catalogWork {
	doc := map[string]any{"key": "/works/" + b.Key, "title": b.Title, "author_name": []string{b.Author},
		"first_publish_year": b.Year, "cover_i": b.Cover, "edition_count": 3}
	record := map[string]any{"key": "/works/" + b.Key, "title": b.Title, "covers": []int64{b.Cover},
		"description": map[string]any{"type": "/type/text", "value": b.Description},
		"subjects":    pick(int64(b.Cover), [][]string{{"Fiction", "Love stories"}, {"Boatbuilding", "Nonfiction"}, {"Fiction", "Historical fiction"}})}
	w := provider.Work{
		Candidate: provider.Candidate{Source: "openlibrary", ID: b.Key, Type: "book", Title: b.Title,
			ReleaseDate: fuzzy.Date(strconv.Itoa(b.Year)), Hint: b.Author, Overview: b.Description},
		ExternalIDs: map[string]any{"openlibrary": b.Key},
	}
	snapshot := map[string]any{"search": map[string]any{"numFound": 1, "start": 0, "docs": []any{doc}}, "work": record}
	return catalog("book", "openlibrary", w, snapshot, b.Description)
}

// aniListMedia is an AniList entry: a manga (fetched as a comic) or an
// anime entry (a film, or a show's first season).
type aniListMedia struct {
	ID          int64
	Mal         int64
	Format      string // MANGA, TV, MOVIE…
	Status      string // FINISHED, RELEASING
	English     string
	Romaji      string
	Native      string
	Start       [3]int // year, month, day
	Description string // with AniList's HTML: <br>, <i>
	Plain       string // the description as shown, tags stripped
	Episodes    int
	Duration    int // anime: minutes per episode, a film's runtime
	Aired       int // a season airing: episodes out
	Chapters    int
	Volumes     int
	Staff       string // manga: the story's author
	Studio      string // anime
}

func (m aniListMedia) title() (string, string) {
	if m.English != "" {
		return m.English, m.Romaji
	}
	return m.Romaji, m.Native
}

func (m aniListMedia) date() string {
	return fmt.Sprintf("%04d-%02d-%02d", m.Start[0], m.Start[1], m.Start[2])
}

func (m aniListMedia) raw(kind string) map[string]any {
	media := map[string]any{
		"id": m.ID, "idMal": nullIfZero(m.Mal), "type": kind, "format": m.Format, "status": m.Status,
		"title":       map[string]any{"romaji": m.Romaji, "english": nullIfEmpty(m.English), "native": m.Native},
		"startDate":   map[string]any{"year": m.Start[0], "month": m.Start[1], "day": m.Start[2]},
		"description": m.Description,
		"coverImage":  map[string]any{"extraLarge": m.cover(kind)},
		"genres":      m.genres(),
	}
	if kind == "MANGA" {
		media["chapters"], media["volumes"] = nullIfZero(int64(m.Chapters)), nullIfZero(int64(m.Volumes))
		media["staff"] = map[string]any{"edges": []any{map[string]any{"role": "Story & Art", "node": map[string]any{"name": map[string]any{"full": m.Staff}}}}}
	} else {
		media["episodes"] = nullIfZero(int64(m.Episodes))
		media["duration"] = nullIfZero(int64(m.Duration))
		media["nextAiringEpisode"] = nil
		if m.Status == "RELEASING" {
			media["nextAiringEpisode"] = map[string]any{"episode": m.Aired + 1}
		}
		studios := []any{}
		if m.Studio != "" {
			studios = append(studios, map[string]any{"name": m.Studio})
		}
		media["studios"] = map[string]any{"nodes": studios}
	}
	return map[string]any{"Media": media}
}

// genres are the entry's AniList genres, in turn by its id.
func (m aniListMedia) genres() []string {
	return pick(m.ID, [][]string{{"Adventure", "Fantasy"}, {"Slice of Life", "Comedy"}, {"Drama", "Romance"},
		{"Mystery", "Supernatural"}, {"Sports", "Drama"}, {"Sci-Fi", "Mecha"}, {"Comedy", "Ecchi"}})
}

// cover is the entry's cover image URL; kind is MANGA or ANIME.
func (m aniListMedia) cover(kind string) string {
	return fmt.Sprintf("https://s4.anilist.co/file/anilistcdn/media/%s/cover/large/bx%d-demo.png", strings.ToLower(kind), m.ID)
}

func (m aniListMedia) ids() map[string]any {
	ids := map[string]any{"anilist": m.ID}
	if m.Mal != 0 {
		ids["mal"] = m.Mal
	}
	return ids
}

// manga is the entry fetched as a comic.
func (m aniListMedia) manga() catalogWork {
	title, original := m.title()
	w := provider.Work{
		Candidate: provider.Candidate{Source: "anilist", ID: strconv.FormatInt(m.ID, 10), Type: "comic", Title: title,
			OriginalTitle: original, ReleaseDate: provider.Date(m.date()), Overview: m.Plain, Hint: m.Staff},
		ExternalIDs: m.ids(),
	}
	return catalog("comic", "anilist", w, m.raw("MANGA"), m.Plain)
}

// anime is the entry fetched as a show, with itself as its only season:
// what adding one does before its chain is walked.
func (m aniListMedia) anime() catalogWork {
	title, original := m.title()
	w := provider.Work{
		Candidate: provider.Candidate{Source: "anilist", ID: strconv.FormatInt(m.ID, 10), Type: "show", Title: title,
			OriginalTitle: original, ReleaseDate: provider.Date(m.date()), Overview: m.Plain},
		ExternalIDs: m.ids(),
		Seasons: []provider.Season{{Number: 1, Title: title, ReleaseDate: provider.Date(m.date()),
			ExternalIDs: map[string]any{"anilist": m.ID}}},
	}
	return catalog("show", "anilist", w, m.raw("ANIME"), m.Plain)
}

// film is the entry fetched as a movie.
func (m aniListMedia) film() catalogWork {
	title, original := m.title()
	w := provider.Work{
		Candidate: provider.Candidate{Source: "anilist", ID: strconv.FormatInt(m.ID, 10), Type: "movie", Title: title,
			OriginalTitle: original, ReleaseDate: provider.Date(m.date()), Overview: m.Plain},
		ExternalIDs: m.ids(),
	}
	return catalog("movie", "anilist", w, m.raw("ANIME"), m.Plain)
}

// described is c with what a search says about the entry as a typ (show
// or movie): its format, a show's episodes, its studio (demo_test.go
// checks it against what the AniList client makes of raw).
func (m aniListMedia) described(c store.MatchCandidate, typ string) store.MatchCandidate {
	c.Format, c.Hint = m.Format, m.Studio
	if typ == "show" {
		c.Episodes = m.Episodes
	}
	return c
}

// entry is the media as a walk sees it, with its chain relations.
func (m aniListMedia) entry(edges ...anilist.Edge) anilist.Entry {
	e := anilist.Entry{ID: m.ID, MalID: m.Mal, Format: m.Format, Status: m.Status, English: m.English, Romaji: m.Romaji,
		Native: m.Native, Start: provider.Date(m.date()), Description: m.Plain, Genres: m.genres(), Edges: edges}
	if m.Episodes > 0 {
		n := m.Episodes
		e.Episodes = &n
	}
	if m.Duration > 0 {
		d := m.Duration
		e.Duration = &d
	}
	aired := map[string]int{"FINISHED": m.Episodes, "RELEASING": m.Aired}[m.Status]
	e.Aired = &aired
	return e
}

// chain is a walked chain of these entries, in order: TV ones are its
// seasons, the rest its films.
func chain(media []aniListMedia) *anilist.Chain {
	ch := &anilist.Chain{Seed: media[0].ID}
	var prev int64
	for i, m := range media {
		var edges []anilist.Edge
		if prev != 0 {
			edges = append(edges, anilist.Edge{Rel: "PREQUEL", ID: prev})
		}
		if next := media[i+1:]; len(next) > 0 {
			edges = append(edges, anilist.Edge{Rel: "SEQUEL", ID: next[0].ID})
		}
		prev = m.ID
		e := m.entry(edges...)
		if m.Format == "TV" {
			ch.Seasons = append(ch.Seasons, e)
		} else {
			ch.Films = append(ch.Films, e)
		}
		if m.Status != "FINISHED" {
			ch.Open = true
		}
	}
	return ch
}

// igdbCoverID is the image_id of a demo IGDB game's cover.
func igdbCoverID(game int64) string { return fmt.Sprintf("co%x", game) }

// igdbCoverURL is where IGDB serves it (igdb.SteamGame.CoverURL).
func igdbCoverURL(game int64) string {
	return "https://images.igdb.com/igdb/image/upload/t_cover_big_2x/" + igdbCoverID(game) + ".jpg"
}

// igdbGame is an IGDB game, from a games query for its id.
type igdbGame struct {
	ID         int64
	Name       string
	Released   string // YYYY-MM-DD, or YYYY for one only announced
	Summary    string
	Platforms  [][2]string // name, abbreviation
	Steam      int64       // its Steam app, if IGDB knows one
	Collection int64
	SeriesName string
}

func (g igdbGame) work() catalogWork {
	t, err := time.Parse(time.DateOnly, g.Released)
	format := 0 // IGDB's date_format: a day
	if err != nil {
		t, _ = time.Parse(time.DateOnly, g.Released+"-12-31")
		format = 2 // a year
	}
	var plats []map[string]any
	var hint string
	for i, p := range g.Platforms {
		plats = append(plats, map[string]any{"name": p[0], "abbreviation": p[1]})
		if i > 0 {
			hint += ", "
		}
		hint += p[1]
	}
	page := fmt.Sprintf("https://www.igdb.com/games/demo-%d", g.ID)
	game := map[string]any{
		"id": g.ID, "name": g.Name, "first_release_date": t.Unix(), "summary": g.Summary,
		"release_dates": []any{map[string]any{"id": g.ID, "date": t.Unix(), "date_format": format}},
		"cover":         map[string]any{"image_id": igdbCoverID(g.ID)}, "platforms": plats,
		"url": page,
	}
	// IGDB leaves out a field it has nothing for.
	kinds := pick(g.ID, [][2][]string{{{"Simulator", "Indie"}, nil}, {{"Adventure", "Puzzle"}, {"Fantasy"}},
		{{"Role-playing (RPG)"}, {"Fantasy", "Open world"}}, {{"Strategy"}, {"Science fiction"}}, {{"Platform", "Indie"}, {"Comedy"}}})
	for i, field := range []string{"genres", "themes"} {
		var named []any
		for _, n := range kinds[i] {
			named = append(named, map[string]any{"id": igdbGenreIDs[field+"/"+n], "name": n})
		}
		if named != nil {
			game[field] = named
		}
	}
	ids := map[string]any{"igdb": g.ID, "igdb_url": page}
	if g.Steam != 0 {
		// IGDB's uid is text; Fetch keeps it as it comes.
		game["external_games"] = []any{
			map[string]any{"uid": strconv.FormatInt(g.Steam, 10), "external_game_source": 1},
			map[string]any{"uid": fmt.Sprintf("demo-%d", g.ID), "external_game_source": 5},
		}
		ids["steam"] = strconv.FormatInt(g.Steam, 10)
	}
	if g.Collection != 0 {
		game["collections"] = []any{map[string]any{"id": g.Collection, "name": g.SeriesName}}
		ids["igdb_collection"] = g.Collection
	}
	w := provider.Work{
		Candidate: provider.Candidate{Source: "igdb", ID: strconv.FormatInt(g.ID, 10), Type: "game", Title: g.Name,
			ReleaseDate: provider.Date(g.Released), Overview: g.Summary, Hint: hint},
		ExternalIDs: ids,
	}
	return catalog("game", "igdb", w, []any{game}, g.Summary)
}

// bggGame is a BoardGameGeek thing, kept as the item's JSON. Its
// description is escaped as the XML API sends it (&#10; for line breaks).
type bggGame struct {
	ID          int64
	Name        string
	Year        int
	Description string // as shown
	Escaped     string // as sent
	Players     [2]int
	Minutes     int
	Designer    string
	Expansion   bool
}

func (g bggGame) work() catalogWork {
	typ := "boardgame"
	if g.Expansion {
		typ = "boardgameexpansion"
	}
	item := map[string]any{
		"type": typ, "id": g.ID, "names": []any{map[string]any{"type": "primary", "value": g.Name}},
		"yearpublished": strconv.Itoa(g.Year), "description": g.Escaped,
		"image":      fmt.Sprintf("https://cf.geekdo-images.com/demo%d/pic.jpg", g.ID),
		"thumbnail":  fmt.Sprintf("https://cf.geekdo-images.com/demo%d/thumb.jpg", g.ID),
		"minplayers": strconv.Itoa(g.Players[0]), "maxplayers": strconv.Itoa(g.Players[1]),
		"playingtime": strconv.Itoa(g.Minutes), "minage": "10",
		"links": []any{map[string]any{"type": "boardgamedesigner", "id": g.ID + 1000, "value": g.Designer}},
	}
	for i, c := range pick(g.ID, [][]string{{"Economic", "Nautical"}, {"Adventure", "Exploration"}, {"Nautical", "Economic", "Expansion for Base-game"}}) {
		item["links"] = append(item["links"].([]any), map[string]any{"type": "boardgamecategory", "id": g.ID + 2000 + int64(i), "value": c})
	}
	w := provider.Work{
		Candidate: provider.Candidate{Source: "bgg", ID: strconv.FormatInt(g.ID, 10), Type: "board_game", Title: g.Name,
			ReleaseDate: fuzzy.Date(strconv.Itoa(g.Year)), Overview: g.Description, Hint: g.Designer},
		ExternalIDs: map[string]any{"bgg": g.ID},
	}
	return catalog("board_game", "bgg", w, item, g.Description)
}

// comicVineVolume is a ComicVine volume (a series of issues), from
// /volume/4050-{id}/.
type comicVineVolume struct {
	ID        int64
	Name      string
	StartYear int
	Issues    int
	Deck      string
	Publisher string
	Slug      string
}

func (v comicVineVolume) work() catalogWork {
	site := fmt.Sprintf("https://comicvine.gamespot.com/%s/4050-%d/", v.Slug, v.ID)
	vol := map[string]any{
		"id": v.ID, "name": v.Name, "start_year": strconv.Itoa(v.StartYear), "count_of_issues": v.Issues, "deck": v.Deck,
		"site_detail_url": site, "publisher": map[string]any{"name": v.Publisher},
		"image": map[string]any{"medium_url": fmt.Sprintf("https://comicvine.gamespot.com/a/uploads/scale_medium/demo/%d.jpg", v.ID)},
	}
	w := provider.Work{
		Candidate: provider.Candidate{Source: "comicvine", ID: strconv.FormatInt(v.ID, 10), Type: "comic", Title: v.Name,
			ReleaseDate: fuzzy.Date(strconv.Itoa(v.StartYear)), Overview: v.Deck, Hint: fmt.Sprintf("%s · %d #", v.Publisher, v.Issues)},
		ExternalIDs: map[string]any{"comicvine": v.ID, "comicvine_url": site},
	}
	raw := map[string]any{"error": "OK", "status_code": 1, "number_of_total_results": 1, "results": vol}
	return catalog("comic", "comicvine", w, raw, v.Deck)
}

// podcastFeed is a Podcast Index feed, from /podcasts/byfeedid.
type podcastFeed struct {
	ID          int64
	Title       string
	Author      string
	URL         string // the feed
	Description string
	ITunes      int64
}

func (f podcastFeed) work() catalogWork {
	feed := map[string]any{
		"id": f.ID, "title": f.Title, "author": f.Author, "url": f.URL, "description": f.Description,
		"image": "https://podcasts.example.com/art/" + strconv.FormatInt(f.ID, 10) + ".jpg", "artwork": "",
		"itunesId": nullIfZero(f.ITunes), "language": "en", "dead": 0,
		"categories": pick(f.ID, []map[string]string{{"9": "Business", "77": "Society", "78": "Culture"}, {"55": "News", "59": "Politics"}, {"67": "Science", "68": "Nature"}}),
	}
	ids := map[string]any{"podcastindex": f.ID, "feed_url": f.URL}
	if f.ITunes != 0 {
		ids["itunes"] = f.ITunes
	}
	w := provider.Work{
		Candidate: provider.Candidate{Source: "podcastindex", ID: strconv.FormatInt(f.ID, 10), Type: "podcast", Title: f.Title,
			Overview: f.Description, Hint: f.Author},
		ExternalIDs: ids,
	}
	raw := map[string]any{"status": "true", "feed": feed, "description": "Found matching feed"}
	return catalog("podcast", "podcastindex", w, raw, f.Description)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullIfZero(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}
