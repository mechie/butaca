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
	"strings"
	"testing"
)

type rgb = color.NRGBA

var update = flag.Bool("update", false, "rewrite the pinned drawings in testdata/")

var (
	yearTypes = []TypeCount{{"movie", 45}, {"show", 39}, {"game", 21}, {"podcast", 16}, {"book", 13}, {"comic", 5}, {"board_game", 4}, {"live_event", 2}, {"other", 1}}
	yearPicks = []Pick{{"#2a5f9e", 10}, {"#a3471f", 9}, {"#14714f", 9}, {"#9c3a60", 8}, {"", 8}, {"#a33a39", 7}}
)

func yearMonths() [12][]TypeCount {
	var ms [12][]TypeCount
	for i, n := range []int{9, 11, 12, 4, 14, 10, 2, 7, 8, 5, 0, 6} {
		ms[i] = []TypeCount{{"movie", n / 2}, {"show", n - n/2}}
	}
	return ms
}

func yearLetters() [12]string {
	var ls [12]string
	for i, l := range strings.Split("JFMAMJJASOND", "") {
		ls[i] = l
	}
	return ls
}

// yearStarts are the weeks 2026's months start in.
func yearStarts() []int {
	return []int{0, 4, 8, 13, 17, 22, 26, 30, 35, 39, 43, 48}
}

// A year of weeks: most logged, a run of nine from week 20.
func yearWeeks() []bool {
	w := make([]bool, 53)
	for i := range w {
		w[i] = i%3 != 0 && i != 19 && i != 29 || (i >= 20 && i < 29)
	}
	return w
}

// sixtyThrees is 63 films every month.
func sixtyThrees() [12][]TypeCount {
	var ms [12][]TypeCount
	for i := range ms {
		ms[i] = []TypeCount{{"movie", 63}}
	}
	return ms
}

// cards is one card of each kind, in the story's order, with a year's
// worth of data.
func cards() []Card {
	cs := []Card{
		{Kind: Opening, Key: "year", Types: yearTypes},
		{Kind: Mix, Key: "mix", Types: yearTypes[:4], Names: []string{"45 movies", "39 shows", "21 games", "16 podcasts"}},
		{Kind: Time, Key: "time", Hours: 212},
		{Kind: Months, Key: "months", Months: yearMonths(), Busiest: 5, Letters: yearLetters()},
		{Kind: Streak, Key: "streak", Logged: yearWeeks(), From: 20, Len: 9, Span: "12 May to 13 Jul", Letters: yearLetters(), Starts: yearStarts()},
		{Kind: Scores, Key: "scores", Scores: [10]int{0, 1, 2, 4, 9, 14, 22, 18, 9, 4}},
		{Kind: People, Key: "people", People: []int{23, 11, 6}, Boxes: []Box{{140, 1180, 200, 200}, {440, 1180, 200, 200}, {740, 1180, 200, 200}}},
		{Kind: Bookends, Key: "bookends", Boxes: []Box{{120, 1010, 180, 270}, {780, 1010, 180, 270}}, Marks: []float64{0.02, 0.96}, Letters: yearLetters()},
		{Kind: Best, Key: "best", Picks: yearPicks},
		{Kind: Plain, Key: "end"},
	}
	for i := range cs {
		cs[i].Place = i
	}
	return cs
}

func cardOf(k Kind) Card {
	for _, c := range cards() {
		if c.Kind == k {
			return c
		}
	}
	panic(k)
}

