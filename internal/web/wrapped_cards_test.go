package web

import (
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storycard"
	"github.com/mechie/butaca/internal/wrapbg"
)

// cardsFor lays out f's cards by key, with every line of each as text.
func cardsFor(t *testing.T, f wrappedFacts, hide bool) map[string]string {
	t.Helper()
	return cardsIn(t, i18n.For(i18n.Default), f, hide)
}

// cardsIn is cardsFor in p's language.
func cardsIn(t *testing.T, p *i18n.Printer, f wrappedFacts, hide bool) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, c := range wrappedServer(t).wrappedCards(p, f, false, hide) {
		w := c.paper
		lines := []string{strings.Join(w.Head, " "), strings.TrimSpace(w.Figure + " " + w.Unit), w.Line}
		lines = append(lines, w.Notes...)
		if w.Badge != "" {
			lines = append(lines, "badge "+w.Badge)
		}
		if c.Key == "mix" {
			for _, n := range w.Types {
				lines = append(lines, "row "+n.Num+" "+n.Name)
			}
		}
		for _, who := range w.People {
			lines = append(lines, "person "+who.Name+" "+who.Times)
		}
		for _, who := range c.People {
			lines = append(lines, "photo "+who.Name+" "+who.Photo)
		}
		for _, e := range w.Ends {
			lines = append(lines, "end "+e.When+" "+e.Day+" "+e.Month+": "+e.Title)
		}
		for _, k := range w.Picks {
			lines = append(lines, fmt.Sprintf("pick %s: %s %d %s", k.Type, k.Title, k.Score, k.Tint))
		}
		for _, cv := range c.Covers {
			lines = append(lines, "cover "+cv.Label)
		}
		if g := w.Rarest; g.Kicker != "" {
			lines = append(lines, fmt.Sprintf("rarest %s, %s, %s, %d", g.Name, g.Game, g.Players, g.Level))
		}
		for _, k := range w.Peaks {
			lines = append(lines, fmt.Sprintf("peak %d %d %t", k.N, k.Rare, k.Best))
		}
		if len(w.Hand) > 0 {
			lines = append(lines, fmt.Sprintf("hand %v +%d", w.Hand, w.More))
		}
		for _, fc := range w.Facts {
			lines = append(lines, "fact "+fc.Label+": "+fc.Value)
		}
		for _, l := range c.Chart {
			lines = append(lines, "read "+l)
		}
		out[c.Key] = strings.Join(lines, "\n")
	}
	return out
}

// A year with a little of everything, each case changing one thing.
func wrappedYearFacts() wrappedFacts {
	f := wrappedFacts{statsYearData: statsYearData{Year: 2025, Total: 5, ByType: []store.TypeCount{{Type: "movie", Count: 3}, {Type: "book", Count: 2}}}}
	f.MonthCounts.Totals[0], f.MonthCounts.Totals[1] = 4, 1
	f.Busiest = 1
	f.Companions = []store.Companion{{PersonID: 1, Name: "Alex Rivera", Times: 3, ByType: []store.TypeCount{{Type: "movie", Count: 3}}}}
	f.Photos = map[int64]string{1: "alex.jpg"}
	f.scores = store.Scores{Scored: 3, Average: 7}
	return f
}

