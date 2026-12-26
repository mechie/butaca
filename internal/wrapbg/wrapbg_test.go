package wrapbg

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/storycard"
)

type rgb = color.NRGBA

var update = flag.Bool("update", false, "rewrite the pinned drawings in testdata/")

// year is a year's cards, one of each kind in the story's order: n titles
// a type (of eight, each a little fewer), hours, a streak from one week
// to another, and so on.
func year(n []int, hours, from, to int, scores [10]int, together []int, brand string) []Card {
	var types []TypeCount
	total := 0
	for i, k := range n {
		types = append(types, TypeCount{Type: typeOrder[i], N: k, Num: fmt.Sprint(k), Name: strings.ReplaceAll(typeOrder[i], "_", " ") + "s"})
		total += k
	}
	var letters [12]string
	for i, l := range strings.Split("JFMAMJJASOND", "") {
		letters[i] = l
	}
	var months [12][]TypeCount
	for i, t := range types {
		for k := range t.N {
			m := (k*k + 5*i) % 12
			if j := slices.IndexFunc(months[m], func(c TypeCount) bool { return c.Type == t.Type }); j >= 0 {
				months[m][j].N++
			} else {
				months[m] = append(months[m], TypeCount{Type: t.Type, N: 1})
			}
		}
	}
	logged := make([]bool, 53)
	for i := range logged {
		logged[i] = i >= from && i <= to || i%3 == 0 && i != from-1 && i != to+1
	}
	var people []Person
	for i, k := range together {
		people = append(people, Person{Name: []string{"Alex", "Riley", "Sam"}[i], Times: fmt.Sprint(k, " times"), N: k})
	}
	var picks []Pick
	for i := range types[:min(len(types), 6)] {
		picks = append(picks, Pick{Tint: []string{"#2a5f9e", "#a3471f", "#14714f", "#9c3a60", "", "#f1e9d2"}[i], Score: 10 - i, Type: "Movie", Title: "A Field Guide to Fog"})
	}
	ends := []Finish{{When: "First", Day: "8", Month: "March", Title: "The Glass Orchard", At: 0.18}, {When: "Last", Day: "23", Month: "December", Title: "Starlight Courier", At: 0.97}}
	facts := []Fact{{"Titles", fmt.Sprint(total)}, {"Hours watched", fmt.Sprint(hours)}, {"Mostly", "Movies"}}
	cs := []Card{
		{Kind: Opening, Key: "year", Head: []string{"Your 2026,", "wrapped"}, Figure: fmt.Sprint(total), Line: "titles logged", Badge: "↑ 21 more than 2025", Types: types},
		{Kind: Mix, Key: "mix", Kicker: "The mix", Figure: "Movies", Line: "45 of your titles", Types: types},
		{Kind: Time, Key: "time", Kicker: "Time spent", Figure: fmt.Sprint(hours), Line: "hours watching films and shows", Notes: []string{"318 episodes", "3,816 pages read"}, Count: hours},
		{Kind: Months, Key: "months", Kicker: "Month by month", Head: []string{"May was", "your month"}, Figure: "20", Unit: "titles finished", Notes: []string{"July was the quiet one: 3"}, Months: months, Letters: letters},
		{Kind: Streak, Key: "streak", Kicker: "Longest streak", Figure: fmt.Sprint(to - from + 1), Unit: "weeks", Line: "in a row with something logged", Notes: []string{"18 May to 19 Jul"},
			Logged: logged, From: from, Len: to - from + 1, Letters: letters},
		{Kind: Scores, Key: "scores", Kicker: "How you score", Figure: "7.4", Line: "your average, over 72 scored titles", Notes: []string{"17 got a 9 or a 10"}, Scores: scores},
		{Kind: People, Key: "people", Kicker: "Your people", Line: "12 movies and 11 shows", Notes: []string{"3 people new this year"}, People: people},
		{Kind: Bookends, Key: "bookends", Kicker: "First and last", Ends: ends, Letters: letters},
		{Kind: Best, Key: "best", Kicker: "Best of 2026", Head: []string{"Your top six"}, Picks: picks},
		{Kind: End, Key: "end", Head: []string{"That was", "2026"}, Covers: len(picks), Facts: facts, Types: types},
		unlockedCard(together),
		perfectCard(len(together) * total / 60),
		playedCard(hours, len(together)),
		albumCard(4 * len(together)),
		comebackCard(5*hours/(from+1)+12, len(together)),
	}
	for i := range cs {
		cs[i].Place, cs[i].Brand = i, brand
	}
	return cs
}

// unlockedCard has a game per person, times over: the more together, the
// more of them.
func unlockedCard(together []int) Card {
	c := Card{Kind: Achievements, Key: "achievements", Kicker: "Achievements", Line: "achievements unlocked",
		Rarest: Rarest{Kicker: "YOUR RAREST", Name: "Look, No Hands", Game: "Saltglass", Players: "0.8% of players", Level: min(len(together), 2)}}
	total := 0
	for i := range len(together) * together[0] / 6 {
		n := max(1, 2*together[0]/(i+1))
		c.Peaks = append(c.Peaks, Peak{N: n, Rare: n / 9, Best: i == 2})
		total += n
	}
	if total == 0 {
		c.Peaks, total = []Peak{{N: 1, Best: true}}, 1
	}
	c.Figure = grouped(total)
	c.Notes = []string{fmt.Sprint("across ", len(c.Peaks), " games")}
	return c
}

// perfectCard is n games at 100%, one at least.
func perfectCard(n int) Card {
	n = max(n, 1)
	c := Card{Kind: Perfect, Key: "perfect", Kicker: "100% club", Head: []string{fmt.Sprint(n, " games"), "at 100%"}, Line: "53 achievements between them"}
	if n > HandMost {
		c.More = n - HandMost + 1
	}
	for i := range n - c.More {
		c.Hand = append(c.Hand, 7*i)
	}
	return c
}

// busy, sparse and dense are years with as much as most have, next to
// nothing, and more than anyone's.
func busy(brand string) []Card {
	return year([]int{45, 39, 13, 21, 5, 16, 4, 2}, 212, 20, 28, [10]int{0, 1, 1, 2, 4, 9, 17, 21, 12, 5}, []int{23, 11, 6}, brand)
}

func sparse(brand string) []Card {
	return year([]int{2, 1}, 4, 45, 45, [10]int{6: 1, 7: 1, 9: 1}, []int{1}, brand)
}

func dense(brand string) []Card {
	return year([]int{512, 431, 127, 388, 96, 164, 41, 25}, 2316, 4, 46, [10]int{2, 5, 11, 24, 61, 140, 322, 398, 207, 64}, []int{164, 97, 88}, brand)
}

func allYears(brand string) map[string][]Card {
	return map[string][]Card{"busy": busy(brand), "sparse": sparse(brand), "dense": dense(brand)}
}

// cardOf is the busy year's card of a kind, for the page.
func cardOf(k Kind) Card {
	for _, c := range busy("") {
		if c.Kind == k {
			return c
		}
	}
	panic(k)
}

// drawn counts the shapes in a colour, each place of a group's once.
func drawn(d Drawing, fill rgb) int {
	n := 0
	for _, g := range d.groups {
		for _, s := range g.shapes {
			if s.fill == fill {
				n += max(1, len(g.at))
			}
		}
	}
	return n
}