// extremes are cards with too little or too much data, or data that
// would break a drawing that trusted it.
func extremes() []Card {
	var huge, empty, one [12][]TypeCount
	for i := range huge {
		huge[i] = []TypeCount{{"book", 400 + i}, {"game", 3}}
	}
	one[3] = []TypeCount{{"movie", 1}}
	all := make([]bool, 53)
	for i := range all {
		all[i] = true
	}
	return []Card{
		{Kind: Opening},
		{Kind: Opening, Types: []TypeCount{{"movie", 1}}},
		{Kind: Opening, Types: []TypeCount{{"movie", 10000}, {"show", 1}, {"book", -4}}},
		{Kind: Mix, Types: []TypeCount{{"other", 0}}},
		{Kind: Mix, Types: []TypeCount{{"show", 5000}, {"comic", 1}}, Names: []string{"5000 shows"}},
		{Kind: Mix, Types: yearTypes, Names: []string{"a"}},
		{Kind: Time},
		{Kind: Time, Hours: 1},
		{Kind: Time, Hours: 9000},
		{Kind: Months, Months: empty},
		{Kind: Months, Months: one, Busiest: 4},
		{Kind: Months, Months: huge, Busiest: 13},
		{Kind: Months, Months: yearMonths(), Busiest: -1},
		{Kind: Months, Months: yearMonths(), Busiest: 1},
		{Kind: Months, Months: yearMonths(), Busiest: 12},
		{Kind: Months, Months: sixtyThrees()}, // three titles to a tile, exactly
		{Kind: Streak},
		{Kind: Streak, Logged: all, From: 0, Len: 53, Span: "all year"},
		{Kind: Streak, Logged: make([]bool, 200), From: 60, Len: 3},
		{Kind: Streak, Logged: yearWeeks(), From: 50, Len: 9, Span: "Since 9 November, still going"},
		{Kind: Streak, Logged: yearWeeks(), From: 0, Len: 2, Span: "From 1 January to 14 January"},
		{Kind: Streak, Logged: yearWeeks(), From: 3, Len: 0, Span: "none"},
		{Kind: Streak, Logged: yearWeeks(), From: 53, Len: 2, Span: "past the end"},
		{Kind: Scores},
		{Kind: Scores, Scores: [10]int{9: 1}},
		{Kind: Scores, Scores: [10]int{5000, -3, 0, 0, 0, 0, 0, 0, 0, 1}},
		{Kind: People},
		{Kind: People, People: []int{1}},
		{Kind: People, People: []int{1000, 1, 0, 5}, Boxes: []Box{{100, 1100, 150, 150}, {400, 1100, 150, 150}}},
		{Kind: People, People: []int{0, 3}, Boxes: []Box{{100, 1100, 150, 150}, {400, 1100, 150, 150}}},
		{Kind: People, People: []int{3}, Boxes: []Box{{100, 1100, 150, 150}, {400, 1100, 150, 150}}},
		{Kind: People, People: []int{8}, Boxes: []Box{{880, 1200, 150, 150}}}, // by the right edge
		{Kind: People, People: []int{8}, Boxes: []Box{{400, 1000, 150, 150}}}, // by the top
		{Kind: People, People: []int{8}, Boxes: []Box{{400, 1520, 150, 150}}}, // by the bottom
		{Kind: People, People: []int{8}, Boxes: []Box{{40, 1200, 150, 150}}},  // by the left edge
		{Kind: Bookends},
		{Kind: Bookends, Marks: []float64{0.5}},
		{Kind: Bookends, Marks: []float64{1.4, -2}, Boxes: []Box{{100, 1000, 150, 900}}},
		{Kind: Bookends, Marks: []float64{0.2}, Boxes: []Box{{100, 1400, 150, 222}}}, // the cover's foot on the line
		{Kind: Best},
		{Kind: Best, Picks: []Pick{{"#ffffff", 0}, {"#000000", 99}, {"not a colour", 5}, {"#191c38", 3}}},
		{Kind: Best, Picks: append(append([]Pick{}, yearPicks...), yearPicks...)},
		{Kind: "nothing we know"},
	}
}

func name(c Card, i int) string { return fmt.Sprintf("%s-%d", c.Kind, i) }

// The drawings are pinned: a change to one shows up here as a diff to
// look at (go test ./internal/wrapbg -update, then look at the cards).
func TestDrawPinned(t *testing.T) {
	for _, c := range cards() {
		got := []byte(Draw(7, 2026, c).SVG())
		path := filepath.Join("testdata", string(c.Kind)+".svg")
		if *update {
			if err := os.WriteFile(path, got, 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path) // #nosec G304 -- a fixed name under testdata
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: drawing changed; if on purpose, run with -update", c.Kind)
		}
	}
}