func TestWrappedCards(t *testing.T) {
	t.Parallel()
	base := cardsFor(t, wrappedYearFacts(), false)
	for _, key := range []string{"year", "mix", "months", "people", "scores", "end"} {
		if _, ok := base[key]; !ok {
			t.Errorf("no %s card: %v", key, base)
		}
	}
	for _, key := range []string{"time", "streak", "best", "bookends"} {
		if _, ok := base[key]; ok {
			t.Errorf("a %s card with nothing to say: %q", key, base[key])
		}
	}
	has := func(t *testing.T, cards map[string]string, key string, want ...string) {
		t.Helper()
		got, ok := cards[key]
		if !ok {
			t.Fatalf("no %s card", key)
		}
		lines := strings.Split(got, "\n")
		for _, w := range want {
			if !slices.Contains(lines, w) {
				t.Errorf("%s card lacks %q:\n%s", key, w, got)
			}
		}
	}
	lacks := func(t *testing.T, cards map[string]string, key string, bad ...string) {
		t.Helper()
		for _, b := range bad {
			if strings.Contains(cards[key], b) {
				t.Errorf("%s card has %q:\n%s", key, b, cards[key])
			}
		}
	}
	// The busiest month is January, with its own count, not February's.
	has(t, base, "months", "January was your month", "4 titles finished", "10 months had nothing")
	lacks(t, base, "months", "Plus ", "Same", "Tied")
	has(t, base, "mix", "Movies", "3 of your 5 titles", "row 3 movies", "row 2 books", "read 3 movies")
	has(t, base, "people", "person Alex Rivera, 3 times", "photo Alex Rivera alex.jpg", "3 movies")
	lacks(t, base, "people", "new this year")
	has(t, base, "scores", "7", "your average, over 3 scored titles")
	lacks(t, base, "scores", "9 or 10", "Kindest")
	has(t, base, "year", "Your 2025, wrapped", "5", "titles logged")
	lacks(t, base, "year", "badge")
	// The recap: what there is of the six numbers.
	has(t, base, "end", "That was 2025", "fact Titles: 5", "fact Mostly: Movies", "fact Busiest: January", "fact Most with: Alex Rivera")
	lacks(t, base, "end", "Hours watched", "Streak", "cover")

	march := func(d string) store.RecentPass {
		return store.RecentPass{Pass: store.Pass{ID: 1, EntryID: 4, Finished: fuzzy.Date(d)}, Title: "Film A", Type: "movie"}
	}
	for _, c := range []struct {
		name   string
		change func(*wrappedFacts)
		key    string
		want   []string // lines on the card; none: no card
	}{
		{"more", func(f *wrappedFacts) { f.ChangeYear, f.TotalDelta, f.DeltaAbs = 2024, 1, 1 }, "year", []string{"badge ↑ 1 more than 2024"}},
		{"fewer", func(f *wrappedFacts) { f.ChangeYear, f.TotalDelta, f.DeltaAbs = 2024, -2, 2 }, "year", []string{"badge ↓ 2 fewer than 2024"}},
		{"same", func(f *wrappedFacts) { f.ChangeYear = 2024 }, "year", []string{"badge Same as 2024"}},
		{"so far", func(f *wrappedFacts) { f.SoFar = true }, "year", []string{"titles so far this year"}},
		{"a big year", func(f *wrappedFacts) { f.Total, f.ByType[0].Count = 1234, 1232 }, "mix", []string{"1,232 of your 1,234 titles", "row 1,232 movies"}},
		{"nothing finished", func(f *wrappedFacts) { f.Total = 0 }, "year", nil},
		{"one type", func(f *wrappedFacts) { f.ByType = f.ByType[:1] }, "mix", nil},
		{"undated", func(f *wrappedFacts) { f.MonthCounts.Undated = 1 }, "months", []string{"Plus 1 title finished in 2025 with no month."}},
		{"a run", func(f *wrappedFacts) { f.MonthCounts.Totals[1], f.MonthCounts.Totals[2] = 4, 4 }, "months", []string{"The same every month from January to March"}},
		{"a run to December", func(f *wrappedFacts) {
			f.MonthCounts.Totals = [12]int{10: 2, 11: 2}
			f.Busiest = 11
		}, "months", []string{"November was your month", "The same every month from November to December"}},
		{"a quiet month", func(f *wrappedFacts) {
			f.MonthCounts.Totals = [12]int{4, 3, 3, 3, 3, 1, 3, 3, 3, 3, 3, 3}
		}, "months", []string{"June was the quiet one: 1"}},
		{"a tie apart", func(f *wrappedFacts) { f.MonthCounts.Totals[5] = 4 }, "months", []string{"January was your month", "Tied with June"}},
		{"ties apart", func(f *wrappedFacts) { f.MonthCounts.Totals[5], f.MonthCounts.Totals[7] = 4, 4 }, "months", []string{"Tied with June and August"}},
		{"a tie in December", func(f *wrappedFacts) { f.MonthCounts.Totals[11] = 4 }, "months", []string{"Tied with December"}},
		{"no month", func(f *wrappedFacts) { f.Busiest = 0 }, "months", nil},
		{"streak", func(f *wrappedFacts) {
			f.Streak = streakView{Weeks: 2, FromM: 3, FromD: 3, ToM: 3, ToD: 16}
			f.streak = store.Streak{Weeks: 2, From: day(t, "2025-03-03"), To: day(t, "2025-03-16"), Last: day(t, "2025-03-10"), Logged: make([]bool, 53)}
			f.streak.Logged[9], f.streak.Logged[10], f.streak.Logged[20] = true, true, true
		}, "streak", []string{"2 weeks", "in a row with something logged", "3 Mar to 16 Mar", "read 3 of 53 weeks had something logged"}},
		{"watched", func(f *wrappedFacts) {
			f.Watched = store.Watched{Movies: 100, Shows: 25, Episodes: 12}
			f.Pages = store.Pages{Pages: 300, Counted: 2, Books: 2}
		}, "time", []string{"2", "hours watching films and shows", "12 episodes", "300 pages read"}},
		{"an hour watched", func(f *wrappedFacts) { f.Watched = store.Watched{Movies: 89} }, "time", []string{"1", "hour watching films and shows"}},
		{"audiobooks alone", func(f *wrappedFacts) { f.Pages = store.Pages{Listened: 125, Timed: 1, Audiobooks: 2} }, "time",
			[]string{"2h", "audiobook time, from 1 of 2 audiobooks"}},
		{"pages, then the rest", func(f *wrappedFacts) {
			f.Pages = store.Pages{Pages: 12345, Counted: 3, Books: 4, Listened: 60, Timed: 1, Audiobooks: 1}
			f.Games.Plays = 1200
		}, "time", []string{"12,345", "pages read, from 3 of 4 books", "a mark for every 5", "1 hour of audiobooks", "1,200 board game plays"}},
		{"the rest, from some", func(f *wrappedFacts) {
			f.Watched = store.Watched{Movies: 60}
			f.Pages = store.Pages{Pages: 1, Counted: 1, Books: 2, Listened: 150, Timed: 1, Audiobooks: 3}
			f.Games.Plays = 1
		}, "time", []string{"1", "1 page read, from 1 of 2 books", "3 hours of audiobooks, from 1 of 3 audiobooks", "1 board game play"}},
		{"minutes watched", func(f *wrappedFacts) { f.Watched = store.Watched{Movies: 29} }, "time", nil},
		{"minutes listened", func(f *wrappedFacts) { f.Pages = store.Pages{Listened: 25, Timed: 1, Audiobooks: 1} }, "time",
			[]string{"25 min", "audiobook time"}},
		{"minutes listened, after pages", func(f *wrappedFacts) {
			f.Pages = store.Pages{Pages: 300, Counted: 2, Books: 2, Listened: 1, Timed: 1, Audiobooks: 1}
		}, "time", []string{"300", "1 minute of audiobooks"}},
		{"pages of every book", func(f *wrappedFacts) { f.Pages = store.Pages{Pages: 300, Counted: 2, Books: 2} }, "time",
			[]string{"300", "pages read"}},
		{"no one", func(f *wrappedFacts) { f.Companions = nil }, "people", nil},
		{"kinds", func(f *wrappedFacts) {
			f.Companions[0].ByType = append(f.Companions[0].ByType, store.TypeCount{Type: "book", Count: 1})
		}, "people", []string{"3 movies and 1 book"}},
		{"the next two", func(f *wrappedFacts) {
			f.Companions = append(f.Companions, store.Companion{PersonID: 2, Name: "Sam", Times: 1}, store.Companion{PersonID: 3, Name: "Jordan", Times: 1},
				store.Companion{PersonID: 4, Name: "Riley", Times: 1})
		}, "people", []string{"person Sam 1 time", "person Jordan 1 time"}},
		{"new people", func(f *wrappedFacts) { f.NewPeople = []store.PersonRef{{ID: 1}} }, "people", []string{"1 person new this year"}},
		{"too few scores", func(f *wrappedFacts) { f.scores.Scored = 2 }, "scores", nil},
		{"9s and 10s", func(f *wrappedFacts) { f.scores.Spread[8], f.scores.Spread[9] = 2, 1 }, "scores", []string{"3 got a 9 or a 10"}},
		{"types apart", func(f *wrappedFacts) {
			f.TypeScores = []typeScore{{TypeAverage: store.TypeAverage{Type: "movie", Average: 8}}, {TypeAverage: store.TypeAverage{Type: "book", Average: 6.5}}}
		}, "scores", []string{"Kindest to movies (8), toughest on books (6.5)"}},
		{"best", func(f *wrappedFacts) {
			f.HasTop = true
			f.Top = []topItems{{Type: "movie"}, {Type: "show", Rows: []store.Row{{EntryID: 5, Title: "Show A", Type: "show"}}}}
		}, "best", []string{"Your top pick", "pick Show: Show A 0 #d95926", "cover Show: Show A"}},
		{"the recap's covers", func(f *wrappedFacts) {
			f.HasTop = true
			f.Top = []topItems{{Type: "show", Rows: []store.Row{{EntryID: 5, Title: "Show A", Type: "show"}}}}
		}, "end", []string{"cover Show: Show A"}},
		{"the recap's numbers", func(f *wrappedFacts) {
			f.Watched = store.Watched{Movies: 600}
			f.Streak = streakView{Weeks: 3}
		}, "end", []string{"fact Hours watched: 10", "fact Streak: 3 weeks"}},
		{"one bookend", func(f *wrappedFacts) {
			f.Bookends.First = march("2025-03-06")
			f.Bookends.Last = f.Bookends.First
		}, "bookends", []string{"end First 6 March: Film A", "cover Film A"}},
		{"two bookends", func(f *wrappedFacts) {
			f.Bookends.First = march("2025-03-06")
			f.Bookends.Last = store.RecentPass{Pass: store.Pass{ID: 2, EntryID: 5, Finished: "2025-12-21"}, Title: "Film B", Type: "movie"}
		}, "bookends", []string{"end First 6 March: Film A", "end Last 21 December: Film B"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := wrappedYearFacts()
			c.change(&f)
			cards := cardsFor(t, f, false)
			if c.want == nil {
				if got, ok := cards[c.key]; ok {
					t.Errorf("a %s card: %q", c.key, got)
				}
				return
			}
			has(t, cards, c.key, c.want...)
		})
	}

	// Types scored alike name neither; one bookend is only the first.
	f := wrappedYearFacts()
	f.TypeScores = []typeScore{{TypeAverage: store.TypeAverage{Type: "movie", Average: 7}}, {TypeAverage: store.TypeAverage{Type: "book", Average: 7}}}
	f.Bookends.First = march("2025-03-06")
	f.Bookends.Last = f.Bookends.First
	cards := cardsFor(t, f, false)
	lacks(t, cards, "scores", "Kindest")
	lacks(t, cards, "bookends", "Last")
	// One type scored names none.
	f.TypeScores = f.TypeScores[:1]
	f.TypeScores[0].Average = 9
	lacks(t, cardsFor(t, f, false), "scores", "Kindest")

	// Hidden, people are their initials, without photos.
	hidden := cardsFor(t, wrappedYearFacts(), true)
	has(t, hidden, "people", "person A. R. 3 times", "photo A. R. ")
	has(t, hidden, "end", "fact Most with: A. R.")
}

