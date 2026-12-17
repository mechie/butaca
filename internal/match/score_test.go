package match

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

func TestTitleSimilarity(t *testing.T) {
	t.Parallel()
	cases := []struct {
		a, b     string
		min, max float64
	}{
		{"The Long Orbit", "Long Orbit", 1, 1},
		{"Salt and Static", "Salt & Static", 1, 1},
		{"Paper Moons", "paper moons!", 1, 1},
		{"Moons of Paper", "Paper Moons", 0.5, 0.85},                  // reordered, a word off
		{"Northbound", "Northbound: The Return", 0.88, 0.88},          // main title: discounted
		{"Iron Garden 2", "Iron Garden II", 1, 1},                     // roman numerals
		{"Iron Garden", "Iron Gardens", 0.85, 0.99},                   // a typo
		{"Iron Garden", "Iron Garden Saga Collected Edition", 0, 0.7}, // extra words
		{"Northbound", "Southbound", 0, 0.8},
		{"Dune", "Dune Messiah", 0.5, 0.5}, // the shared words alone are not a match
		{"Deep Field", "Small Hours", 0, 0.3},
	}
	for _, c := range cases {
		got := TitleSimilarity(c.a, c.b)
		if got < c.min-1e-9 || got > c.max+1e-9 {
			t.Errorf("TitleSimilarity(%q, %q) = %.3f, want %.2f–%.2f", c.a, c.b, got, c.min, c.max)
		}
		if back := TitleSimilarity(c.b, c.a); back != got {
			t.Errorf("not symmetric: %q/%q %.3f vs %.3f", c.a, c.b, got, back)
		}
	}
}

// slow is longer than the tests below take, even under the race
// detector on a busy CI runner, and far shorter than they took comparing
// in quadratic time (minutes).
const slow = 30 * time.Second

// A podcast's title comes from its feed, so two can be any length; they
// compare in moments, and only the same title is wholly like itself,
// however far into it the difference is.
func TestLongTitles(t *testing.T) {
	t.Parallel()
	word := strings.Repeat("x", 100_000)
	words := strings.Repeat("night signals ", 10_000)
	start := time.Now()
	got := []float64{
		TitleSimilarity(word, word), TitleSimilarity(word, word+"y"), TitleSimilarity("a"+word, "b"+word),
		TitleSimilarity(words, "harbor "+words), TitleSimilarity(words, "zebra "+words),
	}
	if d := time.Since(start); d > slow {
		t.Errorf("took %v", d)
	}
	if got[0] != 1 {
		t.Errorf("the same title: %.6f", got[0])
	}
	for i, sim := range got[1:] {
		if sim >= 1 || sim < 0.5 {
			t.Errorf("pair %d: %.6f", i+1, sim)
		}
	}
	// Past the first thousand runes, a rewritten rest counts in full.
	head := strings.Repeat("x", 1000)
	if sim := TitleSimilarity(head+strings.Repeat("a", 500), head+strings.Repeat("b", 500)); sim >= AutoAccept {
		t.Errorf("a different rest: %.3f", sim)
	}
	// A rest on one side only is all changed: 500 of 1500 runes.
	for _, pair := range [][2]string{{head + strings.Repeat("a", 500), head}, {head, head + strings.Repeat("a", 500)}} {
		if sim := TitleSimilarity(pair[0], pair[1]); math.Abs(sim-2.0/3) > 1e-9 {
			t.Errorf("a rest on one side: %.6f", sim)
		}
	}
}

// A creator's names are looked up in the hint's at once, however many
// either has: a podcast's author comes from its feed.
func TestManyCreators(t *testing.T) {
	t.Parallel()
	var authors, hosts []string
	for i := range 100_000 {
		authors = append(authors, "Ana Ruiz"+strings.Repeat("a", i%50))
		hosts = append(hosts, "Lee Vidal"+strings.Repeat("a", i%50))
	}
	creator, hint := strings.Join(authors, ", "), strings.Join(hosts, " and ")
	start := time.Now()
	if !creatorMatches(creator+", Lee Ortega", hint+", Kim Ortega") || creatorMatches(creator, "Kim Ortega") {
		t.Error("wrong match")
	}
	if d := time.Since(start); d > slow {
		t.Errorf("took %v", d)
	}
}

func cand(source, id, title string, year string) store.MatchCandidate {
	return store.MatchCandidate{Source: source, ID: id, Title: title, ReleaseDate: fuzzy.Date(year)}
}