// odd is cards with words that fit badly, notes by the handful, and data
// at the edges of how a card is laid out.
func odd() []Card {
	long := "Counterrevolutionaries of Llanfairpwllgwyngyll"
	notes := []string{"1,204 episodes of shows watched", "41,688 pages read in 96 books", "388 hours of audiobooks", "171 board game plays", "64 live events"}
	with := func(c Card, change func(*Card)) Card {
		change(&c)
		return c
	}
	var cs []Card
	types := busy("")[1].Types
	for _, n := range []int{2, 4, 5} {
		cs = append(cs, with(cardOf(Mix), func(c *Card) {
			c.Figure, c.Types = long, slices.Clone(types[:n])
			c.Types[0].Name, c.Types[1].Name = "temporades de sèries de televisió", "esdeveniments en directe"
		}))
	}
	cs = append(cs, with(cardOf(Opening), func(c *Card) { c.Figure, c.Badge = "41,688", "↑ 12,345 more titles than in 2025, so far" }))
	for _, n := range []int{0, 1, 3, 4, 5, 23, 2499, 2500, 2501, 9000} {
		cs = append(cs, with(cardOf(Time), func(c *Card) {
			c.Count, c.Figure, c.Line, c.Notes = n, grouped(n), long+" hours", notes[:n%6]
		}))
	}
	for _, at := range [][2]int{{10, 34}, {22, 10}, {22, 32}} { // as wide on either side, and just room enough beside
		cs = append(cs, with(cardOf(Streak), func(c *Card) {
			c.Logged, c.From, c.Len, c.Unit = make([]bool, 54), at[0], at[1], long
		}))
	}
	cs = append(cs, with(cardOf(Months), func(c *Card) {
		c.Head, c.Figure, c.Notes = []string{"September was", "your busiest month"}, "1,208", []string{"July was the quiet one: 3", "and nothing in February, March, April or November"}
	}))
	for _, at := range [][2]int{{0, 3}, {0, 30}, {10, 30}, {20, 33}, {30, 8}, {40, 13}} {
		cs = append(cs, with(cardOf(Streak), func(c *Card) {
			c.From, c.Len, c.Line, c.Notes = at[0], at[1], "in a row with something logged, your longest since 2019", []string{"18 May to 19 July", notes[0], notes[1], long, notes[2]}
		}))
	}
	cs = append(cs,
		with(cardOf(Scores), func(c *Card) {
			c.Figure, c.Notes = "10.0", []string{"17 got a 9 or a 10, more than in any year before this one", "You were kindest to board games and toughest on documentaries about fog", notes[0]}
		}),
		with(cardOf(People), func(c *Card) {
			c.People = []Person{{Name: long, Times: "1,204 times together", N: 1204}, {Name: long, Times: "2 times", N: 2}, {Name: "Riley", Times: "once", N: 1}, {Name: "Sam", Times: "once", N: 1}}
			c.Line = long + ", " + long
		}),
		with(cardOf(People), func(c *Card) { c.People, c.Line, c.Notes = c.People[:2], "", nil }),
		with(cardOf(Bookends), func(c *Card) {
			c.Ends = []Finish{{When: "First", Day: "1", Month: "January", Title: long, At: 0}, {When: "Last", Day: "31", Month: "December", Title: "A " + long + " in Four Parts, with Maps", At: 1}}
		}),
		with(cardOf(Bookends), func(c *Card) { c.Ends = c.Ends[:1] }),
		with(cardOf(Best), func(c *Card) {
			c.Picks = slices.Clone(c.Picks[:4])
			c.Picks[0].Title, c.Picks[1].Type = long+" and "+long, long
		}),
		with(cardOf(End), func(c *Card) {
			c.Facts = []Fact{{"Titles", "1,784"}, {"Hours watched", "2,316"}, {"Mostly", "Board games"}, {"Busiest month", "September"}, {"Streak", "43 weeks"}, {"Most with", long}}
		}),
		// at and around the numbers the layouts turn on
		with(cardOf(Opening), func(c *Card) {
			c.Badge = strings.Repeat("↑ 12,345 more titles than in 2025, ", 2)
			c.Types = []TypeCount{{Type: "movie", N: 38, Num: "38", Name: "films"}, {Type: "other", N: 1, Num: "1", Name: "other"}, {Type: "opera", N: 1, Num: "1", Name: "operas"}}
		}),
		with(cardOf(Mix), func(c *Card) {
			c.Kicker = long + " and " + long
			c.Types = []TypeCount{{Type: "movie", N: 500, Num: "500", Name: "films"}, {Type: "book", N: 300, Num: "300", Name: "books"}, {Type: "game", N: 0, Num: "0", Name: "games"}}
		}),
		with(cardOf(Mix), func(c *Card) {
			c.Types = nil
			for _, t := range typeOrder[:6] {
				c.Types = append(c.Types, TypeCount{Type: t, N: 60, Num: "60", Name: "temporades de sèries"})
			}
		}),
		with(cardOf(Mix), func(c *Card) { // two and three deep leave tiles the same size
			c.Types = []TypeCount{{Type: "movie", N: 4, Num: "4", Name: "films"}, {Type: "book", N: 4, Num: "4", Name: "books"}, {Type: "show", N: 4, Num: "4", Name: "temporades de sèries de la televisió"}}
		}),
		with(cardOf(Time), func(c *Card) { // a hair too wide for one line
			c.Notes = []string{"11,111 pages read in 96 books", "254 hours of audio"}
		}),
		with(cardOf(Time), func(c *Card) { c.Count, c.Notes = 430, []string{long + " and " + long} }),
		with(cardOf(Months), func(c *Card) {
			for i, n := range []int{45, 20, 5} {
				c.Months[i] = []TypeCount{{Type: "movie", N: n}, {Type: "show", N: n}}
			}
			for i := 3; i < len(c.Months); i++ {
				c.Months[i] = nil
			}
		}),
		with(cardOf(Scores), func(c *Card) { c.Scores = [10]int{0, 0, 1, 2, 9, 20, 36, 30, 12, 4} }),
		with(cardOf(People), func(c *Card) { c.People = []Person{{Name: "Riley", Times: "3 times", N: 3}} }),
		with(cardOf(Bookends), func(c *Card) { c.Ends = nil }),
		with(cardOf(Best), func(c *Card) {
			c.Picks = slices.Clone(c.Picks)
			for i := range c.Picks {
				c.Picks[i].Score = 10
			}
		}),
	)
	return cs
}

func grouped(n int) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	return fmt.Sprintf("%d,%03d", n/1000, n%1000)
}

// places is where a drawing has its words, pictures and tags, a line each.
func places(d Drawing) string {
	var b strings.Builder
	line := func(role string, t storycard.Text) {
		fmt.Fprintf(&b, "%s %.2f,%.2f %.2f/%d %+.2f %d %q\n", role, t.X, t.Y, t.Size, t.Weight, t.Track, t.Align, t.S)
	}
	for _, w := range d.Words {
		for _, t := range w.Lines {
			line(w.Role, t)
		}
	}
	for _, t := range d.labels {
		line("-", t)
	}
	for _, p := range d.Pics {
		fmt.Fprintf(&b, "picture %.2f,%.2f %.2fx%.2f %.2f %v %.2f\n", p.X, p.Y, p.W, p.H, p.Deg, p.Round, p.R)
	}
	for _, t := range d.Tags {
		fmt.Fprintf(&b, "tag %.2f,%.2f %.2fx%.2f %.2f\n", t.X, t.Y, t.W, t.H, t.R)
		line("score", t.Text)
	}
	return b.String()
}

// whole is all of a card's art, what lies between its pictures too.
func whole(d Drawing) string {
	s := string(d.SVG())
	for i := range len(d.Pics) + 1 {
		s += string(d.Layer(i))
	}
	return s
}

// The drawings are pinned: a change to one shows up here as a diff to
// look at (go test ./internal/wrapbg -update, then look at the cards).
// The busy year's are whole; the others' art is a sum, under their words.
func TestDrawPinned(t *testing.T) {
	pin := func(name, got string) {
		path := filepath.Join("testdata", name)
		if *update {
			if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
				t.Fatal(err)
			}
			return
		}
		want, err := os.ReadFile(path) // #nosec G304 -- a fixed name under testdata
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("%s changed; if on purpose, run with -update", name)
		}
	}
	for _, c := range busy("Wrapped 2026") {
		pin(string(c.Kind)+".svg", whole(Draw(7, 2026, c)))
	}
	var hands strings.Builder
	for n := 1; n <= HandMost+2; n++ {
		fmt.Fprintf(&hands, "%d %x\n", n, sha256.Sum256([]byte(whole(Draw(7, 2026, perfectCard(n))))))
	}
	wide := perfectCard(HandMost)
	for i := range wide.Hand {
		wide.Hand[i] = 1234
	}
	fmt.Fprintf(&hands, "wide %x\n", sha256.Sum256([]byte(whole(Draw(7, 2026, wide)))))
	pin("hands.txt", hands.String())
	var ranges strings.Builder
	for n := 1; n <= mostAbreast+2; n++ {
		c := cardOf(Achievements)
		c.Peaks, c.Rarest.Level = nil, n%3
		if n%2 == 0 {
			c.Frame = Frame{H: 2340, Top: 120, Foot: 60}
		}
		for i := range n {
			c.Peaks = append(c.Peaks, Peak{N: 5 + 60/(i+1), Rare: i % 4, Best: i == n/2})
		}
		fmt.Fprintf(&ranges, "%d %x\n", n, sha256.Sum256([]byte(whole(Draw(7, 2026, c)))))
	}
	pin("ranges.txt", ranges.String())
	for name, cards := range map[string][]Card{"busy": busy("Wrapped 2026"), "sparse": sparse("Wrapped 2026"), "dense": dense(""), "odd": odd()} {
		var b strings.Builder
		for _, c := range cards {
			d := Draw(7, 2026, c)
			for _, w := range d.Words {
				if len(w.Lines) == 0 {
					t.Errorf("%s: a %s card has an empty %s", name, c.Kind, w.Role)
				}
			}
			fmt.Fprintf(&b, "%s %x\n%s\n", c.Kind, sha256.Sum256([]byte(whole(d))), places(d))
		}
		pin(name+".txt", b.String())
	}
}