// What each card holds at its limits: how many covers, which details
// and facts are left out, and what the share image gets.
func TestWrappedCardLimits(t *testing.T) {
	t.Parallel()
	s := wrappedServer(t)
	p := i18n.For(i18n.Default)
	card := func(f wrappedFacts, key string) (wrappedCard, bool) {
		for _, c := range s.wrappedCards(p, f, true, false) {
			if c.Key == key {
				return c, true
			}
		}
		return wrappedCard{}, false
	}
	// Watched time alone: no line of other amounts.
	f := wrappedYearFacts()
	f.Watched = store.Watched{Movies: 120}
	if c, _ := card(f, "time"); len(c.paper.Notes) != 0 || c.paper.Count != 2 {
		t.Errorf("watched alone: %+v", c.paper)
	}
	// December can be the busiest month.
	f = wrappedYearFacts()
	f.MonthCounts.Totals[11], f.Busiest = 9, 12
	if c, ok := card(f, "months"); !ok || c.paper.Figure != "9" || c.paper.Head[0] != "December was" {
		t.Errorf("December: %+v", c.paper)
	}
	// Seven kinds with a best title: six on Best of, five on the recap.
	f = wrappedYearFacts()
	f.HasTop = true
	for i, typ := range []string{"movie", "show", "book", "game", "podcast", "comic", "board_game"} {
		f.Top = append(f.Top, topItems{Type: typ, Rows: []store.Row{{EntryID: int64(i + 1), Title: typ, Type: typ}}})
	}
	if c, _ := card(f, "best"); len(c.Covers) != 6 || len(c.paper.Picks) != 6 {
		t.Errorf("best: %d covers, %d picks", len(c.Covers), len(c.paper.Picks))
	}
	if c, _ := card(f, "end"); len(c.Covers) != 5 || c.paper.Covers != 5 {
		t.Errorf("recap covers %+v", c.Covers)
	}
	// Nothing finished and no types: the recap has neither number.
	f = wrappedYearFacts()
	f.Total, f.ByType, f.Busiest, f.Companions = 0, nil, 0, nil
	if c, _ := card(f, "end"); len(c.paper.Facts) != 0 {
		t.Errorf("an empty recap's facts %v", c.paper.Facts)
	}

	// The months' tiles and their counts, and where the streak's weeks
	// are, for the drawing.
	f = wrappedYearFacts()
	f.Months = []monthColumn{
		{Month: 0, Segments: []monthSegment{{Type: "book", Count: 1}}},
		{Month: 1, Total: 2, Segments: []monthSegment{{Type: "movie", Count: 2}}},
		{Month: 12, Total: 4, Segments: []monthSegment{{Type: "book", Count: 1}, {Type: "movie", Count: 3}}},
		{Month: 13, Segments: []monthSegment{{Type: "book", Count: 1}}},
	}
	months, _ := card(f, "months")
	if m := months.paper.Months; len(m[0]) != 1 || m[0][0].N != 2 || len(m[11]) != 2 || m[11][1].Type != "movie" || m[11][1].N != 3 || !slices.Equal(months.Chart, []string{"January: 2", "December: 4"}) {
		t.Errorf("months %+v, %q", m, months.Chart)
	}
	logged := make([]bool, 53)
	logged[2], logged[3], logged[9] = true, true, true
	f.streak = store.Streak{Weeks: 2, From: day(t, "2025-01-13"), Last: day(t, "2025-01-20"), Logged: logged}
	f.Streak = streakView{Weeks: 2, FromM: 1, FromD: 13, ToM: 1, ToD: 26}
	if c, _ := card(f, "streak"); !slices.Equal(c.paper.Logged, logged) || c.paper.From != 2 || c.paper.Len != 2 {
		t.Errorf("streak %+v", c.paper)
	}
	f.Streak.Going = true
	if c, _ := card(f, "streak"); len(c.paper.Notes) != 1 || !strings.Contains(c.paper.Notes[0], "13 Jan") || strings.Contains(c.paper.Notes[0], "26") {
		t.Errorf("a streak still going: %q", c.paper.Notes)
	}
}

