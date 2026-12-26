package wrapbg

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// playedCard is hours over 2 games a step: one new, one played before,
// and from the second step what's left as others of either kind.
func playedCard(hours, step int) Card {
	c := Card{Kind: Played, Key: "played", Kicker: "Time played", Figure: grouped(hours), Line: "hours playing", Notes: []string{"11 days in a row in March"}}
	names := []string{"Endless Pastures", "Lantern Market", "Tidebound", "Copper Canyon Line"}
	left := hours
	for i := range min(2*step, len(names)) {
		n := max(1, left/2)
		r := Run{N: n, Num: fmt.Sprint(n, "h"), Name: names[i]}
		if i%2 == 1 {
			r.Again = "Played before"
		}
		c.Runs = append(c.Runs, r)
		left -= n
	}
	if step > 1 {
		c.Runs = append(c.Runs, Run{N: left - left/3, Num: fmt.Sprint(left-left/3, "h"), Name: "5 more games", Rest: true},
			Run{N: max(1, left/3), Num: fmt.Sprint(max(1, left/3), "h"), Name: "3 more games", Rest: true, Again: "Played before"})
	}
	return c
}

// albumCard has covers in the first n months.
func albumCard(n int) Card {
	c := Card{Kind: Album, Key: "album", Head: []string{"Game of", "the month"}}
	for i, m := range []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"} {
		c.Slots = append(c.Slots, Slot{Month: m, Full: i < n})
	}
	return c
}

// comebackCard is a game back after months, the years among them whole
// from step 2.
func comebackCard(months, step int) Card {
	c := Card{Kind: Comeback, Key: "comeback", Kicker: "Welcome back", Figure: fmt.Sprint(months), Line: "months apart", Unit: "Orbit Gardener", Notes: []string{"Back in June", "17h since"}}
	if step == 1 {
		months = min(months, 23)
	}
	for m := range months {
		switch {
		case step == 1 || m < 7 || m >= months-months%12-5+7:
			c.Leaves = append(c.Leaves, Leaf{Name: string("JFMAMJJASOND"[m%12])})
		case m%12 == 7:
			c.Leaves = append(c.Leaves, Leaf{Name: fmt.Sprint(1990 + m/12), Year: true})
		}
	}
	return c
}

func laid(c Card) *art {
	f := c.Frame.fit()
	return &art{p: mint, r: newRNG("a"), page: true, h: f.H, lead: f.Top, foot: f.Foot, e: f.H - f.Top - f.Foot - H}
}

func TestStripeHours(t *testing.T) {
	for n, want := range map[int]int{0: 1, 750: 1, 751: 5, 3750: 5, 3751: 10, 7500: 10, 7501: 25, 18750: 25, 18751: 50, 37500: 50, 37501: 100, 90000: 100} {
		if got := stripeHours(n); got != want {
			t.Errorf("%d hours: %d a stripe, want %d", n, got, want)
		}
	}
}

// The snake stays between its words and its key, and on the card, its
// folds don't lie on each other, and its head joins the body all along
// its end, whatever its length.
func TestSnakeFits(t *testing.T) {
	const top, bottom = 760.0, 1310.0
	for n := 1; n <= mostStripes; n++ {
		s := lay(n, top, bottom)
		if s.folds < 1 || s.unit <= 0 || s.deep < 20 {
			t.Fatalf("%d: %+v", n, s)
		}
		if _, end := s.fold(s.folds - 1); end < float64(n)*s.unit-1e-6 {
			t.Errorf("%d: %.0f of streamer in folds for %.0f", n, float64(n)*s.unit, end)
		}
		if s.folds > 1 && s.fall < s.deep*0.95 {
			t.Errorf("%d: folds %.0f deep fall by %.0f", n, s.deep, s.fall)
		}
		_, y0, _, y1 := bounds(s.strip(0, 0, s.head, 0))
		if last := s.strip(s.folds-1, 0, 0, 0); s.folds > 1 {
			_, _, _, y1 = bounds(last)
		}
		if y0 < top || y1 > bottom {
			t.Errorf("%d: from %.0f to %.0f", n, y0, y1)
		}
		nk := s.neck(ink)
		hx0, hy0, hx1, _ := bounds(nk.head())
		apple := nk.at(2.88+0.72*1.12, 0.12)
		if hy0 < top-10 || math.Max(hx1, apple.x) > W-20 {
			t.Errorf("%d: the head from %.0f, to %.0f and its apple to %.0f", n, hy0, hx1, apple.x)
		}
		if end := s.from + s.head; hx0 >= end || nk.up != (pt{end - 3, s.cut(0, -1, end-3)}) || nk.down != (pt{end - 3, s.cut(0, 1, end-3)}) {
			t.Errorf("%d: the head starts at %.0f, the neck ends at %.0f", n, hx0, end)
		}
	}
}

