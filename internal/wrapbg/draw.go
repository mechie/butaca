package wrapbg

import (
	"image/color"
	"math"
	"strconv"
)

// spread lays a card's titles out as marks, one per title, each mark
// holding its title's type index. Past most marks each mark stands for
// several titles, shared out by largest remainder, so every type that
// has titles keeps at least one mark.
func spread(types []TypeCount, most int) []int {
	total := 0
	for _, t := range types {
		total += max(t.N, 0)
	}
	if total == 0 {
		return nil
	}
	n := min(total, most)
	counts := make([]int, len(types))
	rest := make([]float64, len(types))
	used := 0
	for i, t := range types {
		if t.N <= 0 {
			continue
		}
		exact := float64(t.N) * float64(n) / float64(total)
		counts[i] = max(1, int(exact))
		rest[i] = exact - float64(int(exact))
		used += counts[i]
	}
	// the one mark every type keeps can overshoot: take back from the
	// types rounded up the most
	for used > n { //nomutant:conditionals-boundary at n, a mark taken is given back to the same type (its rest is 2)
		cut := -1
		for i := range types {
			if counts[i] > 1 && (cut < 0 || rest[i] < rest[cut]) {
				cut = i
			}
		}
		if cut < 0 {
			break // more types than marks: each keeps its one
		}
		counts[cut]--
		rest[cut] = 2
		used--
	}
	for used < n {
		best := -1
		for i := range types {
			if types[i].N > 0 && (best < 0 || rest[i] > rest[best]) { //nomutant:conditionals-boundary a type with none has rest 0, and while a mark is owed some type's rest is above 0
				best = i
			}
		}
		counts[best]++
		rest[best] = -1
		used++
	}
	var out []int
	for i, t := range types {
		for range counts[i] {
			out = append(out, typeIndex(t.Type))
		}
	}
	return out
}

func shuffle(r *rng, s []int) {
	for i := len(s) - 1; i > 0; i-- {
		j := r.intn(i + 1)
		s[i], s[j] = s[j], s[i]
	}
}

// glyph is a type's mark, about r in radius, turned rot degrees.
func glyph(t int, x, y, r, rot float64) path {
	c := pt{x, y}
	switch t {
	case 0: // film: a disc
		return circle(x, y, r)
	case 1: // show: a rounded square
		return rrect(x-r*0.9, y-r*0.9, r*1.8, r*1.8, r*0.35).rot(c, rot)
	case 2: // book: a triangle
		return poly(pt{x, y - r*1.1}, pt{x + r, y + r*0.75}, pt{x - r, y + r*0.75}).rot(c, rot)
	case 3: // game: a ring
		return ring(x, y, r, r*0.42)
	case 4: // comic: a diamond
		return poly(pt{x, y - r*1.15}, pt{x + r*1.15, y}, pt{x, y + r*1.15}, pt{x - r*1.15, y})
	case 5: // podcast: a half disc
		return halfDisc(x, y+r*0.3, r*1.1).rot(c, rot)
	case 6: // board game: a sparkle
		return sparkle(x, y, r*1.3)
	case 7: // live event: a hexagon
		var ps []pt
		for k := range 6 {
			a := (float64(k)*60 + rot) * math.Pi / 180
			ps = append(ps, pt{x + r*1.05*math.Cos(a), y + r*1.05*math.Sin(a)})
		}
		return poly(ps...)
	}
	return circle(x, y, r*0.8)
}

var typeOrder = []string{"movie", "show", "book", "game", "comic", "podcast", "board_game", "live_event", "other"}

// art is what a card draws in its band: shapes, back to front, and labels.
type art struct {
	shapes []shape
	labels []Label
}

func (a *art) add(d path, fill color.NRGBA) { a.shapes = append(a.shapes, shape{d: d, fill: fill}) }

func (a *art) flat(d path, fill color.NRGBA) {
	a.shapes = append(a.shapes, shape{d: d, fill: fill, flat: true})
}

// tile is a rectangle of paper with corners rounded by r, turned deg
// degrees, with an edge w wide where its colour is close to the ground's.
func (a *art) tile(x, y, w, h, r, deg, edge float64, fill color.NRGBA) {
	c := pt{x + w/2, y + h/2}
	a.shapes = append(a.shapes, shape{
		d:    rrect(x, y, w, h, r).rot(c, deg),
		in:   rrect(x+edge, y+edge, w-2*edge, h-2*edge, math.Max(r-edge, 0)).rot(c, deg),
		fill: fill,
	})
}

// label puts text in the art, at least minText in size.
func (a *art) label(x, y, size float64, text string, anchor Anchor, bold bool) {
	if text != "" {
		a.labels = append(a.labels, Label{X: x, Y: y, Size: math.Max(size, minText), Text: text, Anchor: anchor, Bold: bold})
	}
}

