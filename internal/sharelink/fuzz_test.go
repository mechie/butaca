package sharelink

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

// What another app shares is anyone's text. Find returns a web link from
// it or nothing; Parse turns it into a reference a provider can look up,
// never one with spaces or slashes that could change the lookup's path,
// and only work types Butaca has.
func FuzzShared(f *testing.F) {
	for _, s := range []string{
		"https://www.themoviedb.org/movie/101-northbound", "Look: https://www.imdb.com/title/tt0000101/ !",
		"https://anilist.co/manga/9001/Glass-Harbor/", "https://anilist.co/anime/9002/Lantern-Days",
		"https://store.steampowered.com/app/999001/Tidebreaker/",
		"https://www.igdb.com/games/tidebreaker--1", "https://openlibrary.org/works/OL1W/x",
		"https://comicvine.gamespot.com/x/4050-12/", "https://boardgamegeek.com/boardgame/1/x",
		"javascript:alert(1)", "https://evil.example/%2e%2e/", "http://[::1]:80/movie/1",
	} {
		f.Add(s, "")
		f.Add("", "shared "+s+".")
	}
	types := []string{"", "movie", "show", "book", "comic", "game", "board_game", "podcast", "live_event", "other"}
	f.Fuzz(func(t *testing.T, rawURL, text string) {
		found := Find(rawURL, text)
		if found != "" {
			u, err := url.Parse(found)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				t.Fatalf("Find(%q, %q) = %q, not a web link", rawURL, text, found)
			}
			if !strings.Contains(rawURL, found) && !strings.Contains(text, found) {
				t.Fatalf("Find(%q, %q) = %q, which neither holds", rawURL, text, found)
			}
		}
		for _, in := range []string{found, rawURL} {
			l := Parse(in)
			if !slices.Contains(types, l.Type) {
				t.Fatalf("Parse(%q): type %q", in, l.Type)
			}
			if l.Recognized() && (strings.ContainsAny(l.Ref, " \t\n/?#\\") || len(l.Ref) > 256) {
				t.Fatalf("Parse(%q): reference %q", in, l.Ref)
			}
		}
	})
}