// What a card draws follows its data; where the data leaves room, the
// user and year seed it, so two people's cards differ, and the card's
// key, so two cards of a kind do.
func TestDrawSeeded(t *testing.T) {
	for _, c := range busy("") {
		c.Place = 0
		a := Draw(7, 2026, c).SVG()
		if b := Draw(7, 2026, c).SVG(); a != b {
			t.Errorf("%s: two draws differ", c.Kind)
		}
	}
	c := cardOf(Opening)
	a := Draw(7, 2026, c).SVG()
	other := c
	other.Key = "other"
	for what, b := range map[string]Drawing{"user": Draw(8, 2026, c), "year": Draw(7, 2025, c), "key": Draw(7, 2026, other)} {
		if b.SVG() == a {
			t.Errorf("another %s draws the same", what)
		}
	}
}

// Cards take their grounds in turn, from a place seeded by the user and
// year, so no two in a row share one; the opening card and Best of are on
// night, and no other card is.
func TestGrounds(t *testing.T) {
	starts := map[rgb]bool{}
	for user := range int64(20) {
		var last rgb
		for place, c := range busy("") {
			b := Draw(user, 2026, c)
			g := b.Ground
			if place > 0 && g == last {
				t.Errorf("user %d: cards %d and %d share %s", user, place-1, place, b.Name)
			}
			if (g == night.ground) != (c.Kind == Opening || c.Kind == Best) {
				t.Errorf("user %d: %s card on %s", user, c.Kind, b.Name)
			}
			if want := map[bool]rgb{true: cream, false: ink}[g == night.ground]; b.Ink != want {
				t.Errorf("user %d: %s in %s", user, b.Name, colorAttr(b.Ink))
			}
			if want := map[rgb]string{pink.ground: "pink", sky.ground: "sky", yellow.ground: "yellow", mint.ground: "mint", night.ground: "night"}[g]; b.Name != want {
				t.Errorf("user %d: %s ground named %q", user, colorAttr(g), b.Name)
			}
			if place == 1 {
				starts[g] = true
			}
			last = g
		}
		if Draw(user, 2026, Card{Kind: Mix, Place: -3}).Ground != Draw(user, 2026, Card{Kind: Mix}).Ground {
			t.Errorf("user %d: a place before the first isn't the first", user)
		}
	}
	if len(starts) < 3 {
		t.Errorf("20 users start on %d grounds", len(starts))
	}
}

// Every word keeps WCAG's 4.5:1 on what's drawn behind it, seen through
// the grain, or on its halo.
func TestContrast(t *testing.T) {
	for name, cards := range allYears("Wrapped 2026") {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, c := range cards {
				d := Draw(3, 2026, c)
				img := d.Image()
				for _, x := range d.Texts() {
					const need = 4.5
					lt := luminance(color.NRGBA(x.Color))
					if x.Halo.A > 0 {
						if got := contrast(lt, luminance(color.NRGBA(x.Halo))); got < need {
							t.Errorf("%s: %q on its halo, %.2f:1", c.Kind, x.S, got)
						}
						continue
					}
					if c.Kind == Opening { // its marks go in among the lines, clear of the letters (TestMarksHugWords)
						if got := contrast(lt, luminance(d.Ground)); got < need && x.S != c.Badge {
							t.Errorf("%s: %q at %.2f:1", c.Kind, x.S, got)
						}
						continue
					}
					x0, y0, x1, y1 := x.Box()
					r := image.Rect(int(x0)-5, int(y0)-5, int(x1)+5, int(y1)+5).Intersect(img.Bounds())
					if got := blurred(img.SubImage(r).(*image.RGBA), lt); got < need {
						t.Errorf("%s: %q at %.2f:1", c.Kind, x.S, got)
					}
				}
				for _, x := range d.Tags {
					if got := contrast(luminance(color.NRGBA(x.Fill)), luminance(color.NRGBA(x.Text.Color))); got < minContrast {
						t.Errorf("%s: score %s at %.2f:1", c.Kind, x.Text.S, got)
					}
				}
			}
		})
	}
}

// One shape is one thing: a mark per title on the first card and the
// last, a tile per title by type, month and score, a tally mark per hour,
// a ring per time together.
func TestOneShapeEach(t *testing.T) {
	tall := func(cs []Card) []Card {
		for i := range cs {
			cs[i].Frame = Frame{H: 2340, Top: 150, Foot: 90}
		}
		return cs
	}
	for name, cards := range map[string][]Card{"busy": busy(""), "sparse": sparse(""), "busy, tall": tall(busy("")), "sparse, tall": tall(sparse(""))} {
		for _, c := range cards {
			d := Draw(3, 2026, c)
			switch c.Kind {
			case Opening, Mix, End:
				for _, n := range c.Types {
					if got := drawn(d, TypeColor(n.Type)); got != n.N {
						t.Errorf("%s: %s: %d marks for %d %s", name, c.Kind, got, n.N, n.Type)
					}
				}
			case Months:
				want := map[string]int{}
				for _, m := range c.Months {
					for _, n := range m {
						want[n.Type] += n.N
					}
				}
				for typ, n := range want {
					if got := drawn(d, TypeColor(typ)); got != n {
						t.Errorf("%s: months: %d tiles for %d %s", name, got, n, typ)
					}
				}
			case Time:
				if got := drawn(d, paper) + drawn(d, hex("#d95926")); got != c.Count {
					t.Errorf("%s: %d tally marks for %d hours", name, got, c.Count)
				}
			case Scores:
				for i, n := range c.Scores {
					if got := drawn(d, scoreFill(i)); got != n {
						t.Errorf("%s: scores: %d tiles for %d %ds", name, got, n, i+1)
					}
				}
			case Streak:
				others := 0
				for i, l := range c.Logged {
					if l && (i < c.From || i >= c.From+c.Len) {
						others++
					}
				}
				if a, b := drawn(d, marked), drawn(d, paper); a != c.Len || b != others {
					t.Errorf("%s: streak: %d navy and %d white bars, want %d and %d", name, a, b, c.Len, others)
				}
			}
		}
	}
	// where there are too many to see, the marks are still all there and
	// the tiles become solid bars, as long as their counts
	for _, c := range dense("") {
		d := Draw(3, 2026, c)
		switch c.Kind {
		case Opening:
			for _, n := range c.Types {
				if got := drawn(d, TypeColor(n.Type)); got != n.N {
					t.Errorf("dense: %d marks for %d %s", got, n.N, n.Type)
				}
			}
		case Mix:
			var k float64
			for i, n := range c.Types {
				if got := drawn(d, TypeColor(n.Type)); got != 1 {
					t.Fatalf("dense: %d bars for %s", got, n.Type)
				}
				per := barLength(d, TypeColor(n.Type)) / float64(n.N)
				if i == 0 {
					k = per
				}
				if math.Abs(per-k) > 1e-6 {
					t.Errorf("dense: a %s takes %v, a movie %v", n.Type, per, k)
				}
			}
		}
	}
}

// barLength is how far right the bar in a colour reaches, with its edge.
func barLength(d Drawing, fill rgb) float64 {
	for _, g := range d.groups {
		if g.shapes[len(g.shapes)-1].fill == fill {
			_, _, x1, _ := bounds(g.shapes[0].d)
			return x1
		}
	}
	return 0
}

// bounds is the box of a path's points, which its curves keep within.
func bounds(d path) (x0, y0, x1, y1 float64) {
	x0, y0, x1, y1 = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, s := range d {
		for _, q := range s.pts {
			x0, y0, x1, y1 = math.Min(x0, q.x), math.Min(y0, q.y), math.Max(x1, q.x), math.Max(y1, q.y)
		}
	}
	return
}