// The art's inner box: the band less a margin.
const (
	left   = 72.0
	right  = W - 72.0
	top    = ArtTop + 40.0
	bottom = ArtBottom - 30.0
)

var (
	paper  = hex("#fff8ec") // white paper, for marks that aren't a type's
	marked = hex("#191c38") // navy paper, for what the card's words point at
	letter = minText        // month initials and score numbers
)

// edgeWidth is how wide a shape's edge is; the streak's thin bars have
// a thinner one.
const edgeWidth, thinEdge = 5.0, 4.0

// minText is the art's smallest text: 12px where the card is narrowest,
// 320px on a 320px phone, as the page draws the art at the card's scale.
const minText = 41.0

// opening: a glyph per title in a sunflower spiral, coloured by type.
func opening(r *rng, types []TypeCount) art {
	marks := spread(types, 300)
	shuffle(r, marks)
	var a art
	if len(marks) == 0 {
		return a
	}
	const rad = (bottom - top) / 2
	step := math.Min(66, rad/math.Sqrt(float64(len(marks))))
	cx, cy := W/2.0, (top+bottom)/2
	golden := math.Pi * (3 - math.Sqrt(5))
	for i, t := range marks {
		d := step * math.Sqrt(float64(i)+0.5)
		th := float64(i) * golden
		a.add(glyph(t, cx+d*math.Cos(th), cy+d*math.Sin(th), math.Max(step*0.42, 7), r.between(0, 360)), TypeColor(typeOrder[t]))
	}
	return a
}

// mix: a bar of tiles per type, a tile per title, its label after it.
func mix(r *rng, types []TypeCount, names []string) art {
	var a art
	var rows []int
	most := 0
	for i, t := range types {
		if t.N > 0 {
			rows = append(rows, i)
			most = max(most, t.N)
		}
	}
	if len(rows) == 0 {
		return a
	}
	rh := math.Min(130, (bottom-top)/float64(len(rows)))
	tile, gap := rh*0.62, rh*0.16
	fit := max(1, int((right-left-400)/(tile+gap))) // leave room for the label
	per := (most + fit - 1) / fit                   // titles per tile
	y := (top+bottom)/2 - rh*float64(len(rows))/2
	for _, i := range rows {
		t := types[i]
		col := TypeColor(t.Type)
		n := (t.N + per - 1) / per
		x := left
		cy := y + rh/2
		for range n {
			a.tile(x, cy-tile/2, tile, tile, tile*0.22, r.between(-4, 4), edgeWidth, col)
			x += tile + gap
		}
		if i < len(names) {
			a.label(x+gap, cy+rh*0.15, rh*0.4, names[i], Start, true)
		}
		y += rh
	}
	return a
}

// tally: the hours as tally marks, four strokes and a fifth across, up to
// twelve bundles; past sixty hours each stroke stands for more than one.
func tally(r *rng, hours int) art {
	var a art
	if hours <= 0 {
		return a
	}
	per := (hours + 59) / 60
	strokes := (hours + per - 1) / per
	bundles := (strokes + 4) / 5
	const cols = 3
	rows := (bundles + cols - 1) / cols
	cw, ch := (right-left)/cols, 170.0 // twelve bundles are four rows, which fit
	y0 := (top+bottom)/2 - ch*float64(rows)/2
	sw, sh := cw*0.1, ch*0.78
	cross := TypeColor("movie")
	for b := range bundles {
		n := min(5, strokes-5*b)
		x := left + float64(b%cols)*cw + cw*0.14
		y := y0 + float64(b/cols)*ch + (ch-sh)/2
		for k := range min(n, 4) {
			sx := x + float64(k)*cw*0.18
			a.tile(sx, y, sw, sh, sw, r.between(-3, 3), edgeWidth, paper)
		}
		if n == 5 {
			c := pt{x + cw*0.32, y + sh/2}
			a.tile(c.x-cw*0.4, c.y-sw/2, cw*0.8, sw, sw, -24+r.between(-3, 3), edgeWidth, cross)
		}
	}
	return a
}

