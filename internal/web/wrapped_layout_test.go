package web

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storycard"
)

// wrappedServer is enough of a server to lay cards out.
func wrappedServer(t testing.TB) *server {
	t.Helper()
	ids, err := pid.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &server{Config: Config{IDs: ids}}
}

// madeYear is a year made up to lay its cards out.
type madeYear struct {
	types    []store.TypeCount
	months   [12]int
	hours    int
	run      [2]int // the longest run's first and last week
	every    int    // something logged in one of every so many of the others
	scores   [10]int
	people   []store.Companion
	titles   []string
	from, to string
	more     int
	unlocks  []int  // achievements unlocked, a game each
	perfect  int    // games at 100%
	rarest   string // the rarest achievement's name
	played   store.Played
	rest     bool // episodes, pages, audiobooks and plays too
}

func (m madeYear) facts() wrappedFacts {
	f := wrappedFacts{User: 1}
	f.Year, f.ByType, f.Companions = 2026, m.types, m.people
	for _, t := range m.types {
		f.Total += t.Count
	}
	if m.more > 0 {
		f.ChangeYear, f.TotalDelta, f.DeltaAbs = 2025, m.more, m.more
	}
	f.Watched.Movies = 60 * m.hours
	if m.rest {
		f.Watched.Episodes, f.Games.Plays = 15*m.hours/10, m.hours/12
		f.Pages = store.Pages{Pages: 18 * m.hours, Books: 9, Counted: 7, Listened: 17 * m.hours, Audiobooks: 5, Timed: 4}
	}
	// the types dealt out to the months in turn
	left := make([]int, len(m.types))
	for i, t := range m.types {
		left[i] = t.Count
	}
	k := 0
	for i, n := range m.months {
		f.MonthCounts.Totals[i] = n
		counts := make([]int, len(m.types))
		for range n {
			for try := 0; left[k%len(left)] == 0 && try < len(left); try++ {
				k++
			}
			counts[k%len(left)]++
			left[k%len(left)]--
			k++
		}
		for j, c := range counts {
			if c > 0 {
				f.MonthCounts.Types[i] = append(f.MonthCounts.Types[i], store.TypeCount{Type: m.types[j].Type, Count: c})
			}
		}
	}
	f.Busiest = f.MonthCounts.Busiest()
	f.Months = monthColumns(f.MonthCounts)

	first := weekOf(time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
	st := store.Streak{Weeks: m.run[1] - m.run[0] + 1, From: first.AddDate(0, 0, 7*m.run[0]), To: first.AddDate(0, 0, 7*m.run[1]+6),
		Last: first.AddDate(0, 0, 7*m.run[1]), Logged: make([]bool, 53)}
	for i := range st.Logged {
		st.Logged[i] = i >= m.run[0] && i <= m.run[1] || i != m.run[0]-1 && i != m.run[1]+1 && i%m.every == 0
	}
	f.streak = st
	f.Streak = streakView{Weeks: st.Weeks, FromM: int(st.From.Month()), FromD: st.From.Day(), ToM: int(st.To.Month()), ToD: st.To.Day()}

	f.scores.Spread = m.scores
	sum := 0
	for i, n := range m.scores {
		f.scores.Scored += n
		sum += n * (i + 1)
	}
	f.scores.Average = math.Round(10*float64(sum)/float64(f.scores.Scored)) / 10
	f.Spread = spreadColumns(m.scores)
	f.TypeScores = []typeScore{{TypeAverage: store.TypeAverage{Type: "show", Average: 8.3}}, {TypeAverage: store.TypeAverage{Type: "movie", Average: 7.7}}}

	for i, n := range m.unlocks {
		g := store.GameUnlocks{EntryID: int64(i + 1), Title: "Game", N: n, Rare: n / 8}
		f.Unlocks, f.Unlocked = append(f.Unlocks, g), f.Unlocked+n
	}
	if m.rarest != "" {
		f.Rarest = []achievementRow{{EntryID: 1, Game: m.titles[1], Achievement: store.Achievement{SteamAchievement: store.SteamAchievement{Name: m.rarest, Rarity: 0.8}}}}
	}
	for i := range m.perfect {
		f.Perfect = append(f.Perfect, store.PerfectGame{EntryID: int64(i + 1), Title: "Game", Achievements: 7 * i})
	}
	f.Played = m.played
	end := func(id int64, title, when string) store.RecentPass {
		return store.RecentPass{Pass: store.Pass{ID: id, EntryID: id, Finished: fuzzy.Date(when)}, Title: title, Type: "movie"}
	}
	f.Bookends = store.Bookends{First: end(1, m.titles[0], m.from), Last: end(2, m.titles[1], m.to)}
	for i, t := range m.types[:min(len(m.types), len(m.titles))] {
		f.Top = append(f.Top, topItems{Type: t.Type, Rows: []store.Row{{EntryID: int64(i + 1), Title: m.titles[i], Type: t.Type, Score: float64(10 - i/2)}}})
	}
	return f
}

func together(id int64, name string, times int) store.Companion {
	c := store.Companion{PersonID: id, Name: name, Times: times, ByType: []store.TypeCount{{Type: "movie", Count: (times + 1) / 2}}}
	if times > 1 {
		c.ByType = append(c.ByType, store.TypeCount{Type: "show", Count: times / 2})
	}
	return c
}

// madePlay is time played: so many hours of each game, every other one
// played before, the first ones' in turn over the first months; a
// comeback after away months, and days in a row from March.
func madePlay(hours []int, months, away, days int, titles []string) store.Played {
	if titles == nil {
		titles = []string{"Endless Pastures", "Lantern Market", "Tidebound", "Copper Canyon Line"}
	}
	p := store.Played{Of: len(hours) + 2}
	for i, h := range hours {
		g := store.PlayedGame{EntryID: int64(i + 1), Title: titles[i%len(titles)], Minutes: 60 * h, Before: i%2 == 1, Begun: 60 * (h / 9)}
		for m := i; m < months; m += min(len(hours), 4) {
			g.Months[m] = 60*h/3 + 30 - i
		}
		p.Games = append(p.Games, g)
	}
	if days > 0 {
		from := time.Date(2026, time.March, 4, 0, 0, 0, 0, time.UTC)
		p.Run = store.DayRun{Days: days, From: fuzzy.DayOf(from), To: fuzzy.DayOf(from.AddDate(0, 0, days-1))}
	}
	back := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
	p.Comeback = store.Comeback{EntryID: 1, Title: titles[0], Back: back, Last: back.AddDate(0, -away-1, 0), Months: away, Minutes: 60 * hours[0]}
	return p
}

// madeYears are an ordinary year, a nearly empty one and one fuller than
// anyone's, with names and titles to match.
func madeYears() map[string]wrappedFacts {
	types := func(n ...int) (out []store.TypeCount) {
		for i, t := range []string{"movie", "show", "game", "podcast", "book", "comic", "board_game", "live_event"}[:len(n)] {
			out = append(out, store.TypeCount{Type: t, Count: n[i]})
		}
		return out
	}
	busy := madeYear{types: types(45, 39, 21, 16, 12, 6, 3, 1), months: [12]int{13, 15, 17, 6, 20, 14, 3, 11, 13, 8, 11, 11}, hours: 212, more: 21, rest: true,
		run: [2]int{20, 28}, every: 2, scores: [10]int{0, 1, 1, 2, 4, 9, 17, 21, 12, 5},
		people: []store.Companion{together(1, "Alex", 23), together(2, "Riley", 11), together(3, "Sam", 6)},
		titles: []string{"The Glass Orchard", "Starlight Courier", "A Field Guide to Fog", "Orbit Gardener", "Fado at the Old Depot", "Ninety Lanterns"},
		from:   "2026-03-08", to: "2026-12-23", unlocks: []int{46, 40, 34, 27, 21, 17, 12, 9, 6}, perfect: 3, rarest: "Look, No Hands"}
	busy.played = madePlay([]int{71, 52, 38, 22, 20, 12, 9, 7, 5, 2, 1}, 9, 22, 11, nil)
	sparse := madeYear{types: []store.TypeCount{{Type: "movie", Count: 2}, {Type: "book", Count: 1}}, months: [12]int{2: 1, 10: 2}, hours: 4,
		run: [2]int{45, 45}, every: 60, scores: [10]int{6: 1, 7: 1, 9: 1}, people: []store.Companion{together(1, "Alex", 1)},
		titles: []string{"Fog", "Salt Roads"}, from: "2026-03-08", to: "2026-03-09", unlocks: []int{1}, perfect: 1, rarest: "Cast Off"}
	sparse.played = madePlay([]int{1}, 3, 12, 0, nil)
	long := " and the Extraordinarily Long Voyage Home"
	dense := madeYear{types: types(512, 431, 388, 164, 127, 96, 41, 25), months: [12]int{140, 122, 151, 138, 160, 149, 97, 118, 203, 171, 166, 169}, hours: 2316, more: 1102, rest: true,
		run: [2]int{4, 46}, every: 1, scores: [10]int{2, 5, 11, 24, 61, 140, 322, 398, 207, 64},
		people: []store.Companion{together(1, "Maximiliana Featherstonehaugh", 164), together(2, "Bartholomew Wolfeschlegelstein", 97), together(3, "Sam", 88)},
		titles: []string{"The Glass Orchard" + long, "Starlight Courier" + long, "A Field Guide" + long, "Orbit Gardener" + long, "Fado" + long, "Incomprehensibilities"},
		from:   "2026-01-01", to: "2026-12-31", perfect: 50, rarest: "The Very Long Road Home to the Lighthouse at the End of the World"}
	var hours []int
	for i := range 60 {
		hours = append(hours, 900/(i+1))
	}
	dense.played = madePlay(hours, 12, 189, 121, dense.titles)
	for i := range 90 {
		dense.unlocks = append(dense.unlocks, 2+300/(i+1))
	}
	out := map[string]wrappedFacts{"busy": busy.facts(), "sparse": sparse.facts(), "dense": dense.facts()}
	for k, n := range map[string]int{"busy": 3, "dense": 47} {
		f := out[k]
		f.NewPeople = make([]store.PersonRef, n)
		out[k] = f
	}
	return out
}

// In either language, however little or much the year has, a card's
// words keep on the card and out of each other's way, its covers' and
// the corner's.
func TestWrappedLayout(t *testing.T) {
	t.Parallel()
	s := wrappedServer(t)
	type box struct {
		what           string
		x0, y0, x1, y1 float64
	}
	for year, f := range madeYears() {
		for _, lang := range []string{"en", "ca"} {
			for _, picture := range []bool{false, true} {
				for _, c := range s.wrappedCards(i18n.For(lang), f, picture, false) {
					at := fmt.Sprintf("%s %s %s (picture %t)", year, lang, c.Key, picture)
					var boxes []box
					add := func(x storycard.Text) {
						x0, y0, x1, y1 := x.Box()
						boxes = append(boxes, box{x.S, x0, y0, x1, y1})
					}
					for _, x := range c.drawn().Texts() {
						add(x)
					}
					for i, p := range c.drawn().Pics {
						s, co := math.Sincos(math.Abs(p.Deg) * math.Pi / 180)
						w, h := p.W*co+p.H*s, p.H*co+p.W*s // turned
						x, y := p.X+p.W/2, p.Y+p.H/2
						boxes = append(boxes, box{fmt.Sprintf("picture %d", i), x - w/2, y - h/2, x + w/2, y + h/2})
					}
					if !picture {
						boxes = append(boxes, box{"share", 892, 56, 1024, 188})
						if c.End {
							boxes = append(boxes, box{"links", 80, 1740, 1000, 1860})
						}
					}
					for i, a := range boxes {
						if strings.TrimSpace(a.what) == "" {
							t.Errorf("%s: an empty line at %.0f, %.0f", at, a.x0, a.y1)
						}
						hand := c.Key == "perfect" && strings.HasPrefix(a.what, "picture") // its last card may run off
						if !hand && (a.x0 < 4 || a.x1 > 1076 || a.y0 < 4 || a.y1 > 1916) {
							t.Errorf("%s: %q runs off the card: %.0f, %.0f to %.0f, %.0f", at, a.what, a.x0, a.y0, a.x1, a.y1)
						}
						for _, b := range boxes[i+1:] {
							if hand && strings.HasPrefix(b.what, "picture") {
								continue
							}
							if a.x0 < b.x1 && b.x0 < a.x1 && a.y0 < b.y1 && b.y0 < a.y1 {
								t.Errorf("%s: %q and %q overlap", at, a.what, b.what)
							}
						}
					}
				}
			}
		}
	}
}