// In Catalan, counts come first and dates take their articles.
func TestWrappedCardsCatalan(t *testing.T) {
	t.Parallel()
	f := wrappedYearFacts()
	f.Bookends.First = store.RecentPass{Pass: store.Pass{ID: 1, EntryID: 4, Finished: "2025-03-01"}, Title: "Film A", Type: "movie"}
	f.Bookends.Last = store.RecentPass{Pass: store.Pass{ID: 2, EntryID: 5, Finished: "2025-08-11"}, Title: "Film B", Type: "movie"}
	f.MonthCounts.Totals[1] = 4
	cards := cardsIn(t, i18n.For("ca"), f, false)
	for key, want := range map[string]string{
		"mix":      "3 dels teus 5 títols",
		"bookends": "end Últim 11 d'agost: Film B",
		"months":   "El gener va ser el teu mes", // Catalan; typos:ignore-line
		"year":     "títols apuntats",
	} {
		if !slices.Contains(strings.Split(cards[key], "\n"), want) {
			t.Errorf("%s: want %q in\n%s", key, want, cards[key])
		}
	}
}

// A year's weeks start at 1 January's, and months in the weeks their
// first days are in.
func TestWrappedWeeks(t *testing.T) {
	t.Parallel()
	logged := make([]bool, 53)
	logged[0], logged[1], logged[5] = true, true, true
	st := store.Streak{Weeks: 2, From: day(t, "2025-01-01"), Last: day(t, "2025-01-06"), Logged: logged}
	w := newWrappedWeeks(st, 2025)
	if w.count != 3 || w.from != 0 || w.to != 1 || !slices.Equal(w.starts, []int{0, 4, 8, 13, 17, 21, 26, 30, 35, 39, 43, 48}) {
		t.Errorf("weeks %+v", w)
	}
	st.From, st.Last = day(t, "2025-12-22"), day(t, "2025-12-29")
	if w := newWrappedWeeks(st, 2025); w.from != 51 || w.to != 52 {
		t.Errorf("at the end %d to %d", w.from, w.to)
	}
	// February starts in the fifth week: four weeks have only January.
	st.Logged = make([]bool, 4)
	if w := newWrappedWeeks(st, 2025); len(w.starts) != 1 {
		t.Errorf("four weeks' months %v", w.starts)
	}
	for d, want := range map[string]string{"2025-01-01": "2024-12-30", "2025-01-05": "2024-12-30", "2025-01-06": "2025-01-06"} {
		if got := weekOf(day(t, d)); !got.Equal(day(t, want)) {
			t.Errorf("weekOf(%s) = %s", d, got.Format(time.DateOnly))
		}
	}
	// This year's weeks stop at today's.
	st = store.Streak{Logged: make([]bool, 53)}
	if got := weeksSoFar(st, 2025, day(t, "2025-01-08")); len(got.Logged) != 2 {
		t.Errorf("so far: %d weeks", len(got.Logged))
	}
	if got := weeksSoFar(st, 2025, day(t, "2026-01-08")); len(got.Logged) != 53 {
		t.Errorf("a year past: %d weeks", len(got.Logged))
	}
	// Unless the longest run is dated later: its weeks stay.
	run := store.Streak{Weeks: 2, Last: day(t, "2025-02-04"), Logged: make([]bool, 53)}
	if got := weeksSoFar(run, 2025, day(t, "2025-01-08")); len(got.Logged) != 6 {
		t.Errorf("a run ahead: %d weeks", len(got.Logged))
	}
	if got := weeksSoFar(run, 2025, day(t, "2025-03-08")); len(got.Logged) != 10 {
		t.Errorf("a run behind: %d weeks", len(got.Logged))
	}
	run.Weeks = 0
	if got := weeksSoFar(run, 2025, day(t, "2025-01-08")); len(got.Logged) != 2 {
		t.Errorf("no run: %d weeks", len(got.Logged))
	}
}