func TestTallyScale(t *testing.T) {
	for n, want := range map[int]int{0: 1, 1: 1, 2500: 1, 2501: 2, 5000: 2, 5001: 3} {
		if got := TallyScale(n); got != want {
			t.Errorf("TallyScale(%d) = %d, want %d", n, got, want)
		}
	}
	c := cardOf(Time)
	c.Count = 5001 // a mark for every 3
	d := Draw(3, 2026, c)
	if got := drawn(d, paper) + drawn(d, hex("#d95926")); got != 1667 {
		t.Errorf("%d marks for 5001", got)
	}
}

// A tile whose colour is near its ground has an edge that stands out
// from it.
func TestEdges(t *testing.T) {
	fills := []rgb{paper, marked}
	for _, typ := range typeOrder {
		fills = append(fills, TypeColor(typ))
	}
	for _, p := range grounds {
		a := &art{p: p}
		for _, f := range fills {
			out, in := circle(0, 0, 10), circle(0, 0, 5)
			got := a.edged(out, in, f)
			if c := contrast(luminance(got[0].fill), luminance(p.ground)); c < shapeContrast {
				t.Errorf("%s on %s: %.2f:1", colorAttr(f), p.name, c)
			}
			if last := got[len(got)-1]; last.fill != f || got[0].d.svg() != out.svg() || len(got) == 2 && last.d.svg() != in.svg() {
				t.Errorf("%s on %s: drawn as %+v", colorAttr(f), p.name, got)
			}
			if edged := contrast(luminance(f), luminance(p.ground)) < shapeContrast; edged != (len(got) == 2) {
				t.Errorf("%s on %s: %d shapes", colorAttr(f), p.name, len(got))
			}
		}
		if a.edge(paper) != a.edge(p.ground) {
			t.Errorf("white paper's edge on %s isn't the ground's", p.name)
		}
	}
}

// Only a picture has the brand; the page leaves its corner, and the
// recap's foot, for what it puts there.
func TestBrand(t *testing.T) {
	has := func(d Drawing) bool {
		return slices.ContainsFunc(d.Texts(), func(x storycard.Text) bool { return x.S == "butaca" })
	}
	for i, c := range busy("Wrapped 2026") {
		if !has(Draw(3, 2026, c)) {
			t.Errorf("%s: a picture without the brand", c.Kind)
		}
		page := Draw(3, 2026, busy("")[i])
		if has(page) {
			t.Errorf("%s: the brand on the page", c.Kind)
		}
		if c.Kind != End {
			continue
		}
		for _, g := range page.groups {
			for _, q := range g.at {
				if q.y > 1710 && q.y < 1870 && q.x > 40 && q.x < 1040 {
					t.Errorf("a mark under the recap's links, at %v", q)
				}
			}
		}
	}
	// one colour, one width
	for _, year := range []string{"Wrapped 2026", "Resum del 2026"} {
		a := &art{p: sky}
		b := a.brand(Card{Brand: year})
		x0, _, x1, _ := b.words[0].Box()
		if chair := b.cx - b.size/2; math.Abs(x0-chair) > 1 || x1 != right || b.words[1].X != right || x0 < corner {
			t.Errorf("%s from %.1f to %.1f, the armchair from %.1f", year, x0, x1, chair)
		}
		if b.words[0].Color != b.words[1].Color {
			t.Errorf("%s in two colours", year)
		}
	}
}

// The first card's marks come close to its words, as close beside a short
// line as a long one, and never onto them, into their holes, or under the
// share button.
func TestMarksHugWords(t *testing.T) {
	for _, brand := range []string{"", "Wrapped 2026"} {
		for name, cards := range allYears(brand) {
			d := Draw(3, 2026, cards[0])
			img := image.NewRGBA(image.Rect(0, 0, W, H))
			var at []pt
			for _, g := range d.groups {
				if len(g.at) == 0 {
					continue
				}
				for _, q := range g.at {
					at = append(at, q)
					for _, s := range g.shapes {
						fill(img, shape{d: s.d.by(q), fill: s.fill})
					}
				}
			}
			words := storycard.Letters(d.Texts(), d.H)
			for y := range H {
				for x := range W {
					if words.RGBAAt(x, y).A == 0 {
						continue
					}
					for _, q := range []image.Point{{0, 0}, {8, 0}, {-8, 0}, {0, 8}, {0, -8}, {6, 6}, {-6, 6}, {6, -6}, {-6, -6}} {
						if img.RGBAAt(x+q.X, y+q.Y).A > 0 {
							t.Fatalf("%s, brand %q: a mark within 8 of a word at %d,%d", name, brand, x, y)
						}
					}
				}
			}
			if brand == "" {
				for _, q := range at {
					if math.Hypot(q.x-shareX, q.y-shareY) < shareR {
						t.Errorf("%s: a mark under the share button, at %v", name, q)
					}
				}
			}
			if name != "dense" {
				continue
			}
			// beside "wrapped", under the longer line over it
			_, _, x1, y := d.Words[0].Lines[1].Box()
			if !slices.ContainsFunc(at, func(q pt) bool { return q.y > y-95 && q.y < y && q.x > x1 && q.x < x1+80 }) {
				t.Errorf("no mark within 80 of %q", d.Words[0].Lines[1].S)
			}
		}
	}
}

// The months' initials are evenly apart, and a year still going keeps
// the weeks to come blank, so a week is always under its month.
func TestStreakWeeks(t *testing.T) {
	c := cardOf(Streak)
	bar := func(d Drawing) float64 {
		for _, g := range d.groups {
			if g.shapes[0].fill == marked {
				x0, _, _, _ := bounds(g.shapes[0].d)
				return x0
			}
		}
		return -1
	}
	whole := Draw(7, 2026, c)
	c.Logged = c.Logged[:31]
	part := Draw(7, 2026, c)
	for _, d := range []Drawing{whole, part} {
		if len(d.labels) != 12 {
			t.Fatalf("%d letters", len(d.labels))
		}
		for m, l := range d.labels {
			if l.X != float64(m)*90+45 || l.S != c.Letters[m] {
				t.Errorf("%s at %.1f", l.S, l.X)
			}
		}
	}
	if a, b := bar(whole), bar(part); a != b || math.Abs(a-20*W/53.0) > 1 {
		t.Errorf("week 20 at %v of a whole year, %v of one still going", a, b)
	}
	c.Logged = nil
	if d := Draw(7, 2026, c); len(d.groups) != 0 {
		t.Error("no weeks, and something drawn")
	}
}

// A row of the mix is one even run of tiles, its name beside its number
// where there's room and under it where not.
func TestMixRows(t *testing.T) {
	c := cardOf(Mix)
	for _, g := range Draw(3, 2026, c).groups {
		if g.shapes[len(g.shapes)-1].fill != TypeColor("movie") {
			continue
		}
		step := g.at[3].x - g.at[0].x
		for i, q := range g.at {
			if math.Abs(q.x-g.at[0].x-float64(i/3)*step) > 1e-9 {
				t.Errorf("tile %d at %v, %v apart", i, q.x, step)
			}
		}
	}
	c.Types = slices.Clone(c.Types)
	c.Types[1].Name = "seasons of every show there has ever been"
	ls := Draw(3, 2026, c).labels
	if ls[0].Y != ls[1].Y || ls[1].X <= ls[0].X+50 {
		t.Errorf("a short name isn't beside its number: %+v, %+v", ls[0], ls[1])
	}
	if ls[3].Y <= ls[2].Y {
		t.Errorf("a long name isn't under its number: %+v, %+v", ls[2], ls[3])
	}
}

// The streak's words go on its wider side, and over it when neither has
// room.
func TestStreakSides(t *testing.T) {
	for _, s := range []struct {
		from, n     int
		least, most float64
	}{{4, 4, 8*W/53.0 + 30, W}, {45, 4, 0, 45 * W / 53.0}, {10, 35, 0, W}} {
		c := cardOf(Streak)
		c.From, c.Len, c.Figure = s.from, s.n, fmt.Sprint(s.n)
		d := Draw(3, 2026, c)
		for _, b := range d.Words[1:] {
			for _, l := range b.Lines {
				if x0, _, x1, y1 := l.Box(); x0 < s.least || x1 > s.most || s.n == 35 && y1 > H-1010 {
					t.Errorf("weeks %d to %d: %q from %.0f to %.0f, at %.0f", s.from, s.from+s.n, l.S, x0, x1, y1)
				}
			}
		}
	}
}