// months: each month a column of tiles, one per finish, coloured by type,
// over the month's initial; the busiest month has a marker over it.
func months(r *rng, c Card) art {
	var a art
	most := 0
	for _, m := range c.Months {
		n := 0
		for _, t := range m {
			n += max(t.N, 0)
		}
		most = max(most, n)
	}
	if most == 0 {
		return a
	}
	cw := (right - left) / 12
	base := bottom - letter - 24
	unit := (base - top - 50) / float64(most)
	per := max(1, int(math.Ceil(26/unit))) // titles per tile, so a tile stays 26 tall
	unit *= float64(per)
	tops := [12]float64{}
	for i, m := range c.Months {
		n := 0
		for _, t := range m {
			n += max(t.N, 0)
		}
		marks := spread(m, (n+per-1)/per)
		shuffle(r, marks)
		x := left + float64(i)*cw
		tops[i] = base - unit*float64(len(marks))
		for k := len(marks) - 1; k >= 0; k-- { // top first, so no shadow falls on the tile under it
			t, y := marks[k], base-unit*float64(k+1)
			const g = 6 // unit is at least 26
			a.tile(x+cw*0.12, y+g/2, cw*0.76, unit-g, math.Min(10, unit/3), 0, edgeWidth, TypeColor(typeOrder[t]))
		}
		a.label(x+cw/2, bottom, letter, c.Letters[i], Middle, true)
	}
	if c.Busiest >= 1 && c.Busiest <= 12 {
		x := left + (float64(c.Busiest)-0.5)*cw
		y := tops[c.Busiest-1] - 22
		a.add(poly(pt{x - 16, y - 22}, pt{x + 16, y - 22}, pt{x, y}), marked)
	}
	return a
}

// streak: the year as a strip, a bar per week: weeks with something
// logged stand up, the longest streak's are navy, bracketed under its
// dates; each month's initial is under the week it starts in.
func streak(c Card, p palette) art {
	var a art
	weeks := min(len(c.Logged), 54)
	if weeks == 0 {
		return a
	}
	step := (right - left) / float64(weeks)
	bw, qw := step*0.94, step*0.62 // a week's bar, and a quiet week's
	base := bottom - letter - 24
	tall, low := 300.0, 26.0
	quiet := tone(p.ground, -0.06, p.text)
	for i := range weeks {
		x := left + float64(i)*step + (step-bw)/2
		switch {
		case i >= c.From && i < c.From+c.Len:
			a.tile(x, base-tall, bw, tall, 6, 0, thinEdge, marked)
		case c.Logged[i]:
			a.tile(x, base-tall*0.72, bw, tall*0.72, 6, 0, thinEdge, paper)
		default:
			a.flat(pill(x+(bw-qw)/2, base-low, qw, low), quiet)
		}
	}
	if c.Len > 0 && c.From < weeks {
		x0 := left + float64(c.From)*step
		x1 := left + float64(min(c.From+c.Len, weeks))*step
		y := base - tall - 28
		a.flat(rrect(x0, y, x1-x0, 6, 3), marked)
		a.flat(rrect(x0, y, 6, 20, 3), marked)
		a.flat(rrect(x1-6, y, 6, 20, 3), marked)
		// over the bracket's middle, or flush with the art's edge where
		// it would run past it (a letter is at most 0.62 of the size wide)
		x, anchor := (x0+x1)/2, Middle
		half := 0.31 * minText * float64(len([]rune(c.Span)))
		switch {
		case x+half > right: //nomutant:conditionals-boundary flush, both anchors put the words in the same place
			x, anchor = right, End
		case x-half < left: //nomutant:conditionals-boundary flush, both anchors put the words in the same place
			x, anchor = left, Start
		}
		a.label(x, y-20, minText, c.Span, anchor, true)
	}
	for m, w := range c.Starts[:min(len(c.Starts), 12)] {
		if w >= 0 && w < weeks {
			a.label(left+float64(w)*step+step/2, bottom, letter, c.Letters[m], Middle, true)
		}
	}
	return a
}

// scores: a column of tiles per score, 1 to 10, a tile per title, the
// nines and tens navy; the scores run below.
func scores(counts [10]int) art {
	var a art
	most := 0
	for _, n := range counts {
		most = max(most, n)
	}
	if most == 0 {
		return a
	}
	cw := (right - left) / 10
	base := bottom - letter - 24
	unit := math.Min(60, (base-top)/float64(most))
	per := max(1, int(math.Ceil(22/unit)))
	unit *= float64(per)
	for i, n := range counts {
		x := left + float64(i)*cw
		col := paper
		if i >= 8 {
			col = marked
		}
		for k := (max(n, 0) + per - 1) / per; k > 0; k-- { // top first, as the months
			y := base - unit*float64(k)
			g := math.Min(8, unit/4)
			a.tile(x+cw*0.16, y+g/2, cw*0.68, unit-g, math.Min(10, unit/3), 0, edgeWidth, col)
		}
		a.label(x+cw/2, bottom, letter, strconv.Itoa(i+1), Middle, true)
	}
	return a
}