func day(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A year without a 9 or a 10 says nothing about them.
func TestWrappedNoTopScores(t *testing.T) {
	t.Parallel()
	if got := cardsFor(t, wrappedYearFacts(), false)["scores"]; strings.Contains(got, "got a 9") {
		t.Errorf("scores = %q, with no 9s or 10s", got)
	}
}

// Two finishes on one day are both there.
func TestWrappedBookendsOneDay(t *testing.T) {
	t.Parallel()
	f := wrappedYearFacts()
	f.Bookends.First = store.RecentPass{Pass: store.Pass{ID: 1, EntryID: 4, Finished: "2025-03-06"}, Title: "Film A", Type: "movie"}
	f.Bookends.Last = store.RecentPass{Pass: store.Pass{ID: 2, EntryID: 5, Finished: "2025-03-06"}, Title: "Film B", Type: "movie"}
	want := "end First 6 March: Film A\nend Last 6 March: Film B\ncover Film A\ncover Film B"
	if got := strings.TrimSpace(cardsFor(t, f, false)["bookends"]); got != want {
		t.Errorf("bookends = %q, want %q", got, want)
	}
}

// A picture writes what its font can draw: a name it can't is "?", and a
// title its type. The page writes them as they are.
func TestWrappedUndrawable(t *testing.T) {
	t.Parallel()
	f := wrappedYearFacts()
	f.Companions[0].Name = "山田 太郎"
	f.Bookends.First = store.RecentPass{Pass: store.Pass{ID: 1, EntryID: 4, Finished: "2025-03-06"}, Title: "山の音", Type: "movie"}
	f.Bookends.Last = f.Bookends.First
	f.Top = []topItems{{Type: "book", Rows: []store.Row{{EntryID: 5, Title: "山", Type: "book"}}}}
	s := wrappedServer(t)
	for _, picture := range []bool{false, true} {
		var got []string
		for _, c := range s.wrappedCards(i18n.For(i18n.Default), f, picture, false) {
			switch c.Key {
			case "people":
				got = append(got, c.paper.People[0].Name)
			case "bookends":
				got = append(got, c.paper.Ends[0].Title)
			case "best":
				got = append(got, c.paper.Picks[0].Title)
			case "end":
				got = append(got, c.paper.Facts[len(c.paper.Facts)-1].Value)
			}
			if picture {
				sc, _ := s.storyCard(c)
				for _, x := range sc.Texts {
					if !storycard.Drawable(x.S) {
						t.Errorf("%s: the picture writes %q", c.Key, x.S)
					}
				}
			}
		}
		want := []string{"山田 太郎,", "山の音", "山", "山田 太郎"}
		if picture {
			want = []string{"?,", "Movie", "Book", "?"}
		}
		if !slices.Equal(got, want) {
			t.Errorf("picture %t: %q, want %q", picture, got, want)
		}
	}
}

// With names hidden, no card names anyone, on the page or in its
// picture: not the top three, not their photos, not anyone new.
func TestWrappedHidesNames(t *testing.T) {
	t.Parallel()
	f := wrappedYearFacts()
	f.Companions = []store.Companion{
		{PersonID: 1, Name: "Alex Rivera", Times: 3, ByType: []store.TypeCount{{Type: "movie", Count: 2}, {Type: "book", Count: 1}}},
		{PersonID: 2, Name: "Sam Okafor", Times: 2},
		{PersonID: 3, Name: "Jordan Lee", Times: 1},
		{PersonID: 4, Name: "Riley Park", Times: 1},
	}
	f.NewPeople = []store.PersonRef{{ID: 4, Name: "Riley Park"}}
	f.Photos = map[int64]string{1: "alex.jpg", 2: "sam.jpg", 3: "jordan.jpg", 4: "riley.jpg"}
	f.Top = []topItems{{Type: "movie", Rows: []store.Row{{EntryID: 9, Title: "Film A", Type: "movie", Score: 9}}}}
	f.HasTop = true
	f.Bookends.First = store.RecentPass{Pass: store.Pass{ID: 1, EntryID: 9}, Title: "Film A", Type: "movie"}
	s := wrappedServer(t)
	names := regexp.MustCompile(`\b(Alex|Rivera|Sam|Okafor|Jordan|Lee|Riley|Park)\b|\.jpg`)
	for _, hide := range []bool{false, true} {
		var text []string
		for _, c := range s.wrappedCards(i18n.For(i18n.Default), f, true, hide) {
			text = append(text, c.Title, string(c.SVG()), fmt.Sprintf("%+v", c.paper))
			text = append(text, c.Chart...)
			for _, cv := range c.Covers {
				text = append(text, cv.Title, cv.Label, cv.CoverPath)
			}
			for _, who := range c.People {
				text = append(text, who.Name, who.Photo)
			}
			sc, _ := s.storyCard(c)
			for _, x := range sc.Texts {
				text = append(text, x.S)
			}
			for _, x := range sc.Pics {
				text = append(text, x.Initial)
			}
		}
		found := names.FindAllString(strings.Join(text, "\n"), -1)
		if hide && len(found) > 0 {
			t.Errorf("names hidden, the cards still say %q", found)
		}
		if !hide && len(found) == 0 {
			t.Error("names shown, the cards name no one: the test reads nothing")
		}
	}
}

// A share image's covers come from the cover store, and anything
// missing or unreadable there is no cover.
func TestCoverImage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cover, junk := strings.Repeat("a", 26)+".jpg", strings.Repeat("b", 26)+".jpg"
	f, err := os.Create(filepath.Join(dir, cover))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 6))
	img.Set(0, 0, color.White)
	if err := jpeg.Encode(f, img, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, junk), []byte("not a picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{Config: Config{Covers: covers.New(dir, "", slog.New(slog.DiscardHandler))}}
	if got := s.coverImage(cover); got == nil || got.Bounds().Dx() != 4 {
		t.Errorf("cover: %v", got)
	}
	for _, name := range []string{"", "../secret.jpg", junk, strings.Repeat("c", 26) + ".jpg"} {
		if got := s.coverImage(name); got != nil {
			t.Errorf("%q: %v", name, got.Bounds())
		}
	}
	if got := (&server{}).coverImage(cover); got != nil {
		t.Errorf("no cover store: %v", got.Bounds())
	}

	for file, want := range map[string]bool{cover: true, "": true, junk: false} {
		for _, round := range []bool{true, false} {
			c := wrappedCard{
				Covers: []wrappedCover{{Type: "movie", CoverPath: file}},
				People: []wrappedPerson{{ID: 1, Name: "Alex", Photo: file}},
				drawn:  drawing(wrapbg.Drawing{Pics: []wrapbg.Box{{W: 10, H: 10, Round: round}}}),
			}
			if sc, whole := s.storyCard(c); whole != want || (sc.Pics[0].Image != nil) != (file == cover) {
				t.Errorf("%q, round %v: whole = %v, want %v", file, round, whole, want)
			}
		}
	}
}

