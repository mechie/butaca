package sharelink

import (
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/registry"
)

// All IDs and slugs here are invented.
func TestParse(t *testing.T) {
	cases := []struct {
		url  string
		want Link
	}{
		{"https://www.themoviedb.org/movie/101-northbound", Link{Site: "tmdb", Source: "tmdb", Kind: KindID, Ref: "101", Type: "movie", Query: "northbound"}},
		{"https://www.themoviedb.org/tv/201-paper-moons/season/2?language=ca", Link{Site: "tmdb", Source: "tmdb", Kind: KindID, Ref: "201", Type: "show", Query: "paper moons"}},
		{"https://themoviedb.org/movie/101", Link{Site: "tmdb", Source: "tmdb", Kind: KindID, Ref: "101", Type: "movie"}},
		{"https://www.imdb.com/title/tt0000101/?ref_=nv_sr_1", Link{Site: "imdb", Source: "tmdb", Kind: provider.RefIMDb, Ref: "tt0000101"}},
		{"https://m.imdb.com/title/tt0000101", Link{Site: "imdb", Source: "tmdb", Kind: provider.RefIMDb, Ref: "tt0000101"}},
		{"https://www.imdb.com/es/title/tt0000101/", Link{Site: "imdb", Source: "tmdb", Kind: provider.RefIMDb, Ref: "tt0000101"}},
		{"https://anilist.co/manga/9001/Glass-Harbor/", Link{Site: "anilist", Source: "anilist", Kind: KindID, Ref: "9001", Type: "comic", Query: "Glass Harbor"}},
		{"https://anilist.co/anime/9002/Lantern-Days", Link{Site: "anilist", Source: "anilist", Kind: provider.RefAnime, Ref: "9002", Query: "Lantern Days"}},
		{"https://anilist.co/anime/9002", Link{Site: "anilist", Source: "anilist", Kind: provider.RefAnime, Ref: "9002"}},
		{"https://myanimelist.net/manga/9003/Glass_Harbor", Link{Site: "myanimelist", Type: "comic", Query: "Glass Harbor"}},
		{"https://www.igdb.com/games/tidebreaker--1", Link{Site: "igdb", Source: "igdb", Kind: provider.RefSlug, Ref: "tidebreaker--1", Type: "game", Query: "tidebreaker"}},
		{"https://store.steampowered.com/app/999001/Tidebreaker/", Link{Site: "steam", Source: "igdb", Kind: provider.RefSteam, Ref: "999001", Type: "game", Query: "Tidebreaker"}},
		{"https://steamcommunity.com/app/999001", Link{Site: "steam", Source: "igdb", Kind: provider.RefSteam, Ref: "999001", Type: "game"}},
		{"https://hardcover.app/books/the-long-orbit", Link{Site: "hardcover", Source: "hardcover", Kind: provider.RefSlug, Ref: "the-long-orbit", Type: "book", Query: "the long orbit"}},
		{"https://openlibrary.org/works/OL123W/The_Long_Orbit", Link{Site: "openlibrary", Source: "openlibrary", Kind: KindID, Ref: "OL123W", Type: "book", Query: "The Long Orbit"}},
		{"https://openlibrary.org/books/OL456M/The_Long_Orbit", Link{Site: "openlibrary", Type: "book", Query: "The Long Orbit"}},
		{"https://comicvine.gamespot.com/glass-harbor/4050-4001/", Link{Site: "comicvine", Source: "comicvine", Kind: KindID, Ref: "4001", Type: "comic", Query: "glass harbor"}},
		{"https://comicvine.gamespot.com/glass-harbor-1/4000-5555/", Link{Site: "comicvine", Type: "comic", Query: "glass harbor 1"}},
		{"https://podcastindex.org/podcast/5001", Link{Site: "podcastindex", Source: "podcastindex", Kind: KindID, Ref: "5001", Type: "podcast"}},
		{"https://boardgamegeek.com/boardgame/12345/harbor-masters", Link{Site: "bgg", Source: "bgg", Kind: KindID, Ref: "12345", Type: "board_game", Query: "harbor masters"}},
		{"https://letterboxd.com/film/northbound-2024/", Link{Site: "letterboxd", Type: "movie", Query: "northbound"}},
		{"https://letterboxd.com/alex/film/northbound/", Link{Site: "letterboxd", Type: "movie", Query: "northbound"}},
		{"https://boxd.it/abc1", Link{Site: "letterboxd", Type: "movie"}},
		{"https://www.goodreads.com/book/show/777.The_Long_Orbit", Link{Site: "goodreads", Type: "book", Query: "The Long Orbit"}},
		{"https://www.goodreads.com/book/show/777-the-long-orbit", Link{Site: "goodreads", Type: "book", Query: "the long orbit"}},
		{"https://open.spotify.com/show/abc", Link{Site: "spotify", Type: "podcast"}},
		{"https://www.youtube.com/watch?v=abc", Link{}},
		{"https://example.com/movie/101", Link{}},
		// Look-alikes and odd paths aren't recognized.
		{"https://themoviedb.org.example.com/movie/101", Link{}},
		{"https://www.themoviedb.org/person/101", Link{}},
		{"https://www.imdb.com/name/nm0000101/", Link{}},
		{"https://anilist.co/manga/abc", Link{}},
		{"https://anilist.co/anime/abc/Lantern-Days", Link{}},
		{"https://hardcover.app/books/The%20Orbit", Link{}},
	}
	for _, c := range cases {
		c.want.URL = c.url
		if got := Parse(c.url); got != c.want {
			t.Errorf("Parse(%q)\n got %+v\nwant %+v", c.url, got, c.want)
		}
	}
	for _, bad := range []string{"", "not a link", "ftp://themoviedb.org/movie/1", "javascript:alert(1)", "/movie/101"} {
		if got := Parse(bad); got != (Link{}) {
			t.Errorf("Parse(%q) = %+v", bad, got)
		}
	}
	if !Parse("https://www.themoviedb.org/movie/101").Recognized() || Parse("https://letterboxd.com/film/northbound/").Recognized() {
		t.Error("Recognized")
	}
	if Parse("https://boardgamegeek.com/boardgame/12345").BGGID() != "12345" || Parse("https://www.themoviedb.org/movie/101").BGGID() != "" {
		t.Error("BGGID")
	}
}

