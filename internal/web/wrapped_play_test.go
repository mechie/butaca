package web

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

func playFacts(p store.Played) wrappedFacts {
	f := wrappedYearFacts()
	f.Played = p
	return f
}

func playCard(t *testing.T, p store.Played, key string) (wrappedCard, bool) {
	t.Helper()
	cards := wrappedServer(t).wrappedCards(i18n.For("en"), playFacts(p), false, false)
	i := slices.IndexFunc(cards, func(c wrappedCard) bool { return c.Key == key })
	if i < 0 {
		return wrappedCard{}, false
	}
	return cards[i], true
}

func TestPlayedCard(t *testing.T) {
	t.Parallel()
	game := func(title string, minutes int, before bool) store.PlayedGame {
		return store.PlayedGame{EntryID: 7, Title: title, Minutes: minutes, Before: before}
	}
	four := []store.PlayedGame{game("A", 600, false), game("B", 300, true), game("C", 200, false), game("D", 150, false)}
	for _, c := range []struct {
		name        string
		p           store.Played
		figure      string
		runs, notes string
	}{
		{"half an hour", store.Played{Games: []store.PlayedGame{game("A", 30, false)}}, "1 hour playing", "A 1h 1", ""},
		{"less", store.Played{Games: []store.PlayedGame{game("A", 29, false), game("B", 29, false)}}, "", "", ""},
		{"nothing", store.Played{}, "", "", ""},
		{"a named one too short", store.Played{Games: []store.PlayedGame{game("A", 60, false), game("B", 29, false)}}, "1 hour playing", "A 1h 1", ""},
		{"the rest, new and not", store.Played{Of: 9, Games: append(four[:4:4], game("E", 90, true), game("F", 60, false), game("G", 60, false), game("H", 1, true))},
			"24 hours playing", "A 10h 10|B 5h 5 Played before|C 3h 3|D 3h 3|2 more games 2h 2 rest|2 more games 2h 2 rest Played before", "from 8 of 9 games"},
		{"a rest too short", store.Played{Games: append(four[:4:4], game("E", 29, true), game("F", 30, false))},
			"22 hours playing", "A 10h 10|B 5h 5 Played before|C 3h 3|D 3h 3|1 more game 1h 1 rest", ""},
		{"days in a row", store.Played{Games: four[:1], Of: 1, Run: store.DayRun{Days: 3, From: "2025-03-30", To: "2025-04-01"}}, "10 hours playing", "A 10h 10", "3 days in a row from March to April"},
		{"in a month", store.Played{Games: four[:1], Of: 1, Run: store.DayRun{Days: 3, From: "2025-03-01", To: "2025-03-03"}}, "10 hours playing", "A 10h 10", "3 days in a row in March"},
		{"two days", store.Played{Games: four[:1], Of: 1, Run: store.DayRun{Days: 2, From: "2025-03-01", To: "2025-03-02"}}, "10 hours playing", "A 10h 10", ""},
		{"begun before", store.Played{Games: []store.PlayedGame{{Title: "A", Minutes: 600, Begun: 20}, {Title: "B", Minutes: 60, Begun: 10}}}, "11 hours playing", "A 10h 10|B 1h 1", "1h from playthroughs begun before 2025"},
		{"hardly", store.Played{Games: []store.PlayedGame{{Title: "A", Minutes: 600, Begun: 29}}}, "10 hours playing", "A 10h 10", ""},
	} {
		card, ok := playCard(t, c.p, "played")
		if ok != (c.figure != "") {
			t.Errorf("%s: %t", c.name, ok)
		}
		if !ok {
			continue
		}
		var runs []string
		for _, r := range card.paper.Runs {
			s := fmt.Sprintf("%s %s %d", r.Name, r.Num, r.N)
			if r.Rest {
				s += " rest"
			}
			runs = append(runs, strings.TrimSpace(s+" "+r.Again))
		}
		if got := card.paper.Figure + " " + card.paper.Line; got != c.figure {
			t.Errorf("%s: %q, want %q", c.name, got, c.figure)
		}
		if got := strings.Join(runs, "|"); got != c.runs {
			t.Errorf("%s: runs %q, want %q", c.name, got, c.runs)
		}
		if got := strings.Join(card.paper.Notes, "|"); got != c.notes {
			t.Errorf("%s: notes %q, want %q", c.name, got, c.notes)
		}
	}
}