// Each hour is a stripe, till there are too many.
func TestSnakeStripes(t *testing.T) {
	for _, c := range []struct {
		runs []Run
		want float64 // stripes
	}{
		{[]Run{{N: 1}}, 1}, {[]Run{{N: 7}, {N: 4}}, 11}, {[]Run{{N: 749}, {N: 1}}, 750}, {[]Run{{N: 748}, {N: 3}}, 151}, {nil, 0},
	} {
		a := laid(Card{})
		a.snake(c.runs, 760, 1310)
		long := 0.0 // of the first run's paper
		var s streamer
		if c.want > 0 {
			s = lay(int(c.want), 760, 1310)
		}
		for _, g := range a.groups {
			for _, f := range []rgb{snake[0], back(snake[0])} {
				if g.shapes[0].fill == f {
					if x0, y0, x1, y1 := bounds(g.shapes[0].d); y1-y0 < 2.3*s.deep && x1-x0 > 0 {
						long += x1 - x0
					}
				}
			}
		}
		if (len(a.groups) == 0) != (c.want == 0) {
			t.Errorf("%v: %d groups", c.runs, len(a.groups))
		}
		if c.want == 0 {
			continue
		}
		per := 1.0
		if c.want == 151 {
			per = 5
		}
		if least := math.Round(float64(c.runs[0].N)/per) * s.unit; long < least {
			t.Errorf("%v: %.0f of the first game, want %.0f", c.runs, long, least)
		}
	}
}

// A game played before has the loop beside its name, and says so.
func TestRunsAgain(t *testing.T) {
	long := "Counterrevolutionaries of Llanfairpwllgwyngyll and the Sea"
	c := Card{Kind: Played, Runs: []Run{{N: 3, Num: "3h", Name: long}, {N: 2, Num: "2h", Name: long, Again: "Played before"}, {N: 1, Num: "1h", Name: "Saltglass", Again: "Played before"}}}
	d := Draw(1, 2026, c)
	var said []string
	for _, b := range d.Words {
		if !strings.HasPrefix(b.Role, "run") {
			continue
		}
		said = append(said, b.Said)
		name, num := b.Lines[0], b.Lines[1]
		_, _, x1, _ := name.Box()
		n0, _, _, _ := num.Box()
		if b.Said == "" && x1 > n0-20 {
			t.Errorf("%q runs into %q", name.S, num.S)
		}
		if b.Said == "" {
			continue
		}
		found := false
		for _, g := range d.groups {
			for _, s := range g.shapes {
				l0, y0, l1, y1 := bounds(s.d)
				found = found || s.fill == d.Ink && l0 >= x1 && l1 < n0 && y0 > name.Y-name.Size && y1 < name.Y+6
			}
		}
		if !found {
			t.Errorf("no loop between %q and %q", name.S, num.S)
		}
	}
	if fmt.Sprint(said) != "[ Played before Played before]" {
		t.Errorf("said %q", said)
	}
}

func TestRunFill(t *testing.T) {
	for _, c := range []struct {
		r    Run
		i    int
		want rgb
	}{{Run{}, 0, snake[0]}, {Run{Again: "x"}, 3, snake[3]}, {Run{Rest: true}, 4, paper}, {Run{Rest: true, Again: "x"}, 4, kraft}} {
		if got := c.r.fill(c.i); got != c.want {
			t.Errorf("%+v: %v", c.r, got)
		}
	}
}

