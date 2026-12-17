package match

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/store"
)

// Titles come from imports and from providers: whatever they hold, two
// titles compare from 0 to 1, the same either way round, and a title is
// wholly like itself.
func FuzzTitleSimilarity(f *testing.F) {
	for _, p := range [][2]string{
		{"Dune", "Dune: Part Two"}, {"The Matrix", "Matrix"}, {"L'Hivern", "Hivern"}, {"Rocky II", "Rocky 2"},
		{"Ocean's Eleven", "Oceans Eleven"}, {"Cel·la", "cella"}, {"a - b — c", "a: b"}, {"", " "}, {":", "-"},
		{"İstanbul", "istanbul"}, {"ß", "SS"}, {"\xff", "\xfe"}, {"the", "the the"},
	} {
		f.Add(p[0], p[1])
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		sim := TitleSimilarity(a, b)
		if math.IsNaN(sim) || sim < 0 || sim > 1 {
			t.Fatalf("TitleSimilarity(%q, %q) = %v", a, b, sim)
		}
		if back := TitleSimilarity(b, a); back != sim {
			t.Fatalf("TitleSimilarity(%q, %q) = %v, the other way %v", a, b, sim, back)
		}
		if self := TitleSimilarity(a, a); self != 1 && self != 0 {
			t.Fatalf("TitleSimilarity(%q, itself) = %v", a, self)
		}
	})
}

// Score takes anything a match and a candidate may hold, and the best of
// what it ranks is the one Decisive looks at.
func FuzzScore(f *testing.F) {
	f.Add("book", "Salt Sea", "Salt Sea Children", 1965, 1990, "Mara Quill", "Salt Sea", "", "1965-08-01", "Mara Quill")
	f.Add("podcast", "Harbor Talk", "", 0, 2025, "Ana Ruiz and Kim", "Harbor Talk", "Harbour Talk", "2020", "ruiz, Lee")
	f.Add("comic", "x", "", -5, 3000, " and , ", "x", "x", "abc", ",,and,")
	f.Add("board_game", "", "", math.MaxInt, math.MinInt, "&", "", "", "99999", "&&")
	f.Fuzz(func(t *testing.T, typ, title, alt string, year, seen int, creator, cTitle, cOriginal, cDate, hint string) {
		s := Subject{Type: typ, Titles: []string{title, alt}, Year: year, FirstSeen: seen, Creator: creator}
		c := store.MatchCandidate{Source: "x", ID: "1", Title: cTitle, OriginalTitle: cOriginal,
			ReleaseDate: fuzzy.Date(cDate), Hint: hint}
		score := Score(s, c)
		if math.IsNaN(score) || score < 0 || score > 1.2+1e-9 {
			t.Fatalf("Score(%+v, %+v) = %v", s, c, score)
		}
		other := c
		other.ID, other.Score = "2", score-Margin/2
		c.Score = score
		ranked := []store.MatchCandidate{other, c}
		Rank(ranked)
		if ranked[0].ID != "1" || Decisive(ranked) {
			t.Fatalf("ranked %+v: decisive %v", ranked, Decisive(ranked))
		}
	})
}

// A search result whose feed is the match's own is a sure match: what
// counts as the same feed is the same either way round, and never an
// empty or unparsed URL.
func FuzzSameFeed(f *testing.F) {
	for _, p := range [][2]string{
		{"https://www.Example.com/feed/", "http://example.com/feed"}, {"https://a.example/rss?auth=1", "https://a.example/rss?auth=2"},
		{"", ""}, {"antennapod_local:content://x", "antennapod_local:content://x"}, {"//host", "host"}, {"https://[::1]/", "http://[::1]"},
		{"https://example.com/%2F", "https://example.com//"},
	} {
		f.Add(p[0], p[1])
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		same := sameFeed(provider.Candidate{FeedURLs: []string{a}}, b)
		if same != store.SameFeed(b, a) {
			t.Fatalf("SameFeed(%q, %q) = %v, the other way %v", a, b, same, store.SameFeed(b, a))
		}
		if same && strings.TrimSpace(a) == "" {
			t.Fatalf("SameFeed(%q, %q)", a, b)
		}
	})
}

// A chain of any length, with titles that repeat: a season mapped by
// number is that season of the chain, one mapped by title is at least
// SeasonTitleMin like it, and the order of the chain's other seasons
// doesn't change where a sure title goes.
func FuzzMapChain(f *testing.F) {
	f.Add("Show", []byte{3, 1, 2, 0, 2}, "Final Season|Show Final|Show: Second Arc|Show 2|Show", "Second Arc|Final Season|")
	f.Add("", []byte{}, "", "")
	f.Add("A", []byte{9, 9, 9}, "A|A|A", "A|A")
	f.Fuzz(func(t *testing.T, show string, numbers []byte, chain, own string) {
		names := strings.Split(chain, "|")
		ch := &anilist.Chain{}
		for i := 0; i+1 < len(names) && len(ch.Seasons) < 12; i += 2 {
			ch.Seasons = append(ch.Seasons, anilist.Entry{ID: int64(100 + len(ch.Seasons)), English: names[i], Romaji: names[i+1]})
		}
		var seasons []store.KeepSeason
		for i, title := range strings.Split(own, "|") {
			if i >= 8 {
				break
			}
			k := store.KeepSeason{WorkID: int64(i + 1), Title: title, Passes: []store.PassBrief{{Status: "done"}}}
			if i < len(numbers) {
				k.Number = int(numbers[i])
			}
			seasons = append(seasons, k)
		}
		out, _ := MapSeasons(show, seasons, ch)
		if len(out) != len(seasons) {
			t.Fatalf("%d seasons mapped as %d", len(seasons), len(out))
		}
		for i, sm := range out {
			k := seasons[i]
			switch sm.How {
			case "number":
				if k.Number < 1 || k.Number > len(ch.Seasons) || sm.AniList != ch.Seasons[k.Number-1].ID || sm.Sure != (k.Title == "") {
					t.Fatalf("season %+v mapped as %+v", k, sm)
				}
			case "title":
				if k.Title == "" || sm.Score < SeasonTitleMin-0.005 || seasonSimilarity(show, k.Title, entry(ch, sm.AniList)) < SeasonTitleMin {
					t.Fatalf("season %+v mapped as %+v", k, sm)
				}
			case "":
				if sm.AniList != 0 || sm.Sure {
					t.Fatalf("season %+v mapped as %+v", k, sm)
				}
			default:
				t.Fatalf("how %+v", sm)
			}
		}
		// Reversed, the chain maps each season by title to the same entry
		// when that mapping was sure.
		rev := &anilist.Chain{Seasons: slices.Clone(ch.Seasons)}
		slices.Reverse(rev.Seasons)
		var titled []store.KeepSeason
		for _, k := range seasons {
			k.Number = 0
			titled = append(titled, k)
		}
		a, _ := MapSeasons(show, titled, ch)
		b, _ := MapSeasons(show, titled, rev)
		for i := range a {
			if a[i].Sure && (b[i].AniList != a[i].AniList || !b[i].Sure) {
				t.Fatalf("season %+v: %+v, reversed %+v", titled[i], a[i], b[i])
			}
		}
	})
}

func entry(ch *anilist.Chain, id int64) anilist.Entry {
	for _, e := range ch.Seasons {
		if e.ID == id {
			return e
		}
	}
	return anilist.Entry{}
}
