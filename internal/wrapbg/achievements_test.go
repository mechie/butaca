package wrapbg

import (
	"image"
	"math"
	"slices"
	"strings"
	"testing"
)

func peaks(ns ...int) []Peak {
	var out []Peak
	for _, n := range ns {
		out = append(out, Peak{N: n})
	}
	return out
}

// tips is each mountain's top, in the order they're drawn.
func tips(d Drawing, n int) []pt {
	var out []pt
	for _, g := range d.groups {
		for _, s := range g.shapes {
			if i := len(out); i < n && s.fill == rock[i%len(rock)] {
				out = append(out, s.d[0].pts[0])
			}
		}
	}
	return out
}

// Mountains stand as tall as their unlocks, on one scale, and clear of
// the words, the corner and the card's sides.
func TestMountains(t *testing.T) {
	t.Parallel()
	var many []int
	for i := range 90 {
		many = append(many, 2+300/(i+1))
	}
	for name, ns := range map[string][]int{"one": {1}, "some": {46, 40, 34, 27, 21, 17, 12, 9, 6}, "twelve": slices.Repeat([]int{70}, 12), "many": many} {
		for _, fig := range []string{"7", "212", "24,180"} {
			c := cardOf(Achievements)
			c.Peaks, c.Figure = peaks(ns...), fig
			d := Draw(3, 2026, c)
			at := tips(d, len(ns))
			if len(at) != len(ns) {
				t.Fatalf("%s: %d mountains for %d games", name, len(at), len(ns))
			}
			for i, q := range at {
				if q.x < 0 || q.x > W || q.y < 200 {
					t.Errorf("%s: mountain %d's top at %.0f, %.0f", name, i, q.x, q.y)
				}
				for _, x := range d.Texts() {
					x0, y0, x1, y1 := x.Box()
					if q.x > x0 && q.x < x1 && q.y > y0-20 && q.y < y1+10 {
						t.Errorf("%s, %s: mountain %d's top is on %q", name, fig, i, x.S)
					}
				}
			}
			if name == "some" {
				base := 1610.0
				for i, n := range ns {
					if a, b := (base-at[i].y)/float64(n), (base-at[0].y)/float64(ns[0]); math.Abs(a-b) > 1e-6 {
						t.Errorf("game %d: %.2f a layer, the first %.2f", i, a, b)
					}
				}
			}
		}
	}
	if d := Draw(3, 2026, Card{Kind: Achievements}); len(d.Pics) != 0 {
		t.Error("a card with nothing on it has a picture")
	}
}

// layers is how many layers of its other shade the first mountain has.
func layers(d Drawing) int {
	for _, g := range d.groups {
		if g.shapes[0].fill == tone(rock[0], 0.065, cream) {
			return strings.Count(g.shapes[0].d.svg(), "M")
		}
	}
	return 0
}

func TestLayers(t *testing.T) {
	t.Parallel()
	for n, want := range map[int]int{1: 0, 2: 1, 5: 2, 70: 35, 71: 4, 85: 4} { // every other one; past 70, one is ten
		c := cardOf(Achievements)
		c.Peaks = peaks(n)
		if got := layers(Draw(3, 2026, c)); got != want {
			t.Errorf("%d unlocks: %d paler layers, want %d", n, got, want)
		}
	}
}