// Every pick of Best of shows its band, six tens' included, striped once
// a point.
func TestBestBandsShow(t *testing.T) {
	tens := make([]Pick, 6)
	for i := range tens {
		tens[i] = Pick{Tint: fmt.Sprintf("#%02x4060", 0x20+0x20*i), Score: 10}
	}
	for _, picks := range [][]Pick{cardOf(Best).Picks, tens, tens[:2]} {
		a := &art{p: night}
		a.bands(picks)
		want := 0
		for _, p := range picks {
			want += 2 + p.Score/2
		}
		if len(a.groups) != want {
			t.Errorf("%d shapes for %d picks, want %d", len(a.groups), len(picks), want)
		}
		last := 0.0
		for _, g := range a.groups {
			if x0, _, _, _ := bounds(g.shapes[0].d); g.shapes[0].fill == a.shade() {
				last = math.Max(last, x0) // a band's shadow
			}
		}
		if last > W-100 {
			t.Errorf("the last of %d bands starts at %v, off the card", len(picks), last)
		}
	}
}

// However many picks there are and whatever their scores, their bands
// reach every edge of the card, with no more than a gap between two.
func TestBestBandsCover(t *testing.T) {
	for n := 1; n <= 6; n++ {
		for _, score := range []int{0, 1, 5, 10} {
			a := &art{p: night}
			a.bands(slices.Repeat([]Pick{{Tint: "#2a5f9e", Score: score}}, n))
			base, shade := bandOf(hex("#2a5f9e")), a.shade()
			var bands []path
			for _, g := range a.groups {
				if g.shapes[0].fill == base {
					bands = append(bands, g.shapes[0].d)
				}
			}
			if len(bands) != n {
				t.Fatalf("%d picks of %d: %d bands", n, score, len(bands))
			}
			first, _, _, _ := bounds(bands[0])
			_, _, last, _ := bounds(bands[n-1])
			if math.Abs(first+800) > 1e-6 || math.Abs(last-(W+800)) > 1e-6 {
				t.Errorf("%d picks of %d: bands from %v to %v, want -800 to %v", n, score, first, last, W+800)
			}
			for i := 1; i < n; i++ {
				_, _, x1, _ := bounds(bands[i-1])
				x0, _, _, _ := bounds(bands[i])
				if gap := x0 - (x1 - 800); math.Abs(gap-26) > 1e-6 {
					t.Errorf("%d picks of %d: %v between bands %d and %d", n, score, gap, i-1, i)
				}
			}
			if a.groups[0].shapes[0].fill != shade {
				t.Errorf("%d picks of %d: no shadow under the first band", n, score)
			}
		}
	}
}

// corners are a box's, turned.
func (b Box) corners() []pt {
	s, c := math.Sincos(b.Deg * math.Pi / 180)
	var out []pt
	for _, k := range []pt{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}} {
		x, y := k.x*b.W/2, k.y*b.H/2
		out = append(out, pt{b.X + b.W/2 + x*c - y*s, b.Y + b.H/2 + x*s + y*c})
	}
	return out
}

// The recap's covers are whole on the card, clear of its corner and its
// headline and of each other, however many there are.
func TestRecapCovers(t *testing.T) {
	want := map[int][]string{
		1: {"270x405 at 540,425"},
		2: {"270x405 at 396,440", "270x405 at 684,410"},
		3: {"270x405 at 252,437", "270x405 at 540,413", "270x405 at 828,437"},
		4: {"232x347 at 166,464", "232x347 at 415,386", "232x347 at 665,464", "232x347 at 914,386"},
		5: {"182x272 at 141,480", "182x272 at 340,370", "182x272 at 540,480", "182x272 at 740,370", "182x272 at 939,480"},
	}
	for n := range 8 {
		c := cardOf(End)
		c.Covers = n
		pics := Draw(3, 2026, c).Pics
		if len(pics) != min(n, 5) {
			t.Fatalf("%d covers: %d on the card", n, len(pics))
		}
		var got []string
		for i, b := range pics {
			got = append(got, fmt.Sprintf("%.0fx%.0f at %.0f,%.0f", b.W, b.H, b.X+b.W/2, b.Y+b.H/2))
			for _, p := range b.corners() {
				if p.x < 24 || p.x > W-24 || p.y < under || p.y > 650 {
					t.Errorf("%d covers: %d has a corner at %.0f, %.0f", n, i, p.x, p.y)
				}
			}
			if i+1 < len(pics) {
				next := pics[i+1]
				if slices.ContainsFunc(next.corners(), func(p pt) bool { return inside(b, p) }) ||
					slices.ContainsFunc(b.corners(), func(p pt) bool { return inside(next, p) }) {
					t.Errorf("%d covers: %d and %d overlap", n, i, i+1)
				}
			}
		}
		if w, ok := want[n]; ok && !slices.Equal(got, w) {
			t.Errorf("%d covers: %q, want %q", n, got, w)
		}
	}
}

// inside is whether p is on b.
func inside(b Box, p pt) bool {
	s, c := math.Sincos(b.Deg * math.Pi / 180)
	x, y := p.x-b.X-b.W/2, p.y-b.Y-b.H/2
	return math.Abs(x*c+y*s) < b.W/2 && math.Abs(y*c-x*s) < b.H/2
}

func TestPicks(t *testing.T) {
	c := cardOf(Best)
	c.Picks = append(slices.Clone(c.Picks), c.Picks...)
	for n, w := range map[int]float64{1: 620, 2: 440, 3: 372, 4: 372, 5: 288, 6: 288, 7: 288} {
		one := c
		one.Picks = c.Picks[:n]
		d := Draw(3, 2026, one)
		if len(d.Pics) != min(n, 6) || len(d.Tags) != min(n, 6) || d.Pics[0].W != w || d.Pics[0].H != 1.5*w {
			t.Errorf("%d picks: %d covers, the first %+v", n, len(d.Pics), d.Pics[0])
		}
	}
	// Each row is in the middle of the card, its tickets evenly apart.
	rows := map[int][]string{
		1: {"540"}, 2: {"300 780"}, 3: {"324 756", "540"}, 4: {"324 756", "324 756"},
		5: {"224 540 856", "382 698"}, 6: {"224 540 856", "224 540 856"},
	}
	for n, want := range rows {
		c := c
		c.Picks = c.Picks[:n]
		var got []string
		y := -1.0
		for _, b := range Draw(3, 2026, c).Pics {
			mid := fmt.Sprintf("%.0f", b.X+b.W/2)
			if b.Y != y {
				got, y = append(got, mid), b.Y
				continue
			}
			got[len(got)-1] += " " + mid
		}
		if !slices.Equal(got, want) {
			t.Errorf("%d picks: rows at %q, want %q", n, got, want)
		}
	}
	c.Picks = []Pick{{Type: "Movie", Title: "Fog"}}
	if d := Draw(3, 2026, c); len(d.Tags) != 0 {
		t.Errorf("a pick with no score has %+v", d.Tags)
	}
}

// Rings are as many as times together, up to what shows at their size.
func TestRings(t *testing.T) {
	for n, want := range map[int]int{0: 1, 1: 1, 2: 2, 23: 23, 41: 40, 500: 40} {
		a := &art{p: sky}
		a.rings(500, 500, 390, n, a.others()[0])
		if got := len(a.groups) - 1; got != want { // the shadow
			t.Errorf("%d times: %d rings, want %d", n, got, want)
		}
		if s := a.groups[0].shapes[0].fill; s.A == 0 || s.A == 255 {
			t.Errorf("the shadow hides what it falls on: %v", s)
		}
	}
}

// The calendar is navy from the first finish to the last, and a single
// one is a day on it.
func TestBookendsSpan(t *testing.T) {
	c := cardOf(Bookends)
	span := func() float64 {
		for _, g := range Draw(3, 2026, c).groups {
			if g.shapes[0].fill == marked {
				x0, _, x1, _ := bounds(g.shapes[0].d)
				return x1 - x0
			}
		}
		return 0
	}
	if got := span(); math.Abs(got-0.79*W) > 1e-6 {
		t.Errorf("from 0.18 to 0.97 is %v wide", got)
	}
	if d := Draw(3, 2026, c); len(d.Pics) != 2 {
		t.Errorf("%d covers", len(d.Pics))
	}
	c.Ends = c.Ends[:1]
	if got := span(); got != 10 {
		t.Errorf("one day is %v wide", got)
	}
	if d := Draw(3, 2026, c); len(d.Pics) != 1 {
		t.Errorf("%d covers for one finish", len(d.Pics))
	}
}

