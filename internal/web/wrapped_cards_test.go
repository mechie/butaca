package web

import (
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
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/store"
)

// cardsFor lays out f's cards by key, with every line of each as text.
func cardsFor(t *testing.T, f wrappedFacts, hide bool) map[string]string {
	t.Helper()
	return cardsIn(t, i18n.For(i18n.Default), f, hide)
}

// cardsIn is cardsFor in p's language.
func cardsIn(t *testing.T, p *i18n.Printer, f wrappedFacts, hide bool) map[string]string {
	t.Helper()
	ids, err := pid.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := &server{Config: Config{IDs: ids}}
	out := map[string]string{}
	for _, c := range s.wrappedCards(p, f, hide) {
		lines := []string{c.Figure, c.Line}
		if c.Badge != "" {
			lines = append(lines, "badge "+c.Badge)
		}
		for _, d := range c.Details {
			lines = append(lines, d.Text)
		}
		for _, ch := range c.Chips {
			lines = append(lines, "chip "+ch.Label)
		}
		if c.Strip != nil {
			lines = append(lines, "strip "+c.Strip.Label)
		}
		for _, cv := range c.Covers {
			lines = append(lines, "cover "+cv.Kicker+"|"+cv.Caption)
		}
		for _, fc := range c.Facts {
			lines = append(lines, "fact "+fc.Label+": "+fc.Value)
		}
		for _, who := range c.People {
			lines = append(lines, "person "+who.Name+" "+who.Photo+" "+who.Note)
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
	has(t, base, "months", "January", "your busiest month, with 4 titles finished")
	lacks(t, base, "months", "Plus ", "run")
	has(t, base, "mix", "Movies", "3 of your 5 titles, then 2 books", "chip 3 movies", "chip 2 books")
	// One kind of thing shared, no one new: no lines for either.
	has(t, base, "people", "Alex Rivera", "3 times together", "person Alex Rivera alex.jpg 3 times")
	lacks(t, base, "people", "3 movies", "new this year")
	has(t, base, "scores", "7", "your average, over 3 scored titles")
	lacks(t, base, "scores", "9 or 10", "Kindest")
	has(t, base, "year", "5", "titles logged")
	lacks(t, base, "year", "badge")
	// The recap: what there is of the six numbers.
	has(t, base, "end", "Thanks for logging it all.", "fact Titles: 5", "fact Mostly: Movies", "fact Busiest: January", "fact Most with: Alex Rivera")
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
		{"a big year", func(f *wrappedFacts) { f.Total, f.ByType[0].Count = 1234, 1232 }, "mix", []string{"1,232 of your 1,234 titles, then 2 books", "chip 1,232 movies"}},
		{"nothing finished", func(f *wrappedFacts) { f.Total = 0 }, "year", nil},
		{"one type", func(f *wrappedFacts) { f.ByType = f.ByType[:1] }, "mix", nil},
		{"undated", func(f *wrappedFacts) { f.MonthCounts.Undated = 1 }, "months", []string{"Plus 1 title finished in 2025 with no month."}},
		{"a busy run", func(f *wrappedFacts) { f.MonthCounts.Totals[1], f.MonthCounts.Totals[2] = 4, 4 }, "months",
			[]string{"January", "opened your busiest run: 4 titles a month through March"}},
		{"a run to December", func(f *wrappedFacts) {
			f.MonthCounts.Totals = [12]int{10: 2, 11: 2}
			f.Busiest = 11
		}, "months", []string{"November", "opened your busiest run: 2 titles a month through December"}},
		{"a tie apart", func(f *wrappedFacts) { f.MonthCounts.Totals[5] = 4 }, "months", []string{"January", "Tied with June"}},
		{"ties apart", func(f *wrappedFacts) { f.MonthCounts.Totals[5], f.MonthCounts.Totals[7] = 4, 4 }, "months", []string{"Tied with June and August"}},
		{"a tie in December", func(f *wrappedFacts) { f.MonthCounts.Totals[11] = 4 }, "months", []string{"Tied with December"}},
		{"no month", func(f *wrappedFacts) { f.Busiest = 0 }, "months", nil},
		{"streak", func(f *wrappedFacts) {
			f.Streak = streakView{Weeks: 2, FromM: 3, FromD: 3, ToM: 3, ToD: 16}
			f.streak = store.Streak{Weeks: 2, From: day(t, "2025-03-03"), To: day(t, "2025-03-16"), Last: day(t, "2025-03-10"), Logged: make([]bool, 53)}
			f.streak.Logged[9], f.streak.Logged[10], f.streak.Logged[20] = true, true, true
		}, "streak", []string{"2 weeks", "in a row with something logged", "3 of 53 weeks had something logged", "strip 3 Mar to 16 Mar"}},
		{"watched", func(f *wrappedFacts) {
			f.Watched = store.Watched{Movies: 100, Shows: 25, Episodes: 12}
			f.Pages = store.Pages{Pages: 300, Counted: 2, Books: 2}
		}, "time", []string{"2 hours", "watching films and shows", "12 episodes · 300 pages read"}},
		{"an hour watched", func(f *wrappedFacts) { f.Watched = store.Watched{Movies: 89} }, "time", []string{"1 hour", "watching films and shows"}},
		{"audiobooks alone", func(f *wrappedFacts) { f.Pages = store.Pages{Listened: 125, Timed: 1, Audiobooks: 2} }, "time",
			[]string{"2h", "Audiobook time, from 1 of 2 audiobooks"}},
		{"pages, then the rest", func(f *wrappedFacts) {
			f.Pages = store.Pages{Pages: 12345, Counted: 3, Books: 4, Listened: 60, Timed: 1, Audiobooks: 1}
			f.Games.Plays = 1200
		}, "time", []string{"12,345", "Pages read, from 3 of 4 books", "1 hour of audiobooks · 1,200 board game plays"}},
		{"the rest, from some", func(f *wrappedFacts) {
			f.Watched = store.Watched{Movies: 60}
			f.Pages = store.Pages{Pages: 1, Counted: 1, Books: 2, Listened: 150, Timed: 1, Audiobooks: 3}
			f.Games.Plays = 1
		}, "time", []string{"1 hour", "1 page read, from 1 of 2 books · 3 hours of audiobooks, from 1 of 3 audiobooks · 1 board game play"}},
		{"minutes watched", func(f *wrappedFacts) { f.Watched = store.Watched{Movies: 29} }, "time", nil},
		{"minutes listened", func(f *wrappedFacts) { f.Pages = store.Pages{Listened: 25, Timed: 1, Audiobooks: 1} }, "time",
			[]string{"25 min", "Audiobook time"}},
		{"minutes listened, after pages", func(f *wrappedFacts) {
			f.Pages = store.Pages{Pages: 300, Counted: 2, Books: 2, Listened: 1, Timed: 1, Audiobooks: 1}
		}, "time", []string{"300", "1 minute of audiobooks"}},
		{"pages of every book", func(f *wrappedFacts) { f.Pages = store.Pages{Pages: 300, Counted: 2, Books: 2} }, "time",
			[]string{"300", "Pages read"}},
		{"no one", func(f *wrappedFacts) { f.Companions = nil }, "people", nil},
		{"kinds", func(f *wrappedFacts) {
			f.Companions[0].ByType = append(f.Companions[0].ByType, store.TypeCount{Type: "book", Count: 1})
		}, "people", []string{"3 times together, 3 movies and 1 book"}},
		{"the next two", func(f *wrappedFacts) {
			f.Companions = append(f.Companions, store.Companion{PersonID: 2, Name: "Sam", Times: 1}, store.Companion{PersonID: 3, Name: "Jordan", Times: 1},
				store.Companion{PersonID: 4, Name: "Riley", Times: 1})
		}, "people", []string{"person Sam  1 time", "person Jordan  1 time"}},
		{"new people", func(f *wrappedFacts) { f.NewPeople = []store.PersonRef{{ID: 1}} }, "people", []string{"1 person new this year"}},
		{"too few scores", func(f *wrappedFacts) { f.scores.Scored = 2 }, "scores", nil},
		{"9s and 10s", func(f *wrappedFacts) { f.scores.Spread[8], f.scores.Spread[9] = 2, 1 }, "scores", []string{"3 got a 9 or a 10"}},
		{"types apart", func(f *wrappedFacts) {
			f.TypeScores = []typeScore{{TypeAverage: store.TypeAverage{Type: "movie", Average: 8}}, {TypeAverage: store.TypeAverage{Type: "book", Average: 6.5}}}
		}, "scores", []string{"Kindest to movies (8), toughest on books (6.5)"}},
		{"best", func(f *wrappedFacts) {
			f.HasTop = true
			f.Top = []topItems{{Type: "movie"}, {Type: "show", Rows: []store.Row{{EntryID: 5, Title: "Show A", Type: "show"}}}}
		}, "best", []string{"Your top title of each kind", "cover Show|Show A"}},
		{"the recap's covers", func(f *wrappedFacts) {
			f.HasTop = true
			f.Top = []topItems{{Type: "show", Rows: []store.Row{{EntryID: 5, Title: "Show A", Type: "show"}}}}
		}, "end", []string{"cover |"}},
		{"the recap's numbers", func(f *wrappedFacts) {
			f.Watched = store.Watched{Movies: 600}
			f.Streak = streakView{Weeks: 3}
		}, "end", []string{"fact Hours watched: 10", "fact Streak: 3 weeks"}},
		{"one bookend", func(f *wrappedFacts) {
			f.Bookends.First = march("2025-03-06")
			f.Bookends.Last = f.Bookends.First
		}, "bookends", []string{"cover First · 6 Mar|Film A"}},
		{"two bookends", func(f *wrappedFacts) {
			f.Bookends.First = march("2025-03-06")
			f.Bookends.Last = store.RecentPass{Pass: store.Pass{ID: 2, EntryID: 5, Finished: "2025-12-21"}, Title: "Film B", Type: "movie"}
		}, "bookends", []string{"From 6 March to 21 December", "cover First · 6 Mar|Film A", "cover Latest · 21 Dec|Film B"}},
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
	lacks(t, cards, "bookends", "Latest", "From ")
	// One type scored names none.
	f.TypeScores = f.TypeScores[:1]
	f.TypeScores[0].Average = 9
	lacks(t, cardsFor(t, f, false), "scores", "Kindest")

	// Hidden, people are their initials, without photos, and the figure
	// is how often.
	hidden := cardsFor(t, wrappedYearFacts(), true)
	has(t, hidden, "people", "3 times", "with A. R., who you shared the most with", "person A. R.  3 times")
	f = wrappedYearFacts()
	f.Companions[0].ByType = append(f.Companions[0].ByType, store.TypeCount{Type: "book", Count: 1})
	lacks(t, cardsFor(t, f, true), "people", "together", "1 book")
	has(t, hidden, "end", "fact Most with: A. R.")
}

// What each card holds at its limits: how many covers, which details
// and facts are left out, and what the share image gets.
func TestWrappedCardLimits(t *testing.T) {
	t.Parallel()
	ids, err := pid.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := &server{Config: Config{IDs: ids}}
	p := i18n.For(i18n.Default)
	card := func(f wrappedFacts, key string) (wrappedCard, bool) {
		for _, c := range s.wrappedCards(p, f, false) {
			if c.Key == key {
				return c, true
			}
		}
		return wrappedCard{}, false
	}
	facts := func(c wrappedCard) (labels []string) {
		for _, f := range c.Facts {
			labels = append(labels, f.Label)
		}
		return labels
	}

	// Watched time alone: no line of other amounts.
	f := wrappedYearFacts()
	f.Watched = store.Watched{Movies: 120}
	if c, _ := card(f, "time"); len(c.Details) != 0 {
		t.Errorf("watched alone: details %+v", c.Details)
	}
	// December can be the busiest month.
	f = wrappedYearFacts()
	f.MonthCounts.Totals[11], f.Busiest = 9, 12
	if c, ok := card(f, "months"); !ok || c.Figure != "December" {
		t.Errorf("December: %+v", c)
	}
	// Seven kinds with a best title: six on Best of, five on the recap.
	f = wrappedYearFacts()
	f.HasTop = true
	for i, typ := range []string{"movie", "show", "book", "game", "podcast", "comic", "board_game"} {
		f.Top = append(f.Top, topItems{Type: typ, Rows: []store.Row{{EntryID: int64(i + 1), Title: typ, Type: typ}}})
	}
	if c, _ := card(f, "best"); len(c.Covers) != 6 {
		t.Errorf("best: %d covers", len(c.Covers))
	}
	if c, _ := card(f, "end"); len(c.Covers) != 5 || c.Covers[0].Kicker != "" || c.Covers[0].Caption != "" {
		t.Errorf("recap covers %+v", c.Covers)
	}
	// Nothing finished and no types: the recap has neither number.
	f = wrappedYearFacts()
	f.Total, f.ByType, f.Busiest, f.Companions = 0, nil, 0, nil
	if c, _ := card(f, "end"); len(c.Facts) != 0 {
		t.Errorf("an empty recap's facts %v", facts(c))
	}

	// The share image: the badge first, the strip's weeks as logged or
	// not, the 9s and 10s in the accent.
	f = wrappedYearFacts()
	f.ChangeYear, f.TotalDelta, f.DeltaAbs = 2024, 1, 1
	f.MonthCounts.Undated = 1
	year, _ := card(f, "year")
	if sc := s.storyCard(p, 2025, year); len(sc.Details) != 1 || sc.Details[0] != "↑ 1 more than 2024" {
		t.Errorf("year details %q", sc.Details)
	}
	if months, _ := card(f, "months"); len(s.storyCard(p, 2025, months).Details) != 1 {
		t.Error("a detail without a badge gains a line")
	}
	logged := make([]bool, 53)
	logged[2], logged[3], logged[9] = true, true, true
	f.streak = store.Streak{Weeks: 2, From: day(t, "2025-01-13"), Last: day(t, "2025-01-20"), Logged: logged}
	f.Streak = streakView{Weeks: 2, FromM: 1, FromD: 13, ToM: 1, ToD: 26}
	streak, _ := card(f, "streak")
	streak.HideChart = false // the plain strip, as with no drawing of it
	sc := s.storyCard(p, 2025, streak)
	if sc.Strip == nil || !slices.Equal(sc.Strip.Weeks, logged) || sc.Strip.From != 2 || sc.Strip.To != 3 || len(sc.Strip.Months) != 12 {
		t.Errorf("strip %+v", sc.Strip)
	}
	// A title the font can't draw gives way to what it is.
	show := wrappedCard{Covers: []wrappedCover{{Title: "東京", Caption: "東京", Type: "show"}}}
	if sc := s.storyCard(p, 2025, show); sc.Covers[0].Caption != "Show" {
		t.Errorf("caption %q for a title that can't be drawn", sc.Covers[0].Caption)
	}
	if accent := (color.RGBA{0xf4, 0x98, 0xa7, 0xff}); spreadColor(8) == accent || spreadColor(9) != accent || spreadColor(10) != accent {
		t.Error("the 9s and 10s aren't the ones picked out")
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
		"mix":      "3 dels teus 5 títols, i després 2 llibres",
		"bookends": "De l'1 de març a l'11 d'agost",
		"months":   "va començar el teu tram més intens: 4 títols al mes fins al mes de febrer",
		"year":     "títols apuntats",
	} {
		if !slices.Contains(strings.Split(cards[key], "\n"), want) {
			t.Errorf("%s: want %q in\n%s", key, want, cards[key])
		}
	}
}

// The strip marks the run and the weeks with something, and keeps its
// label inside the box at either end.
func TestWrappedStrip(t *testing.T) {
	t.Parallel()
	p := i18n.For(i18n.Default)
	logged := make([]bool, 53)
	logged[0], logged[1], logged[5] = true, true, true
	st := store.Streak{Weeks: 2, From: day(t, "2025-01-01"), Last: day(t, "2025-01-06"), Logged: logged}
	s := newWrappedStrip(p, st, 2025, "label")
	if s.Width != 318 || s.N != 53 || s.Logged != 3 || s.From != 0 || s.To != 1 || s.Anchor != "start" || s.LabelX != 0 {
		t.Errorf("strip %+v", s)
	}
	var classes []string
	for _, w := range s.Weeks[:6] {
		classes = append(classes, w.Class)
	}
	if !slices.Equal(classes, []string{"run", "run", "empty", "empty", "empty", "logged"}) || s.Weeks[5].Y != 64 || s.Weeks[0].H != 70 || s.Weeks[2].Y != 97 {
		t.Errorf("weeks %v, %+v", classes, s.Weeks[:6])
	}
	// 2025's months start in weeks 0 (Dec 30), 5 (Feb 1 is a Saturday) ...
	if len(s.Months) != 12 || s.Months[0].Week != 0 || s.Months[1].Week != 4 || s.Months[11].Week != 48 || s.Months[0].Letter != "J" || s.Months[1].X != 27 {
		t.Errorf("months %+v", s.Months)
	}
	st.From, st.Last = day(t, "2025-12-22"), day(t, "2025-12-29")
	if s := newWrappedStrip(p, st, 2025, "label"); s.Anchor != "end" || s.LabelX != 318 || s.From != 51 || s.To != 52 {
		t.Errorf("at the end %+v", s)
	}
	st.From, st.Last = day(t, "2025-06-30"), day(t, "2025-07-07")
	if s := newWrappedStrip(p, st, 2025, "label"); s.Anchor != "middle" || s.LabelX != 162 {
		t.Errorf("in the middle %+v", s)
	}
	if s.Weeks[5].X != 31 || s.Months[1].X != 27 {
		t.Errorf("x: week %v, month %v", s.Weeks[5].X, s.Months[1].X)
	}
	// A label a fifth of the way in, or four fifths, is still in the middle.
	st = store.Streak{From: day(t, "2025-01-06"), Last: day(t, "2025-01-13"), Logged: make([]bool, 10)}
	if s := newWrappedStrip(p, st, 2025, "label"); s.Anchor != "middle" || s.LabelX != 12 {
		t.Errorf("a fifth in %+v", s)
	}
	st.From, st.Last = day(t, "2025-02-17"), day(t, "2025-02-24")
	if s := newWrappedStrip(p, st, 2025, "label"); s.Anchor != "middle" || s.LabelX != 48 {
		t.Errorf("four fifths in %+v", s)
	}
	// February starts in the fifth week: four weeks have only January.
	st.Logged = make([]bool, 4)
	if s := newWrappedStrip(p, st, 2025, "label"); len(s.Months) != 1 {
		t.Errorf("four weeks' months %+v", s.Months)
	}
	for d, want := range map[string]string{"2025-01-01": "2024-12-30", "2025-01-05": "2024-12-30", "2025-01-06": "2025-01-06"} {
		if got := weekOf(day(t, d)); !got.Equal(day(t, want)) {
			t.Errorf("weekOf(%s) = %s", d, got.Format(time.DateOnly))
		}
	}
	// This year's weeks stop at today's.
	st.Logged = make([]bool, 53)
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

// With names hidden, no card names anyone, on the page or in its
// picture: not the top three, not their photos, not anyone new.
// A year without a 9 or a 10 says nothing about them.
func TestWrappedNoTopScores(t *testing.T) {
	t.Parallel()
	if got := cardsFor(t, wrappedYearFacts(), false)["scores"]; strings.Contains(got, "got a 9") {
		t.Errorf("scores = %q, with no 9s or 10s", got)
	}
}

// Two finishes on one day show both covers, and no span between them.
func TestWrappedBookendsOneDay(t *testing.T) {
	t.Parallel()
	f := wrappedYearFacts()
	f.Bookends.First = store.RecentPass{Pass: store.Pass{ID: 1, EntryID: 4, Finished: "2025-03-06"}, Title: "Film A", Type: "movie"}
	f.Bookends.Last = store.RecentPass{Pass: store.Pass{ID: 2, EntryID: 5, Finished: "2025-03-06"}, Title: "Film B", Type: "movie"}
	want := "\n\ncover First · 6 Mar|Film A\ncover Latest · 6 Mar|Film B"
	if got := cardsFor(t, f, false)["bookends"]; got != want {
		t.Errorf("bookends = %q, want %q", got, want)
	}
}

// A picture leaves out a figure or line its font can't draw, and keeps
// what it can.
func TestWrappedUndrawable(t *testing.T) {
	t.Parallel()
	p := i18n.For(i18n.Default)
	for _, c := range []struct{ figure, line, wantFigure, wantLine string }{
		{"山田 太郎", "3 times together", "", "3 times together"},
		{"3 times", "with 山田", "3 times", ""},
	} {
		sc := storyLayout(p, 2025, wrappedCard{Key: "people", Figure: c.figure, Line: c.line})
		if sc.Figure != c.wantFigure || sc.Line != c.wantLine {
			t.Errorf("%q, %q drawn as %q, %q; want %q, %q", c.figure, c.line, sc.Figure, sc.Line, c.wantFigure, c.wantLine)
		}
	}
}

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
	ids, err := pid.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := &server{Config: Config{IDs: ids}}
	p := i18n.For(i18n.Default)
	names := regexp.MustCompile(`\b(Alex|Rivera|Sam|Okafor|Jordan|Lee|Riley|Park)\b|\.jpg`)
	for _, hide := range []bool{false, true} {
		var text []string
		for _, c := range s.wrappedCards(p, f, hide) {
			text = append(text, c.Title, c.Figure, c.Line, c.Badge)
			for _, fc := range c.Facts {
				text = append(text, fc.Value)
			}
			for _, d := range c.Details {
				text = append(text, d.Text)
			}
			for _, cv := range c.Covers {
				text = append(text, cv.Title, cv.Kicker, cv.Caption, cv.CoverPath)
			}
			for _, who := range c.People {
				text = append(text, who.Name, who.Photo, who.Note)
			}
			sc := s.storyCard(p, f.Year, c)
			text = append(text, sc.Kicker, sc.Title, sc.Figure, sc.Line, sc.Footer)
			text = append(text, sc.Details...)
			for _, cv := range sc.Covers {
				text = append(text, cv.Kicker, cv.Caption)
			}
			for _, fc := range sc.Facts {
				text = append(text, fc.Value)
			}
			for _, who := range sc.People {
				text = append(text, who.Caption, who.Initial)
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
}