// The album has a cover where a month has a game, and that month's own
// motif where it has none; its page clears the title and the foot.
func TestAlbum(t *testing.T) {
	for _, f := range []Frame{{}, {H: 2340, Top: 150, Foot: 90}} {
		c := albumCard(12)
		c.Slots[4].Full, c.Frame = false, f
		d := Draw(1, 2026, c)
		if len(d.Pics) != 11 {
			t.Fatalf("%d pictures", len(d.Pics))
		}
		_, _, _, title := d.Words[0].Lines[1].Box()
		for i, p := range d.Pics {
			for j, q := range d.Pics[:i] {
				if p.X < q.X+q.W && q.X < p.X+p.W && p.Y < q.Y+q.H && q.Y < p.Y+p.H {
					t.Errorf("covers %d and %d lie on each other", i, j)
				}
			}
			if p.X < 44 || p.X+p.W > W-44 || p.Y < title || p.Y+p.H > float64(d.H)-d.Foot-50 {
				t.Errorf("cover %d is off the page: %+v", i, p)
			}
		}
	}
	seen := map[string]int{}
	for m := range 12 {
		s := motif(m).svg()
		if n, ok := seen[s]; ok {
			t.Errorf("months %d and %d share a motif", n, m)
		}
		seen[s] = m
		if x0, y0, x1, y1 := bounds(motif(m)); x0 < -1.25 || y0 < -1.25 || x1 > 1.25 || y1 > 1.25 {
			t.Errorf("month %d's reaches %.2f,%.2f to %.2f,%.2f", m, x0, y0, x1, y1)
		}
	}
}

// Every leaf shows between the words and the cover, however many.
func TestLeaves(t *testing.T) {
	const top, bottom = 700.0, 1234.0
	for n := 0; n <= 90; n++ {
		a := laid(Card{})
		list := make([]Leaf, n)
		for i := range list {
			if list[i] = (Leaf{Name: "M"}); i%3 == 0 {
				list[i] = Leaf{Name: "2024", Year: true}
			}
		}
		a.leaves(list, top, bottom)
		bands := 0
		var at []pt
		for _, g := range a.groups {
			s := g.shapes[0]
			if s.fill == claret || s.fill == marked {
				bands++
			}
			if s.fill != ink {
				continue
			}
			x0, y0, x1, y1 := bounds(s.d)
			at = append(at, pt{(x0 + x1) / 2, (y0 + y1) / 2})
			if x0 < 0 || x1 > W || y0 < top || y1 > bottom {
				t.Errorf("%d leaves: a name at %.0f,%.0f to %.0f,%.0f", n, x0, y0, x1, y1)
			}
		}
		if pads := (n + 2) / 3; bands != n+11*pads || len(at) != n {
			t.Errorf("%d leaves: %d pages, %d names", n, bands, len(at))
		}
		for i, p := range at {
			for _, q := range at[:i] {
				if math.Hypot(p.x-q.x, p.y-q.y) < 30 {
					t.Errorf("%d leaves: two at %.0f,%.0f", n, p.x, p.y)
				}
			}
		}
	}
}

func TestComebackWords(t *testing.T) {
	for _, title := range []string{"Saltglass", "The Extraordinarily Long Voyage of Captain Wolfeschlegelstein", "Counterrevolutionaries of Llanfairpwllgwyngyll and the Sea, Being an Account in Four Parts with Maps"} {
		c := comebackCard(14, 1)
		c.Unit = title
		d := Draw(1, 2026, c)
		for _, b := range d.Words {
			for _, l := range b.Lines {
				if x0, _, x1, y1 := l.Box(); x0 < left-20 || x1 > right+1 || y1 > H {
					t.Errorf("%q from %.0f to %.0f, %.0f down", l.S, x0, x1, y1)
				}
				if b.Role == "game" && l.X < d.Pics[0].X+d.Pics[0].W {
					t.Errorf("%q on the cover", l.S)
				}
			}
		}
		if n := len(d.Words[3].Lines); n > 4 {
			t.Errorf("%q in %d lines", title, n)
		}
	}
}