// people: rings round each person's photo, one per time together, up to
// eight and as many as there's room for in the band and short of the
// next photo.
func people(times []int, boxes []Box, p palette) art {
	var a art
	cols := []color.NRGBA{paper, unlike(p, "#f6c945", "#f498a7")}
	for i, b := range boxes {
		if i >= len(times) || times[i] <= 0 {
			continue
		}
		cx, cy := b.X+b.W/2, b.Y+b.H/2
		r0 := math.Max(b.W, b.H) / 2
		room := math.Min(math.Min(cx, W-cx), math.Min(cy-ArtTop, ArtBottom-cy))
		for j, o := range boxes { // half way to the next photo, so rings don't cross
			if j != i {
				room = math.Min(room, math.Hypot(o.X+o.W/2-cx, o.Y+o.H/2-cy)/2)
			}
		}
		room -= r0
		for k := min(times[i], 8, int(room/16)); k >= 1; k-- {
			r := r0 + float64(k)*16
			a.shapes = append(a.shapes, shape{d: circle(cx, cy, r), in: circle(cx, cy, r-edgeWidth), fill: cols[k%2], flat: true})
		}
		a.add(circle(cx, cy, r0+2), cols[0])
	}
	return a
}

// coverWords is the room under a cover for its words, a kicker and two
// lines of caption on the share image (storycard), which no stem
// crosses.
const coverWords = 160

// bookends: the year as a line under the covers, the stretch between the
// first and latest finishes navy, a stem up from each to under its
// cover's words.
func bookends(c Card) art {
	var a art
	y := bottom - letter - 34
	a.tile(left, y-7, right-left, 14, 7, 0, thinEdge, paper)
	a.shapes[0].flat = true
	var xs []float64
	for i, m := range c.Marks {
		x := left + math.Min(math.Max(m, 0), 1)*(right-left)
		xs = append(xs, x)
		if i < len(c.Boxes) {
			b := c.Boxes[i]
			if from := b.Y + b.H + coverWords; from < y { //nomutant:conditionals-boundary at from == y the stem has no height
				a.flat(rrect(x-3, from, 6, y-from, 3), marked)
			}
		}
	}
	if len(xs) >= 2 {
		x0, x1 := math.Min(xs[0], xs[len(xs)-1]), math.Max(xs[0], xs[len(xs)-1])
		a.flat(rrect(x0, y-7, x1-x0, 14, 7), marked)
	}
	for _, x := range xs {
		a.add(circle(x, y, 16), paper)
		a.flat(ring(x, y, 16, 5), marked)
	}
	for m := range 12 {
		a.label(left+(float64(m)+0.5)*(right-left)/12, bottom, letter, c.Letters[m], Middle, true)
	}
	return a
}

// best: a diagonal band per pick in its cover's tint, as wide as its
// score, striped once per point, narrower when there are many so that
// every one shows.
func best(picks []Pick) art {
	var a art
	picks = picks[:min(len(picks), 10)]
	sum := 0
	for _, p := range picks {
		sum += min(max(p.Score, 1), 10)
	}
	if sum == 0 {
		return a
	}
	const from, gap = -300.0, 24.0
	unit := math.Min(40, (W-from-gap*float64(len(picks)-1))/float64(sum))
	x := from
	for _, p := range picks {
		n := min(max(p.Score, 1), 10)
		base := tone(hex(p.Tint), 0, cream)
		alt := tone(base, -0.035, cream)
		w := unit * float64(n)
		a.add(band(x, w), base)
		for k := 1; k < n; k += 2 {
			a.flat(band(x+float64(k)*unit, unit), alt)
		}
		x += w + gap
	}
	return a
}

// band is a stripe across the art band, leaning right.
func band(x, w float64) path {
	return poly(pt{x, ArtTop - 100}, pt{x + w, ArtTop - 100}, pt{x + w + 400, ArtBottom + 100}, pt{x + 400, ArtBottom + 100})
}

// unlike is the colour c, or else when c is the card's ground, which
// would leave the shape seen only by its shadow.
func unlike(p palette, c, alt string) color.NRGBA {
	if hex(c) == p.ground {
		return hex(alt)
	}
	return hex(c)
}

// cutPaper gives every shape a hard shadow on what lies under it, and an
// edge to a tile or a ring that would fade into the ground.
func cutPaper(s []shape, p palette) []shape {
	sh := tone(p.ground, -0.10, p.text)
	if luminance(p.text) > 0.18 { //nomutant:conditionals-boundary the texts are ink and cream, far from it
		sh = color.NRGBA{0, 0, 0, 115}
	}
	out := make([]shape, 0, 2*len(s))
	for _, x := range s {
		if !x.flat {
			out = append(out, shape{d: x.d.down(12), fill: sh})
		}
		if x.in != nil && contrast(luminance(x.fill), luminance(p.ground)) < shapeContrast { //nomutant:conditionals-boundary an exact ratio doesn't come from bytes
			out = append(out, shape{d: x.d, fill: edge(x.fill, p)})
			x.d = x.in
		}
		out = append(out, x)
	}
	return out
}

// edge is a deeper shade of a shape's colour, or of the ground's for
// white paper, that stands out from the ground.
func edge(fill color.NRGBA, p palette) color.NRGBA {
	if fill == paper {
		fill = p.ground
	}
	return toneTo(fill, 0, p.ground, shapeContrast)
}