// The page and the picture draw the same shapes: each is in the SVG, and
// on the image, under the grain, where it is on top.
func TestSVGAndImageAgree(t *testing.T) {
	c := cardOf(Scores)
	c.Scores = [10]int{0: 1, 9: 3}
	d := Draw(7, 2026, c)
	svg := string(d.SVG())
	for _, want := range []string{
		`viewBox="0 0 1080 1920"`, `aria-hidden="true"`, `focusable="false"`,
		`<g id="scores-g`, `<use href="#scores-g`,
		`<text x="1026" y="1883" font-size="42" font-weight="800" text-anchor="middle" fill="` + colorAttr(d.Ink) + `">10</text>`,
		`fill="` + colorAttr(marked) + `"`,
	} {
		if !strings.Contains(svg, want) {
			t.Errorf("SVG lacks %s", want)
		}
	}
	if strings.Contains(svg, "your average") {
		t.Error("the page's words are in its drawing too")
	}
	img := d.Image()
	if img.Bounds() != image.Rect(0, 0, W, H) {
		t.Fatalf("bounds %v", img.Bounds())
	}
	// the tens' stack, three tiles high, the ones' single tile, and the
	// ground over it
	for _, p := range []struct {
		x, y int
		want rgb
	}{{1026, 1300, marked}, {1026, 1000, marked}, {54, 1700, paper}, {54, 1500, d.Ground}, {500, 1700, d.Ground}} {
		if got := average(img, p.x, p.y); distance(got, p.want) > 6 {
			t.Errorf("at %d,%d got %v, want about %v", p.x, p.y, got, p.want)
		}
	}
	c = cardOf(Mix)
	c.Types = []TypeCount{{Type: "movie", N: 2, Num: "2", Name: `<films> & "more"`}}
	if svg := string(Draw(7, 2026, c).SVG()); !strings.Contains(svg, `>&lt;films&gt; &amp; &#34;more&#34;</text>`) {
		t.Errorf("a label's words aren't escaped: %s", svg)
	}
	// Best of's words have a halo in the drawing, under the page's own
	if svg := string(Draw(7, 2026, cardOf(Best)).SVG()); !strings.Contains(svg, `stroke="#191c38" stroke-width="22" stroke-linejoin="round">BEST OF 2026</text>`) {
		t.Error("Best of's title has no halo")
	}
}

// blurred is the lowest contrast against text of the image seen through
// a 9-pixel box, sampled every 4 pixels.
func blurred(img *image.RGBA, text float64) float64 {
	const r = 4
	b := img.Bounds()
	sums := make([][3]float64, (b.Dx()+1)*(b.Dy()+1)) // summed-area table
	at := func(x, y int) int { return y*(b.Dx()+1) + x }
	for y := 1; y <= b.Dy(); y++ {
		for x := 1; x <= b.Dx(); x++ {
			o := img.PixOffset(b.Min.X+x-1, b.Min.Y+y-1)
			for k := range 3 {
				sums[at(x, y)][k] = float64(img.Pix[o+k]) + sums[at(x-1, y)][k] + sums[at(x, y-1)][k] - sums[at(x-1, y-1)][k]
			}
		}
	}
	worst := math.Inf(1)
	for y := r; y < b.Dy()-r; y += 4 {
		for x := r; x < b.Dx()-r; x += 4 {
			var c [3]uint8
			for k := range 3 {
				s := sums[at(x+r+1, y+r+1)][k] - sums[at(x-r, y+r+1)][k] - sums[at(x+r+1, y-r)][k] + sums[at(x-r, y-r)][k]
				c[k] = uint8(math.Round(s / ((2*r + 1) * (2*r + 1))))
			}
			worst = math.Min(worst, contrast(text, luminance(rgb{R: c[0], G: c[1], B: c[2], A: 255})))
		}
	}
	return worst
}

// average is a 5×5 patch's mean colour: the grain averages out.
func average(img *image.RGBA, x, y int) rgb {
	var s [3]int
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			c := img.RGBAAt(x+dx, y+dy)
			s[0], s[1], s[2] = s[0]+int(c.R), s[1]+int(c.G), s[2]+int(c.B)
		}
	}
	return rgb{R: uint8(s[0] / 25), G: uint8(s[1] / 25), B: uint8(s[2] / 25), A: 255}
}

func distance(a, b rgb) float64 {
	d := func(x, y uint8) float64 { return math.Abs(float64(x) - float64(y)) }
	return math.Max(d(a.R, b.R), math.Max(d(a.G, b.G), d(a.B, b.B)))
}

func TestSpread(t *testing.T) {
	for _, c := range []struct {
		types []TypeCount
		most  int
		want  map[int]int // type index → marks
	}{
		{nil, 10, map[int]int{}},
		{[]TypeCount{{Type: "movie", N: 3}, {Type: "book", N: 2}}, 10, map[int]int{0: 3, 2: 2}},
		{[]TypeCount{{Type: "movie", N: 90}, {Type: "book", N: 9}, {Type: "game", N: 1}}, 10, map[int]int{0: 8, 2: 1, 3: 1}},
		{[]TypeCount{{Type: "movie", N: 5}, {Type: "show", N: 5}, {Type: "comic", N: -2}}, 4, map[int]int{0: 2, 1: 2}},
		{[]TypeCount{{Type: "movie", N: 2}, {Type: "show", N: 1}, {Type: "book", N: 1}}, 3, map[int]int{0: 1, 1: 1, 2: 1}},
		{[]TypeCount{{Type: "movie", N: 2}, {Type: "show", N: 1}, {Type: "book", N: 1}}, 2, map[int]int{0: 1, 1: 1, 2: 1}}, // a mark per type, over most
		{[]TypeCount{{Type: "movie", N: 3}, {Type: "book", N: 0}}, 10, map[int]int{0: 3}},
		{[]TypeCount{{Type: "movie", N: 95}, {Type: "show", N: 4}, {Type: "book", N: 1}}, 10, map[int]int{0: 8, 1: 1, 2: 1}},                              // the overshoot comes off the largest
		{[]TypeCount{{Type: "movie", N: 7}, {Type: "show", N: 7}, {Type: "book", N: 6}}, 10, map[int]int{0: 4, 1: 3, 2: 3}},                               // a tie in what's left goes to the first
		{[]TypeCount{{Type: "movie", N: 26}, {Type: "show", N: 9}}, 7, map[int]int{0: 5, 1: 2}},                                                           // the most left over, not the most marks
		{[]TypeCount{{Type: "movie", N: 50}, {Type: "show", N: 45}, {Type: "book", N: 3}, {Type: "game", N: 2}}, 10, map[int]int{0: 4, 1: 4, 2: 1, 3: 1}}, // the overshoot off the least left over
		{[]TypeCount{{Type: "movie", N: 40}, {Type: "show", N: 40}, {Type: "book", N: 10}, {Type: "game", N: 5}, {Type: "comic", N: 5}}, 10, map[int]int{0: 3, 1: 4, 2: 1, 3: 1, 4: 1}},
		{[]TypeCount{{Type: "movie", N: 3}, {Type: "show", N: 3}, {Type: "book", N: 3}, {Type: "game", N: 3}}, 6, map[int]int{0: 2, 1: 2, 2: 1, 3: 1}}, // one more mark each, not two for one
		{[]TypeCount{{Type: "movie", N: 5}, {Type: "show", N: 5}, {Type: "book", N: 1}, {Type: "game", N: 1}}, 5, map[int]int{0: 1, 1: 2, 2: 1, 3: 1}}, // no more taken back than overshot
	} {
		got := map[int]int{}
		for _, m := range spread(c.types, c.most) {
			got[m]++
		}
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("spread(%v, %d) = %v, want %v", c.types, c.most, got, c.want)
		}
	}
}

func TestLuminance(t *testing.T) {
	for _, c := range []struct {
		in   string
		want float64
	}{{"#000000", 0}, {"#ffffff", 1}, {"#050505", 5.0 / 255 / 12.92}, {"#808080", 0.2158605}, {"#0a0000", 0.2126 * 10 / 255 / 12.92}} {
		if got := luminance(hex(c.in)); math.Abs(got-c.want) > 1e-6 {
			t.Errorf("luminance(%s) = %v, want %v", c.in, got, c.want)
		}
	}
	if got := contrast(0, 1); math.Abs(got-21) > 1e-9 || contrast(1, 0) != got {
		t.Errorf("contrast(black, white) = %v", got)
	}
}