func TestWrappedAchievements(t *testing.T) {
	t.Parallel()
	f := wrappedYearFacts()
	for _, k := range []string{"achievements", "perfect"} {
		if _, ok := cardsFor(t, f, false)[k]; ok {
			t.Errorf("a year with none has the %s card", k)
		}
	}
	f.Unlocked = 1204
	f.Unlocks = []store.GameUnlocks{{EntryID: 4, Title: "Saltglass", N: 1200, Rare: 3, Rarest: 1}, {EntryID: 5, Title: "Moth & Ember", N: 4}}
	rare := func(name, game string, rarity float64) []achievementRow {
		return []achievementRow{{EntryID: 4, Game: game, Achievement: store.Achievement{Cover: "i.jpg", SteamAchievement: store.SteamAchievement{Name: name, Rarity: rarity}}}, {EntryID: 5}}
	}
	peaks := "peak 1200 4 true\npeak 4 0 false\nread Saltglass: 1,200\nread Moth & Ember: 4"
	for level, rarity := range []float64{10, 9.9, 0.8} {
		f.Rarest = rare("Look, No Hands", "Saltglass", rarity)
		want := fmt.Sprintf("\n1,204\nachievements unlocked\nacross 2 games\ncover Look, No Hands\nrarest Look, No Hands, Saltglass, %.1f%% of players, %d\n%s", rarity, level, peaks)
		if got := cardsFor(t, f, false)["achievements"]; got != want {
			t.Errorf("at %v%%:\n%s\nwant\n%s", rarity, got, want)
		}
	}
	f.Rarest = nil
	if got := cardsFor(t, f, false)["achievements"]; strings.Contains(got, "rarest") || strings.Contains(got, "true") {
		t.Errorf("with none known to be rare:\n%s", got)
	}

	// What the font can't draw is left to the game, or to "Game".
	f.Rarest = rare("手放し", "塩", 5)
	for picture, want := range map[bool]wrapbg.Rarest{false: {Name: "手放し", Game: "塩"}, true: {Game: "Game"}} {
		for _, c := range wrappedServer(t).wrappedCards(i18n.For("en"), f, picture, false) {
			if r := c.paper.Rarest; c.Key == "achievements" && (r.Name != want.Name || r.Game != want.Game) {
				t.Errorf("picture %t: %q in %q", picture, r.Name, r.Game)
			}
		}
	}
}