func TestScore(t *testing.T) {
	t.Parallel()
	book := Subject{Type: "book", Titles: []string{"The Long Orbit"}, Creator: "Ana Ruiz"}
	cases := []struct {
		name string
		s    Subject
		c    store.MatchCandidate
		want float64
	}{
		{"exact title, nothing else known", Subject{Titles: []string{"Northbound"}}, cand("tmdb", "1", "Northbound", "2024"), 1},
		{"same year", Subject{Titles: []string{"Northbound"}, Year: 2024}, cand("tmdb", "1", "Northbound", "2024"), 1.1},
		{"a year off", Subject{Titles: []string{"Northbound"}, Year: 2023}, cand("tmdb", "1", "Northbound", "2024"), 1.05},
		{"two years off", Subject{Titles: []string{"Northbound"}, Year: 2022}, cand("tmdb", "1", "Northbound", "2024"), 1},
		{"years apart", Subject{Titles: []string{"Northbound"}, Year: 1990}, cand("tmdb", "1", "Northbound", "2024"), 0.85},
		{"released after it was watched", Subject{Titles: []string{"Northbound"}, FirstSeen: 2019}, cand("tmdb", "1", "Northbound", "2024"), 0.7},
		{"released the year after", Subject{Titles: []string{"Northbound"}, FirstSeen: 2023}, cand("tmdb", "1", "Northbound", "2024"), 1},
		{"other title matches", Subject{Titles: []string{"Lunas", "Paper Moons"}}, cand("tmdb", "1", "Paper Moons", ""), 1},
		{"original title matches", Subject{Titles: []string{"Lunas de Papel"}},
			store.MatchCandidate{Source: "tmdb", Title: "Paper Moons", OriginalTitle: "Lunas de papel"}, 1},
		{"author matches", book, store.MatchCandidate{Title: "The Long Orbit", Hint: "Ana Ruiz · Orbit books"}, 1.1},
		{"author by surname", book, store.MatchCandidate{Title: "The Long Orbit", Hint: "A. Ruiz"}, 1.1},
		{"another author", book, store.MatchCandidate{Title: "The Long Orbit", Hint: "Sam Park"}, 0.9},
		{"several creators", Subject{Type: "comic", Titles: []string{"Iron Garden"}, Creator: "Kim and Lee Ortega"},
			store.MatchCandidate{Title: "Iron Garden", Hint: "Lee Ortega"}, 1.1},
		{"year known, release date not", Subject{Titles: []string{"Northbound"}, Year: 2024}, cand("tmdb", "1", "Northbound", ""), 1},
		{"a creator but no hint", book, store.MatchCandidate{Title: "The Long Orbit"}, 1},
		{"a hint but no creator", Subject{Type: "book", Titles: []string{"The Long Orbit"}},
			store.MatchCandidate{Title: "The Long Orbit", Hint: "Ana Ruiz"}, 1},
		{"games ignore creator", Subject{Type: "game", Titles: []string{"Tidebreaker"}, Creator: "Some Studio"},
			store.MatchCandidate{Title: "Tidebreaker", Hint: "PC, Switch"}, 1},
	}
	for _, c := range cases {
		if got := Score(c.s, c.c); got != c.want {
			t.Errorf("%s: score %.2f, want %.2f", c.name, got, c.want)
		}
	}
}

func TestDecisive(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		cands []store.MatchCandidate
		want  bool
	}{
		{"none", nil, false},
		{"one good", []store.MatchCandidate{{Source: "tmdb", Score: 1}}, true},
		{"just good enough", []store.MatchCandidate{{Source: "tmdb", Score: AutoAccept}}, true},
		{"one weak", []store.MatchCandidate{{Source: "tmdb", Score: 0.85}}, false},
		{"clearly ahead", []store.MatchCandidate{{Source: "tmdb", Score: 1.1}, {Source: "tmdb", Score: 1}}, true},
		{"a remake with the same title", []store.MatchCandidate{{Source: "tmdb", Score: 1}, {Source: "tmdb", Score: 1}}, false},
		{"close behind", []store.MatchCandidate{{Source: "tmdb", Score: 1}, {Source: "tmdb", Score: 0.95}}, false},
		{"the same book elsewhere", []store.MatchCandidate{{Source: "hardcover", Score: 1}, {Source: "openlibrary", Score: 1}}, true},
		{"rival further down", []store.MatchCandidate{{Source: "anilist", Score: 1}, {Source: "comicvine", Score: 1}, {Source: "anilist", Score: 0.98}}, false},
	}
	for _, c := range cases {
		if got := Decisive(c.cands); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestSubjectOf(t *testing.T) {
	t.Parallel()
	mt := store.Match{Type: "movie", Title: "Northbound", Release: fuzzy.Date("2024-03"), FirstSeen: 2025,
		Hints: store.ImportHints{AltTitles: []string{"Rumbo Norte"}, Creator: "Ana Ruiz"}}
	got := SubjectOf(mt)
	if got.Year != 2024 || got.FirstSeen != 2025 || got.Creator != "Ana Ruiz" || got.Type != "movie" ||
		!slices.Equal(got.Titles, []string{"Northbound", "Rumbo Norte"}) {
		t.Errorf("year from the release date: %+v", got)
	}
	mt.Hints.Year = 2019
	if got := SubjectOf(mt); got.Year != 2019 {
		t.Errorf("the list's year beats the release date: %+v", got)
	}
}

func TestOneToOne(t *testing.T) {
	t.Parallel()
	to := func(ids ...int64) []store.SeasonMapping {
		var out []store.SeasonMapping
		for _, id := range ids {
			out = append(out, store.SeasonMapping{AniList: id})
		}
		return out
	}
	cases := []struct {
		name    string
		seasons []store.SeasonMapping
		n       int
		want    bool
	}{
		{"each to its own", to(1, 2, 3), 3, true},
		{"fewer seasons than the chain", to(1, 2), 3, false},
		{"more seasons than the chain", to(1, 2, 3), 2, false},
		{"two to one", to(1, 1, 3), 3, false},
		{"one to none", to(1, 0, 3), 3, false},
	}
	for _, c := range cases {
		if got := oneToOne(c.seasons, c.n); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