// OKLab and back is the same colour, dark ones too.
func TestOklab(t *testing.T) {
	for _, c := range []string{"#000000", "#020202", "#050a03", "#191c38", "#f6c945", "#ffffff", "#3987e5"} {
		if got := colorAttr(fromOklab(oklab(hex(c)))); got != c {
			t.Errorf("%s back as %s", c, got)
		}
	}
}

func TestTone(t *testing.T) {
	for _, c := range []struct {
		in   string
		text rgb
	}{{"#191c38", ink}, {"#ffffff", cream}, {"#808080", ink}, {"#808080", cream}, {"#f6c945", ink}} {
		got := tone(hex(c.in), 0, c.text)
		if r := contrast(luminance(c.text), luminance(got)); r < minContrast {
			t.Errorf("tone(%s) = %s at %.2f:1", c.in, colorAttr(got), r)
		}
	}
	// a colour that already passes keeps its hue and lightness
	if got := tone(hex("#f6c945"), 0, ink); colorAttr(got) != "#f6c945" {
		t.Errorf("tone moved a passing colour to %s", colorAttr(got))
	}
	// a grey text no colour keeps 5:1 against: the farthest there is
	if got := colorAttr(tone(hex("#f6c945"), 0, hex("#777777"))); got != "#000000" {
		t.Errorf("under mid grey text: %s, want black", got)
	}
	if got := colorAttr(tone(hex("#191c38"), 0, hex("#737373"))); got != "#ffffff" {
		t.Errorf("under a darker grey text: %s, want white", got)
	}
	if got := colorAttr(hex("#12ab3F")); got != "#12ab3f" {
		t.Errorf("hex = %s", got)
	}
	for _, bad := range []string{"", "#fff", "12ab3f", "#12ab3g"} {
		if got := colorAttr(hex(bad)); got != "#8f877f" {
			t.Errorf("hex(%q) = %s, want the plain grey", bad, got)
		}
	}
}

func TestGrainPNG(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("..", "web", "static", "wrapped-grain.png"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(GrainPNG(), want) {
		t.Error("internal/web/static/wrapped-grain.png is not GrainPNG(); rewrite it from GrainPNG")
	}
}

// TestGrainStrength: the page lays the PNG over its ground as a browser
// does, and gets the share image's grain: specks no stronger than
// grainAlpha, the same colour at every pixel.
func TestGrainStrength(t *testing.T) {
	tile, err := png.Decode(bytes.NewReader(GrainPNG()))
	if err != nil {
		t.Fatal(err)
	}
	ground := rgb{R: 0xf6, G: 0xc9, B: 0x45, A: 255}
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = ground.R, ground.G, ground.B, 255
	}
	grain(img)
	strongest, specks := 0, 0
	for y := range grainSize {
		for x := range grainSize {
			c := color.NRGBAModel.Convert(tile.At(x, y)).(color.NRGBA)
			strongest = max(strongest, int(c.A))
			if c.A > 0 {
				specks++
			}
			a := float64(c.A) / 255
			page := [3]float64{float64(c.R)*a + float64(ground.R)*(1-a), float64(c.G)*a + float64(ground.G)*(1-a), float64(c.B)*a + float64(ground.B)*(1-a)}
			got := img.RGBAAt(x, y)
			for k, v := range [3]uint8{got.R, got.G, got.B} {
				if math.Abs(float64(v)-page[k]) > 0.5 {
					t.Fatalf("at %d,%d the page's grain gives %.1f, the picture %d", x, y, page[k], v)
				}
			}
		}
	}
	if limit := int(math.Round(grainAlpha * 255)); strongest > limit || strongest < limit-2 {
		t.Errorf("the strongest speck is %d of 255, want about %d (grainAlpha)", strongest, limit)
	}
	if specks < grainSize*grainSize/4 {
		t.Errorf("only %d specks in the tile", specks)
	}
}

// Words shrunk past where they're set tight still fit.
func TestFit(t *testing.T) {
	const s = "Counterrevolutionaries"
	for _, width := range []float64{300, 600, 900, 1800} {
		size := fit(s, 296, width, extraBold)
		if w := wide(s, size, extraBold); w > width+1e-6 || size < 296 && w < width-1e-6 {
			t.Errorf("%v wide at %v, for %v", w, size, width)
		}
	}
}

func TestKey(t *testing.T) {
	c := cardOf(Months)
	k := Key(7, 2026, c, "names")
	for _, o := range []string{
		Key(8, 2026, c, "names"), Key(7, 2025, c, "names"), Key(7, 2026, c),
		Key(7, 2026, c, "name", "s"), Key(7, 2026, c, "", "names"), Key(7, 2026, cardOf(Mix), "names"),
	} {
		if o == k {
			t.Error("two different images share a key")
		}
	}
	c.Months[0][0].N++
	if Key(7, 2026, c, "names") == k {
		t.Error("the key misses a change to the data")
	}
	if Key(7, 2026, cardOf(Months), "names") != k {
		t.Error("the key isn't stable")
	}
}