// A work's page at its provider, shared back, names that work.
func TestParseProviderPages(t *testing.T) {
	samples := map[string][]struct{ typ, id string }{
		"tmdb":         {{"movie", "101"}, {"show", "201"}},
		"anilist":      {{"comic", "9001"}, {"show", "9002"}, {"movie", "9003"}},
		"openlibrary":  {{"book", "OL123W"}},
		"comicvine":    {{"comic", "4001"}},
		"podcastindex": {{"podcast", "5001"}},
		"bgg":          {{"board_game", "12345"}},
	}
	for _, p := range registry.Sources {
		if p.Page == nil {
			continue
		}
		if len(samples[p.ID]) == 0 {
			t.Errorf("%s: no sample page", p.ID)
		}
		for _, s := range samples[p.ID] {
			page := p.Page(s.typ, s.id)
			l := Parse(page)
			if l.Source != p.ID || l.Ref != s.id || (l.Type != "" && l.Type != s.typ) {
				t.Errorf("Parse(%q) = %+v", page, l)
			}
		}
	}
}

func TestFind(t *testing.T) {
	cases := []struct{ url, text, want string }{
		{"https://www.themoviedb.org/movie/101", "", "https://www.themoviedb.org/movie/101"},
		{"", "Northbound https://www.themoviedb.org/movie/101", "https://www.themoviedb.org/movie/101"},
		{"", "Watch this! (https://youtu.be/abc).", "https://youtu.be/abc"},
		{"not a url", "see https://letterboxd.com/film/northbound/, it's great", "https://letterboxd.com/film/northbound/"},
		{"", "no link here", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		if got := Find(c.url, c.text); got != c.want {
			t.Errorf("Find(%q, %q) = %q, want %q", c.url, c.text, got, c.want)
		}
	}
}

func TestTitle(t *testing.T) {
	cases := []struct{ url, title, text, want string }{
		{"https://www.youtube.com/watch?v=abc", "Northbound - Official Trailer - YouTube", "", "Northbound - Official Trailer"},
		{"https://www.goodreads.com/book/show/777", "The Long Orbit by Ada Quill | Goodreads", "", "The Long Orbit"},
		{"https://www.imdb.com/title/tt0000101/", "Northbound (2024) - IMDb", "", "Northbound"},
		{"https://www.imdb.com/title/tt0000201/", "Paper Moons (TV Series 2022–2024) - IMDb", "", "Paper Moons"},
		{"https://store.steampowered.com/app/999001/", "Save 40% on Tidebreaker on Steam", "", "Tidebreaker"},
		{"https://letterboxd.com/film/northbound/", "", "Northbound (2024) • Letterboxd https://letterboxd.com/film/northbound/", "Northbound"},
		{"https://example.com/x", "Harbor Masters | example.com", "", "Harbor Masters"},
		{"https://boardgamegeek.com/boardgame/12345", "Harbor Masters | Board Game | BoardGameGeek", "", "Harbor Masters"},
		// The title field is only the link: use the text, then the slug.
		{"https://hardcover.app/books/the-long-orbit", "https://hardcover.app/books/the-long-orbit", "", "the long orbit"},
		{"https://hardcover.app/books/the-long-orbit", "", "https://hardcover.app/books/the-long-orbit", "the long orbit"},
		{"", "", "", ""},
		// A separator in the title itself stays.
		{"https://example.com/x", "Spider-Man - Into the Lanterns", "", "Spider-Man - Into the Lanterns"},
	}
	for _, c := range cases {
		if got := Title(Parse(c.url), c.title, c.text); got != c.want {
			t.Errorf("Title(%q, %q, %q) = %q, want %q", c.url, c.title, c.text, got, c.want)
		}
	}
}

func TestRecognizedNeedsSourceAndRef(t *testing.T) {
	for l, want := range map[Link]bool{
		{Source: "tmdb", Ref: "101"}: true,
		{Source: "tmdb"}:             false,
		{Ref: "101"}:                 false,
		{}:                           false,
	} {
		if got := l.Recognized(); got != want {
			t.Errorf("%+v.Recognized() = %v", l, got)
		}
	}
}

func TestFindSkipsUnusableLinks(t *testing.T) {
	if got, want := Find("", "see https://. and https://example.com/a"), "https://example.com/a"; got != want {
		t.Errorf("Find = %q, want %q", got, want)
	}
	prefix := "https://example.com/"
	atLimit := prefix + strings.Repeat("a", 2048-len(prefix))
	for url, want := range map[string]string{atLimit: atLimit, atLimit + "a": ""} {
		if got := Find(url, ""); got != want {
			t.Errorf("Find of a %d byte URL = %d bytes, want %d", len(url), len(got), len(want))
		}
		if got := Parse(url).URL; got != want {
			t.Errorf("Parse of a %d byte URL keeps %d bytes, want %d", len(url), len(got), len(want))
		}
	}
}

func TestParseOtherSites(t *testing.T) {
	for _, c := range []struct {
		url  string
		want Link
	}{
		{"https://www.goodreads.com/book/show/777.The%20Long%20Orbit", Link{Site: "goodreads", Type: "book", Query: "The Long Orbit"}},
		{"https://letterboxd.com/alex/film/", Link{}},
		{"https://letterboxd.com/alex/list/northbound/", Link{}},
		{"https://open.spotify.com/episode/abc", Link{Site: "spotify", Type: "podcast"}},
		{"https://open.spotify.com/track/abc", Link{}},
	} {
		c.want.URL = c.url
		if got := Parse(c.url); got != c.want {
			t.Errorf("Parse(%q)\n got %+v\nwant %+v", c.url, got, c.want)
		}
	}
}

func TestTitleIsCapped(t *testing.T) {
	for _, c := range []struct{ n, want int }{{199, 199}, {200, 200}, {201, 200}, {300, 200}} {
		if got := Title(Link{}, strings.Repeat("é", c.n), ""); len([]rune(got)) != c.want {
			t.Errorf("%d runes become %d, want %d", c.n, len([]rune(got)), c.want)
		}
	}
}