// What a card draws follows its data; where the data leaves room, the
// user and year seed it, so two people's year cards differ.
func TestDrawSeeded(t *testing.T) {
	for _, c := range cards() {
		a := Draw(7, 2026, c).SVG()
		if b := Draw(7, 2026, c).SVG(); a != b {
			t.Errorf("%s: two draws differ", c.Kind)
		}
		seeded := c.Kind == Opening || c.Kind == Mix || c.Kind == Time || c.Kind == Months
		for _, o := range []Background{Draw(8, 2026, c), Draw(7, 2025, c)} {
			if seeded && o.SVG() == a {
				t.Errorf("%s: another user or year draws the same", c.Kind)
			}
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
		for place, c := range cards() {
			c.Place = place
			b := Draw(user, 2026, c)
			g := b.Ground
			if place > 0 && g == last {
				t.Errorf("user %d: cards %d and %d share %s", user, place-1, place, colorAttr(g))
			}
			if (g == night.ground) != (c.Kind == Opening || c.Kind == Best) {
				t.Errorf("user %d: %s card on %s", user, c.Kind, colorAttr(g))
			}
			if want := map[rgb]string{pink.ground: "pink", sky.ground: "sky", yellow.ground: "yellow", mint.ground: "mint", night.ground: "night"}[g]; b.Name != want {
				t.Errorf("user %d: %s ground named %q", user, colorAttr(g), b.Name)
			}
			if place == 1 {
				starts[g] = true
			}
			last = g
		}
		if got := Draw(user, 2026, Card{Kind: Plain, Place: -3}).Ground; got != Draw(user, 2026, Card{Kind: Plain}).Ground {
			t.Errorf("user %d: a place before the first takes %s", user, colorAttr(got))
		}
	}
	if len(starts) < 3 {
		t.Errorf("20 users start on %d grounds", len(starts))
	}
}

// The card's key seeds its shapes: two cards of a kind in one Wrapped
// differ.
func TestKeySeeds(t *testing.T) {
	c := cardOf(Opening)
	a := Draw(7, 2026, c).SVG()
	c.Key = "other"
	if b := Draw(7, 2026, c).SVG(); a == b {
		t.Error("two keys draw the same spiral")
	}
}

// No shape takes its card's ground colour, which would leave it seen only
// by its shadow.
func TestShapesUnlikeGround(t *testing.T) {
	for _, c := range cards() {
		for k := range grounds {
			c.Place = k
			b := Draw(7, 2026, c)
			for _, s := range b.shapes {
				if s.fill == b.Ground {
					t.Errorf("%s on %s: a shape in the ground's colour", c.Kind, colorAttr(b.Ground))
				}
			}
		}
	}
	if got := unlike(yellow, "#f6c945", "#f498a7"); got != hex("#f498a7") {
		t.Errorf("unlike(yellow, yellow) = %s", colorAttr(got))
	}
	if got := unlike(yellow, "#8ec5ff", "#f498a7"); got != hex("#8ec5ff") {
		t.Errorf("unlike(yellow, sky) = %s", colorAttr(got))
	}
}

// every card of cards() on every ground, and the extremes
func allCards() []Card {
	var all []Card
	for _, c := range cards() {
		for k := range grounds {
			c.Place = k
			all = append(all, c)
		}
	}
	for i, c := range extremes() {
		c.Place = i
		all = append(all, c)
	}
	return all
}

// bounds is a path's box, control points included.
func bounds(d path) (x0, y0, x1, y1 float64) {
	x0, y0, x1, y1 = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, s := range d {
		for _, q := range s.pts {
			x0, y0, x1, y1 = math.Min(x0, q.x), math.Min(y0, q.y), math.Max(x1, q.x), math.Max(y1, q.y)
		}
	}
	return
}

// labelBox is about where a label's letters land: a letter is at most
// 0.62 of the size wide, and caps rise 0.75 of it over the baseline.
func labelBox(l Label) (x0, y0, x1, y1 float64) {
	w := 0.62 * l.Size * float64(len([]rune(l.Text)))
	switch l.Anchor {
	case Middle:
		x0 = l.X - w/2
	case End:
		x0 = l.X - w
	default:
		x0 = l.X
	}
	return x0, l.Y - 0.75*l.Size, x0 + w, l.Y + 0.2*l.Size
}

// The art keeps to its band, where no words are, and its labels sit on
// the bare ground: on no shape and inside the band.
func TestArtInBand(t *testing.T) {
	for i, c := range allCards() {
		b := Draw(int64(i), 2026, c)
		if c.Kind != Best { // Best's bands run past the band's edges, clipped
			for _, s := range b.shapes {
				x0, y0, x1, y1 := bounds(s.d)
				if x0 < 0 || x1 > W || y0 < ArtTop || y1 > ArtBottom {
					t.Errorf("%s: a shape at %.0f,%.0f to %.0f,%.0f", name(c, i), x0, y0, x1, y1)
					break
				}
			}
		}
		for _, l := range b.labels {
			lx0, ly0, lx1, ly1 := labelBox(l)
			if lx0 < 0 || lx1 > W || ly0 < ArtTop || ly1 > ArtBottom {
				t.Errorf("%s: label %q leaves the band", name(c, i), l.Text)
			}
			for _, s := range b.shapes {
				if s.fill.A < 255 {
					continue // a shadow, under its shape
				}
				x0, y0, x1, y1 := bounds(s.d)
				if lx0 < x1 && x0 < lx1 && ly0 < y1 && y0 < ly1 {
					t.Errorf("%s: label %q over a shape", name(c, i), l.Text)
					break
				}
			}
		}
	}
}

// The share image is the bare ground and grain outside the band, even
// where a drawing runs past it.
func TestImageClipsToBand(t *testing.T) {
	for _, c := range cards() {
		b := Draw(7, 2026, c)
		got, bare := b.Image(), Background{Ground: b.Ground, Text: b.Text}.Image()
		for y := range H {
			if y >= ArtTop && y < ArtBottom {
				continue
			}
			o := got.PixOffset(0, y)
			if !bytes.Equal(got.Pix[o:o+4*W], bare.Pix[o:o+4*W]) {
				t.Errorf("%s: row %d is drawn on", c.Kind, y)
				break
			}
		}
	}
}

// The card's text keeps minContrast against its ground, and what the eye
// sees through the grain (the card blurred over a few pixels) keeps
// WCAG's 4.5:1 wherever words go: above the band and below it. In the
// band labels sit on the ground (TestArtInBand).
func TestContrast(t *testing.T) {
	for i, c := range allCards() {
		b := Draw(int64(i), 2026, c)
		lt := luminance(b.Text)
		if got := contrast(lt, luminance(b.Ground)); got < minContrast {
			t.Errorf("%s: ground %.2f:1", name(c, i), got)
		}
		if i%len(grounds) != 0 { // the grain is the same on every card of a ground
			continue
		}
		img := b.Image()
		for _, r := range []image.Rectangle{image.Rect(0, 0, W, ArtTop), image.Rect(0, ArtBottom, W, H)} {
			if worst := blurred(img.SubImage(r).(*image.RGBA), lt); worst < 4.5 {
				t.Errorf("%s: %.2f:1 through the grain", name(c, i), worst)
			}
		}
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

func TestImage(t *testing.T) {
	b := Draw(7, 2026, Card{Kind: Streak})
	img := b.Image()
	if img.Bounds() != image.Rect(0, 0, W, H) {
		t.Fatalf("bounds %v", img.Bounds())
	}
	// the bare ground has the grain's specks, lighter and darker
	lighter, darker := 0, 0
	for y := range 100 {
		for x := range 100 {
			c := img.RGBAAt(x, y)
			switch {
			case c.G > b.Ground.G:
				lighter++
			case c.G < b.Ground.G:
				darker++
			}
		}
	}
	if lighter < 500 || darker < 500 {
		t.Errorf("grain: %d lighter and %d darker pixels of 10000", lighter, darker)
	}
}

// The page and the share image draw the same shapes: each shape's colour
// is in the SVG, and the image has it under the grain where the shape is
// on top. The labels are SVG text in the card's text colour, and the
// share image gets them to draw.
func TestSVGAndImageAgree(t *testing.T) {
	b := Draw(7, 2026, Card{Kind: Scores, Scores: [10]int{9: 1}})
	svg := string(b.SVG())
	for _, want := range []string{
		`viewBox="0 960 1080 756"`, `aria-hidden="true"`, `focusable="false"`,
		`<text x="961.2" y="1686" font-size="41" text-anchor="middle" fill="` + colorAttr(b.Text) + `" font-weight="700">10</text>`,
		`fill="` + colorAttr(marked) + `"`,
	} {
		if !strings.Contains(svg, want) {
			t.Errorf("SVG lacks %s", want)
		}
	}
	if n := strings.Count(svg, "<path "); n != len(b.shapes) || n != 2 {
		t.Fatalf("%d paths for %d shapes", n, len(b.shapes))
	}
	if n := strings.Count(svg, "<text "); n != len(b.Labels()) || n != 10 {
		t.Fatalf("%d texts for %d labels", n, len(b.Labels()))
	}
	if l := b.Labels()[0]; l != (Label{X: 72 + 93.6/2, Y: 1686, Size: 41, Text: "1", Anchor: Middle, Bold: true}) {
		t.Errorf("first label %+v", l)
	}
	img := b.Image()
	// the ten's tile, the ground beside it, and the shadow's edge under it
	for _, p := range []struct {
		x, y int
		want rgb
	}{{961, 1602, marked}, {500, 1602, b.Ground}, {961, 1627, b.shapes[0].fill}, {W - 3, H - 3, b.Ground}} {
		if got := average(img, p.x, p.y); distance(got, p.want) > 6 {
			t.Errorf("at %d,%d got %v, want about %v", p.x, p.y, got, p.want)
		}
	}
	words := Draw(7, 2026, Card{Kind: Mix, Types: []TypeCount{{"movie", 2}}, Names: []string{`2 <films> & "more"`}}).SVG()
	if !strings.Contains(string(words), `>2 &lt;films&gt; &amp; &#34;more&#34;</text>`) {
		t.Errorf("a label's words aren't escaped: %s", words)
	}
	if strings.Contains(string(Draw(7, 2026, Card{Kind: Mix, Types: []TypeCount{{"movie", 2}}, Names: []string{""}}).SVG()), "<text") {
		t.Error("an empty label is drawn")
	}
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
		{[]TypeCount{{"movie", 3}, {"book", 2}}, 10, map[int]int{0: 3, 2: 2}},
		{[]TypeCount{{"movie", 90}, {"book", 9}, {"game", 1}}, 10, map[int]int{0: 8, 2: 1, 3: 1}},
		{[]TypeCount{{"movie", 5}, {"show", 5}, {"comic", -2}}, 4, map[int]int{0: 2, 1: 2}},
		{[]TypeCount{{"movie", 2}, {"show", 1}, {"book", 1}}, 3, map[int]int{0: 1, 1: 1, 2: 1}},
		{[]TypeCount{{"movie", 2}, {"show", 1}, {"book", 1}}, 2, map[int]int{0: 1, 1: 1, 2: 1}}, // a mark per type, over most
		{[]TypeCount{{"movie", 3}, {"book", 0}}, 10, map[int]int{0: 3}},
		{[]TypeCount{{"movie", 95}, {"show", 4}, {"book", 1}}, 10, map[int]int{0: 8, 1: 1, 2: 1}},                     // the overshoot comes off the largest
		{[]TypeCount{{"movie", 7}, {"show", 7}, {"book", 6}}, 10, map[int]int{0: 4, 1: 3, 2: 3}},                      // a tie in what's left goes to the first
		{[]TypeCount{{"movie", 26}, {"show", 9}}, 7, map[int]int{0: 5, 1: 2}},                                         // the most left over, not the most marks
		{[]TypeCount{{"movie", 50}, {"show", 45}, {"book", 3}, {"game", 2}}, 10, map[int]int{0: 4, 1: 4, 2: 1, 3: 1}}, // the overshoot off the least left over
		{[]TypeCount{{"movie", 40}, {"show", 40}, {"book", 10}, {"game", 5}, {"comic", 5}}, 10, map[int]int{0: 3, 1: 4, 2: 1, 3: 1, 4: 1}},
		{[]TypeCount{{"movie", 3}, {"show", 3}, {"book", 3}, {"game", 3}}, 6, map[int]int{0: 2, 1: 2, 2: 1, 3: 1}}, // one more mark each, not two for one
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

// Each month's initial is under the week it starts in, also where the
// strip stops early in the year (this year's, at today), and a month the
// strip doesn't reach has none.
func TestStreakLetters(t *testing.T) {
	c := Card{Kind: Streak, Logged: yearWeeks()[:31], From: 2, Len: 3, Letters: yearLetters(), Starts: yearStarts()[:8]}
	c.Starts[7] = 31 // past the strip's last week
	var got []Label
	for _, l := range Draw(7, 2026, c).Labels() {
		if l.Y == bottom {
			got = append(got, l)
		}
	}
	step := (right - left) / 31
	if len(got) != 7 {
		t.Fatalf("%d letters: %+v", len(got), got)
	}
	for m, l := range got {
		if want := left + float64(c.Starts[m])*step + step/2; math.Abs(l.X-want) > 1e-9 || l.Text != c.Letters[m] || l.Anchor != Middle {
			t.Errorf("%s at %.1f %s, want %s at %.1f", l.Text, l.X, l.Anchor, c.Letters[m], want)
		}
	}
	c.Starts = make([]int, 14)
	if n := len(Draw(7, 2026, c).Labels()); n != 12 {
		t.Errorf("%d labels for fourteen months", n)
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

func TestKey(t *testing.T) {
	c := cardOf(Months)
	k := Key(7, 2026, c, "names")
	for _, o := range []string{
		Key(8, 2026, c, "names"), Key(7, 2025, c, "names"), Key(7, 2026, c),
		Key(7, 2026, c, "nam", "es"), Key(7, 2026, cardOf(Mix), "names"),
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
		data, err := c.Get(key, func() ([]byte, error) {
			builds++
			return bytes.Repeat([]byte(key), size), nil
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
	if _, err := c.Get("x", func() ([]byte, error) { return nil, fail }); !errors.Is(err, fail) {
		t.Errorf("err = %v", err)
	}
	if _, ok := c.items["x"]; ok {
		t.Error("a failed build was kept")
	}
}

// An image exactly the budget is kept, alone; two that fill it exactly
// are both kept.
func TestCacheFull(t *testing.T) {
	c := NewCache(8)
	builds := 0
	get := func(key string, size int) {
		if _, err := c.Get(key, func() ([]byte, error) { builds++; return make([]byte, size), nil }); err != nil {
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
	const y = ArtTop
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
	// a shape across the band's top edge is drawn only inside the band
	full := image.NewRGBA(image.Rect(0, y-20, 40, y+20))
	fill(full, shape{d: poly(pt{0, y - 20}, pt{40, y - 20}, pt{40, y + 20}, pt{0, y + 20}), fill: rgb{A: 255}})
	if a, b := full.RGBAAt(5, y-1).A, full.RGBAAt(5, y).A; a != 0 || b != 255 {
		t.Errorf("across the band's edge: alpha %d above it, %d in it", a, b)
	}
}

// The drawings of cards with too little or too much data are pinned
// too, by hash (testdata/extremes.sum; rewritten by -update).
func TestExtremesPinned(t *testing.T) {
	var sum strings.Builder
	for i, c := range extremes() {
		h := sha256.Sum256([]byte(Draw(7, 2026, c).SVG()))
		fmt.Fprintf(&sum, "%s %x\n", name(c, i), h[:8])
	}
	path := filepath.Join("testdata", "extremes.sum")
	if *update {
		if err := os.WriteFile(path, []byte(sum.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path) // #nosec G304 -- a fixed name under testdata
	if err != nil {
		t.Fatal(err)
	}
	if sum.String() != string(want) {
		t.Errorf("drawings changed; if on purpose, run with -update:\n%s", sum.String())
	}
}

// Every pick of Best of shows its band, the top scores of six types
// included, and a few picks keep the widest stripes.
func TestBestBandsShow(t *testing.T) {
	tens := make([]Pick, 6)
	for i := range tens {
		tens[i] = Pick{fmt.Sprintf("#%02x4060", 0x20+0x20*i), 10}
	}
	for _, picks := range [][]Pick{yearPicks, tens, append(append([]Pick{}, tens...), tens[:4]...)} {
		var starts []float64
		for _, s := range best(picks).shapes {
			if !s.flat {
				starts = append(starts, s.d[0].pts[0].x)
			}
		}
		if len(starts) != len(picks) {
			t.Fatalf("%d bands for %d picks", len(starts), len(picks))
		}
		if last := starts[len(starts)-1]; last > W-100 {
			t.Errorf("the last of %d bands starts at %v, off the card", len(picks), last)
		}
	}
	s := best([]Pick{{"#204060", 9}, {"#404060", 9}}).shapes
	if w := s[0].d[1].pts[0].x - s[0].d[0].pts[0].x; w != 360 {
		t.Errorf("two picks: a band of 9 is %v wide, want 360", w)
	}
}

// On every light ground, each tile's and ring's colour or its edge keeps
// WCAG's 3:1 against the ground, also through the grain.
func TestEdges(t *testing.T) {
	fills := []color.NRGBA{paper, marked, hex("#f6c945"), hex("#f498a7")}
	for _, typ := range typeOrder {
		fills = append(fills, TypeColor(typ))
	}
	for _, p := range grounds {
		for _, f := range fills {
			out := path{{op: 'M', pts: []pt{{0, 0}}}}
			in := path{{op: 'M', pts: []pt{{1, 1}}}}
			got := cutPaper([]shape{{d: out, in: in, fill: f, flat: true}}, p)
			outer := got[0]
			if c := contrast(luminance(outer.fill), luminance(p.ground)); c < shapeContrast {
				t.Errorf("%s on %s: %.2f:1", colorAttr(f), p.name, c)
			}
			last := got[len(got)-1]
			switch edged := contrast(luminance(f), luminance(p.ground)) < shapeContrast; {
			case last.fill != f || outer.d.svg() != out.svg():
				t.Errorf("%s on %s: drawn as %+v", colorAttr(f), p.name, got)
			case edged && (len(got) != 2 || last.d.svg() != in.svg()):
				t.Errorf("%s on %s has no edge", colorAttr(f), p.name)
			case !edged && len(got) != 1:
				t.Errorf("%s on %s needs no edge", colorAttr(f), p.name)
			}
		}
	}
	if got := edge(paper, sky); got == edge(hex("#3987e5"), sky) || got != edge(sky.ground, sky) {
		t.Errorf("white paper's edge on sky is %s", colorAttr(got))
	}
	// through the grain, on the share image: the edge of the one's tile
	b := Draw(7, 2026, Card{Kind: Scores, Scores: [10]int{0: 1}})
	img := b.Image()
	var sum [3]int
	n := 0
	for y := 1590; y < 1612; y++ { // down the tile's left edge, clear of its corners
		for x := 88; x < 91; x++ {
			c := img.RGBAAt(x, y)
			sum[0], sum[1], sum[2], n = sum[0]+int(c.R), sum[1]+int(c.G), sum[2]+int(c.B), n+1
		}
	}
	seen := rgb{R: uint8(sum[0] / n), G: uint8(sum[1] / n), B: uint8(sum[2] / n), A: 255}
	if c := contrast(luminance(seen), luminance(b.Ground)); c < 3 {
		t.Errorf("a white tile's edge in the picture: %s, %.2f:1", colorAttr(seen), c)
	}
}

// A tile's edge is as wide all round, however it's turned, and its
// corners never round past half its short side.
func TestTile(t *testing.T) {
	var a art
	a.tile(100, 1000, 40, 60, 99, 0, 5, paper)
	s := a.shapes[0]
	for name, c := range map[string][2]path{"outer": {s.d, pill(100, 1000, 40, 60)}, "inner": {s.in, pill(105, 1005, 30, 50)}} {
		if c[0].svg() != c[1].svg() {
			t.Errorf("%s: %s, want %s", name, c[0].svg(), c[1].svg())
		}
	}
	a.tile(100, 1000, 40, 60, 3, 90, 5, paper)
	s = a.shapes[1]
	if got, want := s.d.svg(), rrect(100, 1000, 40, 60, 3).rot(pt{120, 1030}, 90).svg(); got != want {
		t.Errorf("turned: %s, want %s", got, want)
	}
	if got, want := s.in.svg(), rrect(105, 1005, 30, 50, 0).rot(pt{120, 1030}, 90).svg(); got != want {
		t.Errorf("turned, inner: %s, want %s", got, want)
	}
}

// No tile's shadow falls on the tile under it, which would hide its edge.
func TestStacksDrawnTopFirst(t *testing.T) {
	for _, shapes := range [][]shape{
		months(newRNG("x"), Card{Months: [12][]TypeCount{{{"movie", 3}}}}).shapes,
		scores([10]int{3}).shapes,
	} {
		if len(shapes) != 3 {
			t.Fatalf("%d tiles for 3 titles", len(shapes))
		}
		for i, s := range shapes[1:] {
			_, above, _, _ := bounds(shapes[i].d)
			if _, y, _, _ := bounds(s.d); y <= above {
				t.Errorf("tile %d, at %.0f, is drawn after the one under it, at %.0f", i+1, y, above)
			}
		}
	}
}