func TestCache(t *testing.T) {
	c := NewCache(10)
	builds := 0
	get := func(key string, size int) []byte {
		data, err := c.Get(key, func() ([]byte, bool, error) {
			builds++
			return bytes.Repeat([]byte(key), size), true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	get("a", 4)
	get("b", 4)
	if c.size != 8 {
		t.Errorf("size %d, want 8", c.size)
	}
	if get("a", 4); builds != 2 {
		t.Fatalf("a hit built again: %d builds", builds)
	}
	get("c", 4) // 12 bytes: b, least recently used, goes
	if c.size != 8 {
		t.Errorf("size %d after an eviction, want 8", c.size)
	}
	if get("a", 4); builds != 3 {
		t.Errorf("a went instead of b: %d builds", builds)
	}
	if get("b", 4); builds != 4 {
		t.Errorf("b stayed: %d builds", builds)
	}
	if d := get("big", 5); len(d) != 15 { // over the budget: served, not kept
		t.Errorf("got %d bytes", len(d))
	}
	if get("big", 5); builds != 6 {
		t.Errorf("an image over the budget was kept: %d builds", builds)
	}
	if c.size > c.limit || c.size != 8 {
		t.Errorf("cache holds %d bytes", c.size)
	}
	fail := errors.New("no")
	if _, err := c.Get("x", func() ([]byte, bool, error) { return nil, true, fail }); !errors.Is(err, fail) {
		t.Errorf("err = %v", err)
	}
	data, err := c.Get("x", func() ([]byte, bool, error) { return []byte("part"), false, nil })
	if string(data) != "part" || err != nil {
		t.Errorf("a part image: %q, %v", data, err)
	}
	if _, ok := c.items["x"]; ok {
		t.Error("a failed build or a part image was kept")
	}
}

// An image exactly the budget is kept, alone; two that fill it exactly
// are both kept.
func TestCacheFull(t *testing.T) {
	c := NewCache(8)
	builds := 0
	get := func(key string, size int) {
		if _, err := c.Get(key, func() ([]byte, bool, error) { builds++; return make([]byte, size), true, nil }); err != nil {
			t.Fatal(err)
		}
	}
	get("a", 8)
	get("a", 8)
	if builds != 1 {
		t.Errorf("an image as big as the budget wasn't kept: %d builds", builds)
	}
	get("b", 4)
	get("c", 4)
	get("b", 4)
	get("c", 4)
	if builds != 3 || c.size != 8 {
		t.Errorf("two images that fill the budget: %d builds, %d bytes", builds, c.size)
	}
}

// A shape's edge pixels are drawn, partly covered, though its box
// rounds out to them.
func TestFillEdges(t *testing.T) {
	const y = 900
	img := image.NewRGBA(image.Rect(0, y, 40, y+40))
	fill(img, shape{d: poly(pt{10.5, y + 10.5}, pt{20.5, y + 10.5}, pt{20.5, y + 20.5}, pt{10.5, y + 20.5}), fill: rgb{A: 255}})
	for _, p := range []image.Point{{10, y + 15}, {20, y + 15}, {15, y + 10}, {15, y + 20}} {
		if a := img.RGBAAt(p.X, p.Y).A; a < 100 || a > 155 {
			t.Errorf("edge %v: alpha %d, want about half", p, a)
		}
	}
	if a := img.RGBAAt(15, y+15).A; a != 255 {
		t.Errorf("inside: alpha %d", a)
	}
	if a := img.RGBAAt(21, y+15).A; a != 0 {
		t.Errorf("outside: alpha %d", a)
	}
}

func TestHug(t *testing.T) {
	// a ring: its hole is too small for a disc of hugFill, and so closed
	h := newHug(H, nil, ring(540, 960, 120, 60))
	for _, c := range []struct{ x, y, want float64 }{{540, 960, 0}, {540, 840, 0}, {540, 740, 100}, {760, 960, 100}, {-4000, 0, math.Inf(1)}} {
		if got := h.at(c.x, c.y); math.Abs(got-c.want) > 12 && got != c.want {
			t.Errorf("at %v,%v: %v from it, want %v", c.x, c.y, got, c.want)
		}
	}
	// a hole with room to spare is open
	if got := newHug(H, nil, ring(540, 960, 400, 200)).at(540, 960); got < 150 {
		t.Errorf("in a wide hole: %v", got)
	}
	if got := (hug{}).at(540, 960); !math.IsInf(got, 1) {
		t.Errorf("from no words: %v", got)
	}
}

func TestScoreFill(t *testing.T) {
	for i, want := range map[int]color.NRGBA{-1: paper, 0: paper, 4: hex("#a9bfea"), 9: marked, 10: marked, 99: marked} {
		if got := scoreFill(i); got != want {
			t.Errorf("scoreFill(%d) = %v, want %v", i, got, want)
		}
	}
}

func TestFrameFit(t *testing.T) {
	pic := Frame{H: H}
	for _, c := range []struct{ in, want Frame }{
		{Frame{}, pic},
		{Frame{H: 2340, Top: 150, Foot: 90}, Frame{H: 2340, Top: 150, Foot: 90}},
		{Frame{H: 2160, Top: 150, Foot: 90}, Frame{H: 2160, Top: 150, Foot: 90}}, // just the picture's room
		{Frame{H: 2159, Top: 150, Foot: 90}, pic},
		{Frame{H: 2*H + 1}, pic},
		{Frame{H: 2 * H}, Frame{H: 2 * H}},
		{Frame{H: 2340, Top: -1}, pic},
		{Frame{H: 2340, Foot: -1}, pic},
	} {
		if got := c.in.fit(); got != c.want {
			t.Errorf("%+v.fit() = %+v, want %+v", c.in, got, c.want)
		}
	}
}

// A card as tall as a screen is the picture's layout with the room left
// over between its words: each line and picture is where the picture
// has it, moved down past the marks, and by none, a third, half, two
// thirds or all of what's left over; and the SVG is as tall.
func TestFrame(t *testing.T) {
	f := Frame{H: 2340, Top: 150, Foot: 90}
	e := f.H - f.Top - f.Foot - H
	moves := []float64{f.Top, f.Top + e/3, f.Top + e/2, f.Top + 2*e/3, f.Top + e}
	moved := func(what string, from, to float64) {
		t.Helper()
		if !slices.ContainsFunc(moves, func(m float64) bool { return math.Abs(to-from-m) < 1e-6 }) {
			t.Errorf("%s moved %.1f, want one of %v", what, to-from, moves)
		}
	}
	for name, cards := range map[string][]Card{"busy": busy(""), "sparse": sparse("")} {
		for _, c := range cards {
			pic := Draw(3, 2026, c)
			c.Frame = f
			d := Draw(3, 2026, c)
			what := name + ": " + string(c.Kind)
			if d.H != 2340 || d.Top != f.Top || d.Foot != f.Foot || pic.H != H || pic.Top != 0 || pic.Foot != 0 {
				t.Errorf("%s: %d tall, %v under the marks and %v under the bar; the picture %d, %v, %v", what, d.H, d.Top, d.Foot, pic.H, pic.Top, pic.Foot)
			}
			if !strings.Contains(string(d.SVG()), `viewBox="0 0 1080 2340"`) {
				t.Errorf("%s: the SVG isn't as tall", what)
			}
			if len(d.Words) != len(pic.Words) || len(d.Pics) != len(pic.Pics) || len(d.Tags) != len(pic.Tags) {
				t.Fatalf("%s: %d blocks, %d pictures and %d tags; the picture's %d, %d, %d", what, len(d.Words), len(d.Pics), len(d.Tags), len(pic.Words), len(pic.Pics), len(pic.Tags))
			}
			for i, b := range d.Words {
				for j, l := range b.Lines {
					p := pic.Words[i].Lines[j]
					if l.X != p.X || l.S != p.S || l.Size != p.Size {
						t.Errorf("%s: %q is %+v, the picture's %+v", what, l.S, l, p)
					}
					moved(fmt.Sprintf("%s: %q", what, l.S), p.Y, l.Y)
					if l.Y-l.Size*0.85 < f.Top || l.Y > f.H-f.Foot {
						t.Errorf("%s: %q at %.0f, under the marks or the bar", what, l.S, l.Y)
					}
				}
			}
			for i, b := range d.Pics {
				p := pic.Pics[i]
				if b.X != p.X || b.W != p.W || b.H != p.H || b.Deg != p.Deg {
					t.Errorf("%s: picture %d is %+v, the picture's %+v", what, i, b, p)
				}
				moved(fmt.Sprintf("%s: picture %d", what, i), p.Y, b.Y)
			}
			for i, g := range d.Tags {
				moved(fmt.Sprintf("%s: tag %d", what, i), pic.Tags[i].Y, g.Y)
			}
		}
	}
}

// highest is how high the topmost shape in one of fills reaches.
func highest(d Drawing, fills ...rgb) float64 {
	top := math.Inf(1)
	for _, g := range d.groups {
		at := g.at
		if len(at) == 0 {
			at = []pt{{}}
		}
		for _, s := range g.shapes {
			if slices.Contains(fills, s.fill) {
				for _, q := range at {
					_, y0, _, _ := bounds(s.d.by(q))
					top = math.Min(top, y0)
				}
			}
		}
	}
	return top
}

// paletteOf is a drawing's palette, by its ground's name.
func paletteOf(t *testing.T, d Drawing) palette {
	t.Helper()
	for _, p := range append([]palette{night}, grounds...) {
		if p.name == d.Name {
			return p
		}
	}
	t.Fatalf("no palette %q", d.Name)
	return palette{}
}

// On a card as tall as a screen the art grows into the room left over:
// the columns and the streak reach as far up under the words as on the
// picture, the other weeks' bars stand as tall over the phone's bar, and
// the rings grow with the room.
func TestFrameArt(t *testing.T) {
	f := Frame{H: 2340, Top: 150, Foot: 90}
	e := f.H - f.Top - f.Foot - H
	types := []rgb{}
	for _, typ := range typeOrder {
		types = append(types, TypeColor(typ))
	}
	for _, c := range busy("") {
		pic := Draw(3, 2026, c)
		c.Frame = f
		d := Draw(3, 2026, c)
		rose := func(what string, want float64, fills ...rgb) {
			t.Helper()
			if got := highest(d, fills...) - highest(pic, fills...); math.Abs(got-want) > 1e-6 {
				t.Errorf("%s: %s moved %.1f, want %.1f", c.Kind, what, got, want)
			}
		}
		switch c.Kind {
		case Months:
			rose("the tallest column", f.Top, types...)
		case Scores:
			rose("the tallest column", f.Top, scoreRamp[:]...)
		case Streak:
			p := paletteOf(t, d)
			rose("the streak", f.Top, marked)
			rose("the other weeks", f.Top+e, paper)
			rose("the empty weeks", f.Top+e, tone(p.ground, -0.08, p.text))
		case People:
			widths := func(d Drawing) []float64 {
				var out []float64
				for _, g := range d.groups {
					for _, s := range g.shapes {
						if s.fill == ringShadow {
							x0, _, x1, _ := bounds(s.d)
							out = append(out, x1-x0)
						}
					}
				}
				return out
			}
			a, b := widths(pic), widths(d)
			if len(a) != len(c.People) || len(b) != len(a) {
				t.Fatalf("people: %d and %d rings' shadows for %d people", len(a), len(b), len(c.People))
			}
			for i := range a {
				if want := a[i] * (1 + e/1500); math.Abs(b[i]-want) > 1e-6 {
					t.Errorf("people: ring %d %.1f wide, want %.1f", i, b[i], want)
				}
			}
		}
	}
}