func TestAlbumCard(t *testing.T) {
	t.Parallel()
	a := store.PlayedGame{EntryID: 1, Title: "A", Minutes: 900, Months: [12]int{0: 60, 1: 100, 4: 29}}
	b := store.PlayedGame{EntryID: 2, Title: "B", Minutes: 800, Months: [12]int{0: 60, 1: 101, 11: 30}}
	c, ok := playCard(t, store.Played{Games: []store.PlayedGame{a, b}}, "album")
	if !ok {
		t.Fatal("no album of three months")
	}
	var got []string
	for _, cv := range c.Covers {
		got = append(got, cv.Label)
	}
	for i, s := range c.paper.Slots {
		if want := i == 0 || i == 1 || i == 11; s.Full != want || s.Month == "" {
			t.Errorf("month %d: %+v", i+1, s)
		}
	}
	if want := "January: A|February: B|December: B"; strings.Join(got, "|") != want {
		t.Errorf("%q, want %q", got, want)
	}
	b.Months[11] = 29
	if _, ok := playCard(t, store.Played{Games: []store.PlayedGame{a, b}}, "album"); ok {
		t.Error("an album of two months")
	}
}

func TestComebackCard(t *testing.T) {
	t.Parallel()
	at := func(y, m int) time.Time { return time.Date(y, time.Month(m), 1, 0, 0, 0, 0, time.UTC) }
	for _, c := range []struct {
		last, back     time.Time
		months, played int
		words, leaves  string
	}{
		{at(2024, 2), at(2025, 3), 12, 30, "12 months apart|Back in March|1h since", "M A M J J A S O N D J F"},
		{at(2023, 3), at(2025, 3), 23, 29, "23 months apart|Back in March", "A M J J A S O N D J F M A M J J A S O N D J F"},
		{at(2023, 2), at(2025, 3), 24, 90, "2 years apart|Back in March|2h since", "M A M J J A S O N D 2024 J F"},
		{at(2021, 12), at(2025, 1), 36, 90, "3 years apart|Back in January|2h since", "2022 2023 2024"},
		{at(2022, 1), at(2025, 1), 35, 90, "2 years apart|Back in January|2h since", "F M A M J J A S O N D 2023 2024"},
	} {
		card, ok := playCard(t, store.Played{Comeback: store.Comeback{EntryID: 3, Title: "Saltglass", Last: c.last, Back: c.back, Months: c.months, Minutes: c.played}}, "comeback")
		if !ok {
			t.Fatal("no card")
		}
		var leaves []string
		for _, l := range card.paper.Leaves {
			leaves = append(leaves, l.Name)
			if l.Year != (len(l.Name) == 4) {
				t.Errorf("%+v", l)
			}
		}
		if got := strings.Join(append([]string{card.paper.Figure + " " + card.paper.Line}, card.paper.Notes...), "|"); got != c.words {
			t.Errorf("%q, want %q", got, c.words)
		}
		if got := strings.Join(leaves, " "); got != c.leaves {
			t.Errorf("%s: %q, want %q", c.words, got, c.leaves)
		}
		if card.paper.Unit != "Saltglass" || len(card.Covers) != 1 || card.Covers[0].EntryID != 3 {
			t.Errorf("of %q, %+v", card.paper.Unit, card.Covers)
		}
	}
	if _, ok := playCard(t, store.Played{}, "comeback"); ok {
		t.Error("back to nothing")
	}
}

// The page links the games named and says which were played before; a
// title the picture can't draw is its type's name there.
func TestPlayCardsOnThePage(t *testing.T) {
	t.Parallel()
	s := wrappedServer(t)
	f := playFacts(store.Played{Games: []store.PlayedGame{{EntryID: 1, Title: "蛾の宿", Minutes: 600}, {EntryID: 2, Title: "Saltglass", Minutes: 90, Before: true}},
		Comeback: store.Comeback{Title: "蛾の宿", Last: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), Back: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), Months: 59}})
	for _, picture := range []bool{false, true} {
		for _, c := range s.wrappedCards(i18n.For("en"), f, picture, false) {
			want := map[bool]string{false: "蛾の宿", true: "Game"}[picture]
			switch c.Key {
			case "played":
				if c.paper.Runs[0].Name != want {
					t.Errorf("picture %t: %q", picture, c.paper.Runs[0].Name)
				}
				var said, links []string
				for _, w := range c.Words() {
					if strings.HasPrefix(w.Role, "run") {
						said, links = append(said, w.Said), append(links, w.URL)
					}
				}
				if !slices.Equal(said, []string{"", "Played before"}) || !slices.Equal(links, []string{s.entryURL(1), s.entryURL(2)}) {
					t.Errorf("said %q, linked %q", said, links)
				}
			case "comeback":
				if c.paper.Unit != want {
					t.Errorf("picture %t: back to %q", picture, c.paper.Unit)
				}
			}
		}
	}
}
