package web

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/mechie/butaca/internal/store"
)

func TestSourceFor(t *testing.T) {
	work := func(typ, ids string) store.Work {
		w := store.Work{Type: typ}
		if err := json.Unmarshal([]byte(ids), &w.ExternalIDs); err != nil {
			t.Fatal(err)
		}
		return w
	}
	cases := []struct {
		w    store.Work
		want string
	}{
		{work("movie", `{"tmdb": 438631, "imdb": "tt1160419"}`), "https://www.themoviedb.org/movie/438631"},
		{work("show", `{"tmdb": 63639}`), "https://www.themoviedb.org/tv/63639"},
		{work("book", `{"hardcover": 28722, "hardcover_slug": "frankenstein"}`), "https://hardcover.app/books/frankenstein"},
		{work("book", `{"openlibrary": "OL1001W"}`), "https://openlibrary.org/works/OL1001W"},
		{work("comic", `{"anilist": 9001, "mal": 1}`), "https://anilist.co/manga/9001"},
		{work("show", `{"anilist": 154587}`), "https://anilist.co/anime/154587"},
		{work("comic", `{"comicvine": 4001, "comicvine_url": "https://comicvine.gamespot.com/x/4050-4001/"}`), "https://comicvine.gamespot.com/x/4050-4001/"},
		{work("comic", `{"comicvine": 4001, "comicvine_url": "javascript:alert(1)"}`), "https://comicvine.gamespot.com/volume/4050-4001/"},
		{work("podcast", `{"podcastindex": 5001}`), "https://podcastindex.org/podcast/5001"},
		{work("board_game", `{"bgg": 9001}`), "https://boardgamegeek.com/boardgame/9001"},
		{work("book", `{"hardcover_slug": "a/b?c"}`), "https://hardcover.app/books/a%2Fb%3Fc"},
		{work("game", `{"igdb": 113112, "steam": "1145360"}`), ""},
		{work("other", `{}`), ""},
	}
	for _, c := range cases {
		got, ok := sourceFor(c.w)
		if ok != (c.want != "") || got.URL != c.want {
			t.Errorf("%v: %q %v, want %q", c.w.ExternalIDs, got.URL, ok, c.want)
		}
	}
	for id, p := range providers {
		if p.Home == "" {
			t.Errorf("%s has no home page", id)
		}
		if p.Logo != "" {
			if _, err := fs.Stat(staticFS, "static/"+p.Logo); err != nil {
				t.Errorf("%s logo: %v", id, err)
			}
		}
	}
}