func TestWrappedPerfect(t *testing.T) {
	t.Parallel()
	f := wrappedYearFacts()
	f.Perfect = []store.PerfectGame{{EntryID: 4, Title: "By hand"}}
	card := func() string { return cardsFor(t, f, false)["perfect"] }
	if got, want := card(), "1 game at 100%\n\n\ncover By hand\nhand [0] +0"; got != want {
		t.Errorf("one not counted:\n%s\nwant\n%s", got, want)
	}
	f.Perfect[0].Achievements = 1
	if got, want := card(), "1 game at 100%\n\n1 achievement\ncover By hand: 1 achievement\nhand [1] +0"; got != want {
		t.Errorf("one:\n%s\nwant\n%s", got, want)
	}
	for i := range 36 {
		f.Perfect = append(f.Perfect, store.PerfectGame{EntryID: int64(i + 5), Title: "G", Achievements: 100 + i})
		if i == 0 && !strings.Contains(card(), "\n101 achievements between them\n") {
			t.Errorf("two:\n%s", card())
		}
		if got := card(); i == 34 && (!strings.Contains(got, "hand [1 100 ") || !strings.HasSuffix(got, " 134] +0")) {
			t.Errorf("36:\n%s", got)
		}
	}
	if got := card(); !strings.HasPrefix(got, "37 games at 100%\n\n4,231 achievements between them\ncover G: 101") || !strings.Contains(got, "hand [101 102 ") || !strings.HasSuffix(got, " 135] +2") {
		t.Errorf("37:\n%s", got)
	}
}

// The achievements come after the people and before the first and last,
// on sky, and the 100% club on yellow whether or not they're there.
func TestWrappedAchievementsPlace(t *testing.T) {
	t.Parallel()
	for _, unlocked := range []int{0, 9} {
		f := madeYears()["busy"]
		if f.Unlocked = unlocked; unlocked == 0 {
			f.Unlocks, f.Rarest = nil, nil
		}
		for user := range int64(5) {
			f.User = user
			var keys []string
			last := ""
			for _, c := range wrappedServer(t).wrappedCards(i18n.For("en"), f, false, false) {
				keys = append(keys, c.Key)
				g := c.Ground()
				if c.Key == "achievements" && g != "sky" || c.Key == "perfect" && g != "yellow" || g == last {
					t.Errorf("user %d: %s on %s after %s", user, c.Key, g, last)
				}
				last = g
			}
			want := "people achievements perfect played album comeback bookends"
			if unlocked == 0 {
				want = "people perfect played album comeback bookends"
			}
			if got := strings.Join(keys, " "); !strings.Contains(got, want) {
				t.Errorf("in order: %s", got)
			}
		}
	}
}