// Rare unlocks are gold at the top, and the rarest's is foil when it's
// under 1%.
func TestRareLayers(t *testing.T) {
	t.Parallel()
	c := cardOf(Achievements)
	c.Peaks = []Peak{{N: 10, Rare: 2}, {N: 5, Best: true}, {N: 4}}
	for level, want := range map[int][2]int{0: {0, 0}, 1: {1, 0}, 2: {0, 2}} { // the ring's, and the peak's
		c.Rarest.Level = level
		d := Draw(3, 2026, c)
		if got := drawn(d, gold); got != 1+want[0]+want[1] { // the first peak's; one of foil's colours is gold
			t.Errorf("level %d: %d gold shapes", level, got)
		}
		if drawn(d, shine) != want[1]/2 || drawn(d, foil[2]) != want[1]/2 { // the sky's blue is only the ring's
			t.Errorf("level %d: %d pale shapes and %d blue", level, drawn(d, shine), drawn(d, foil[2]))
		}
		if got := drawn(d, foil[3]); got != want[1] {
			t.Errorf("level %d: %d foil shapes, want %d", level, got, want[1])
		}
	}
	// gold as far down as 2 of 10 go
	top, h := tips(Draw(3, 2026, c), 1)[0].y, 0.0
	for _, g := range Draw(3, 2026, c).groups {
		if g.shapes[0].fill == gold && h == 0 {
			_, y0, _, y1 := bounds(g.shapes[0].d)
			h = y1 - y0
		}
	}
	if want := (1610 - top) / 5; math.Abs(h-want) > 1e-6 {
		t.Errorf("gold is %.1f deep, want %.1f", h, want)
	}
}

// A long name shrinks and then takes a second line, and its game's too,
// with all of it over the card's foot.
func TestRarestWords(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]int{"Cast Off": 1, "The Long Road to the Light": 1, "The Very Long Road Home to the Lighthouse at the End of the World": 2,
		strings.Repeat("Interminable ", 20): 2, "": 0} {
		for game, more := range map[string]int{"Saltglass": 1, "Harbour Masters: The Complete Anniversary Edition": 2} {
			c := cardOf(Achievements)
			c.Rarest.Name, c.Rarest.Game = name, game
			d := Draw(3, 2026, c)
			last := d.Words[len(d.Words)-1]
			if last.Role != "rarest" || len(last.Lines) != 2+want+more {
				t.Errorf("%q in %q: %s in %d lines, want %d", name, game, last.Role, len(last.Lines), 2+want+more)
			}
			for i, l := range last.Lines {
				if x0, y0, x1, y1 := l.Box(); x0 < 300 || x1 > right+1 || y1 > 1880 || i > 0 && y0 < last.Lines[i-1].Y {
					t.Errorf("%q in %q: %q at %.0f, %.0f to %.0f, %.0f", name, game, l.S, x0, y0, x1, y1)
				}
			}
		}
	}
}

// A hand has a playing card per game, each over the one before it, and
// past the most, a last one face down.
func TestHand(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 2, 3, 4, 5, 14, 15, 24, 25, 36, 37, 200} {
		c := perfectCard(n)
		d := Draw(3, 2026, c)
		shown := min(n, HandMost)
		pics := shown
		if n > HandMost {
			pics--
		}
		if len(d.Pics) != pics || c.More != n-pics {
			t.Errorf("%d games: %d covers and %d more", n, len(d.Pics), c.More)
		}
		if got := drawn(d, paper); got != shown {
			t.Errorf("%d games: %d cards", n, got)
		}
		if got := drawn(d, brown); got != 2*pics {
			t.Errorf("%d games: %d medals", n, got)
		}
		if got := drawn(d, ink); got != 2*(pics-map[bool]int{true: 1}[c.Hand[0] == 0]) {
			t.Errorf("%d games: %d counts", n, got)
		}
		for i, p := range d.Pics {
			if d.Layer(i) == "" || d.DrawLayer(i) == nil {
				t.Errorf("%d games: card %d has no paper of its own", n, i)
			}
			if math.Abs(p.H-1.5*p.W) > 1e-9 || p.X < 0 || p.X+p.W/2 > W || p.Y < 640 || p.Y > H-p.H/3 {
				t.Errorf("%d games: cover %d at %+v", n, i, p)
			}
		}
		last := d.Layer(len(d.Pics))
		if (last != "") != (n > HandMost) || (d.DrawLayer(len(d.Pics)) != nil) != (n > HandMost) {
			t.Errorf("%d games: a last card face down: %t", n, last != "")
		}
		if strings.Contains(string(d.SVG()), colorAttr(brown)) {
			t.Errorf("%d games: a medal is under all the covers", n)
		}
	}
}

// Counts keep to what the next card leaves of theirs, and "+N" to the
// part of its card that's on the picture.
func TestHandCounts(t *testing.T) {
	t.Parallel()
	c := perfectCard(50)
	for i := range c.Hand {
		c.Hand[i] = 1234
	}
	d := Draw(3, 2026, c)
	var counts []rect
	for _, g := range d.groups {
		for _, s := range g.shapes {
			if s.fill == ink && g.layer > 0 {
				x0, y0, x1, y1 := bounds(s.d)
				counts = append(counts, rect{x0, y0, x1, y1})
			}
		}
	}
	for i := 0; i+2 < len(counts); i += 2 { // the upper one of each
		if a, b := counts[i], counts[i+2]; b.x0 > a.x0 && a.x1 > b.x0-20 {
			t.Errorf("count %d reaches %.0f, the next starts at %.0f", i/2, a.x1, b.x0)
		}
	}
	last := d.groups[len(d.groups)-1].shapes[0]
	if x0, _, x1, _ := bounds(last.d); last.fill != gold || x1 > W-8 || x1-x0 < 40 {
		t.Errorf("how many more: %s from %.0f to %.0f", colorAttr(last.fill), x0, x1)
	}
}

// A layer is drawn alike on the page and in the picture.
func TestDrawLayer(t *testing.T) {
	t.Parallel()
	d := Draw(3, 2026, perfectCard(1))
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	d.DrawLayer(0)(img)
	at := d.Pics[0]
	if got := img.RGBAAt(int(at.X+at.W/2), int(at.Y+at.H/2)); got != rgba(paper) {
		t.Errorf("under the cover: %v", got)
	}
	if n := strings.Count(string(d.Layer(0)), "<path"); n != 11 { // its shadow, edge and paper, and two medals
		t.Errorf("%d shapes", n)
	}
	if d.Layer(1) != "" || d.DrawLayer(1) != nil {
		t.Error("something over the last cover")
	}
}

// The achievements' ground is sky and the one after it yellow, and the
// others keep turning about them.
func TestSkyGround(t *testing.T) {
	t.Parallel()
	for user := range int64(6) {
		for place := range 9 {
			on := func(at int) string { return Draw(user, 2026, Card{Kind: Mix, Place: at, Sky: place + 1}).Name }
			if on(place) != "sky" || on(place+1) != "yellow" {
				t.Errorf("user %d, place %d: %s, then %s", user, place, on(place), on(place+1))
			}
			if place > 0 && on(place-1) != "pink" {
				t.Errorf("user %d, place %d: %s before it", user, place, on(place-1))
			}
		}
	}
}

// A shadow over other paper darkens that, and over the ground is as deep
// as the ground's own.
func TestCast(t *testing.T) {
	t.Parallel()
	for _, p := range grounds {
		a := &art{p: p}
		c := a.cast()
		on, _, _ := oklab(over(p.ground, c))
		if want, _, _ := oklab(a.shade()); math.Abs(on-want) > 0.01 {
			t.Errorf("on %s: %.3f light, its shade %.3f", p.name, on, want)
		}
		for _, f := range append(rock[:], paper, claret) {
			got := over(f, c)
			l, _, _ := oklab(got)
			if was, _, _ := oklab(f); l >= was {
				t.Errorf("on %s, over %s: %s isn't darker", p.name, colorAttr(f), colorAttr(got))
			}
		}
	}
	// a mountain's on the one behind it, a card's on the cover before it,
	// and the fifth tally mark's on the four it crosses
	tally := cardOf(Time)
	for _, c := range []Card{cardOf(Achievements), perfectCard(5), tally} {
		d := Draw(3, 2026, c)
		want := (&art{p: paletteOf(t, d)}).cast()
		if n := drawn(d, want); n < 5 {
			t.Errorf("%s: %d shadows over paper", c.Kind, n)
		}
	}
	d := Draw(3, 2026, perfectCard(5))
	if n := drawn(d, (&art{p: paletteOf(t, d)}).shade()); n > 0 {
		t.Errorf("%d of the hand's shadows are in the ground's colour", n)
	}
}
