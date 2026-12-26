package wrapbg

import (
	"fmt"
	"image/color"
	"math"
	"strconv"

	"github.com/mechie/butaca/internal/storycard"
)

const (
	regular   = storycard.Regular
	bold      = storycard.Bold
	extraBold = storycard.ExtraBold
	start     = storycard.Left
	middle    = storycard.Center
	end       = storycard.Right
)

// capH is how tall a figure stands, as a share of its size.
const capH = 0.72

// rect is a region: two corners.
type rect struct{ x0, y0, x1, y1 float64 }

// most marks a scatter draws; past it, each stands for several titles.
const mostMarks = 3000

// scatter throws a mark per title over the card from top down, by type,
// in a sunflower spiral about its middle: as big as lets every one of
// them be on the card, close round its words but clear of them, and of
// keep.
func (a *art) scatter(types []TypeCount, top float64, words hug, keep ...rect) {
	marks := spread(types, mostMarks)
	shuffle(a.r, marks)
	if len(marks) == 0 {
		return
	}
	cx, cy := W/2.0, (top+a.h)/2
	reach := math.Hypot(W, a.h-top) / 2 //nomutant:arithmetic-base only how far to look: what's further is off the card
	golden := math.Pi * (3 - math.Sqrt(5))
	over := 1.1 // how much of a mark's radius stays on the card: all of it, or most when they're a texture
	if len(marks) > 40 {
		over = 0.7
	}
	var r float64
	var at []pt
	for step := 430.0; len(at) < len(marks); step *= 0.99 {
		r = math.Min(105, step*0.4)
		at = at[:0]
	place:
		for i := 0; len(at) < len(marks); i++ { //nomutant:conditionals-boundary a place too many goes unused
			d := step * math.Sqrt(float64(i)+0.5)
			if d > reach { //nomutant:conditionals-boundary no place is exactly there
				break
			}
			s, c := math.Sincos(float64(i) * golden)
			x, y := cx+d*c, cy+d*s
			if x < over*r || x > W-over*r || y < top+over*r || y > a.h-(over+0.3)*r { //nomutant:conditionals-boundary no place is exactly there
				continue
			}
			if words.at(x, y) < 1.3*r+12 { //nomutant:conditionals-boundary no place is exactly there; as far as a mark and its shadow reach, and a little
				continue
			}
			for _, k := range keep {
				if x > k.x0-1.1*r && x < k.x1+1.1*r && y > k.y0-1.4*r && y < k.y1+1.1*r { //nomutant:conditionals-boundary no place is exactly there
					continue place
				}
			}
			at = append(at, pt{x, y})
		}
	}
	// marks of a type turned alike are one group
	const turns = 8
	shade := a.shade()
	if a.p.text == ink {
		shade = a.edge(paper)
	}
	groups := map[int]*group{}
	var order []int
	for i, t := range marks {
		k := t*turns + a.r.intn(turns)
		g := groups[k]
		if g == nil {
			d := glyph(t, 0, 0, r, float64(k%turns)*360/turns+11)
			g = &group{shapes: []shape{{d: d.down(0.3 * r), fill: shade}, {d: d, fill: TypeColor(typeOrder[t])}}}
			groups[k] = g
			order = append(order, k)
		}
		g.at = append(g.at, at[i])
	}
	for _, k := range order {
		a.groups = append(a.groups, *groups[k])
	}
}

// opening: the headline and the total low on the card, the year's marks
// over the rest of it.
func (a *art) opening(c Card) {
	y := a.low(1300)
	var head []storycard.Text
	for i := len(c.Head) - 1; i >= 0; i-- {
		size := fit(c.Head[i], 134, inner, extraBold)
		head = append([]storycard.Text{a.text(left, y, size, c.Head[i], extraBold, start)}, head...)
		y -= 132
	}
	a.say("title", head...)
	size := fit(c.Figure, 420, inner, extraBold)
	a.say("figure", a.text(left-12, a.low(math.Min(1638, 1672-storycard.Tail(c.Figure)*size)), size, c.Figure, extraBold, start))
	size = fit(c.Line, 58, inner, bold)
	a.say("line", a.text(left, a.low(1726), size, c.Line, bold, start))
	var words []storycard.Text
	corner := circle(shareX, a.top(shareY), shareR)
	if !a.page {
		b := a.brand(c)
		words, corner = b.words, circle(b.cx, b.cy, b.size/2)
	}
	for _, b := range a.words {
		words = append(words, b.Lines...)
	}
	shapes := []path{corner}
	if c.Badge != "" {
		size := fit(c.Badge, 42, inner-60, extraBold)
		w := wide(c.Badge, size, extraBold) + 60
		badge := pill(left, a.low(1762), w, 76)
		a.flat(badge, cream)
		t := a.text(left+30, a.low(1815), size, c.Badge, extraBold, start)
		t.Color = rgba(a.p.ground)
		a.say("badge", t)
		shapes = append(shapes, badge)
	}
	a.scatter(c.Types, 0, newHug(int(a.h), words, shapes...))
}

// smallest is the least a piece of paper is drawn at by itself: under
// it, a row or a column of them is one solid piece.
const smallest = 13.0

// mix: the leading type across the card, and a row per type, a tile per
// title, with how many at its end. Every row is as many tiles deep, so
// its length is its count.
func (a *art) mix(c Card) {
	a.kicker(c.Kicker, false)
	size := fit(c.Figure, 296, inner+10, extraBold)
	y := a.top(190) + size*capH
	a.say("figure", a.text(left-8, y, size, c.Figure, extraBold, start))
	a.say("line", a.text(left, y+100, fit(c.Line, 54, inner, regular), c.Line, regular, start))
	type row struct {
		n, top, h float64
		num, name storycard.Text
		room, gap float64
		fill      color.NRGBA
	}
	var rows []row
	for _, t := range c.Types {
		if t.N > 0 {
			rows = append(rows, row{n: float64(t.N), fill: TypeColor(t.Type),
				num: storycard.Text{S: t.Num}, name: storycard.Text{S: t.Name}})
		}
	}
	if len(rows) == 0 {
		return
	}
	top, bottom := a.top(620), a.low(1870)
	rest := (bottom - top - 380) / math.Max(1, float64(len(rows)-2))
	thin := rest
	if len(rows) < 5 {
		rest = math.Min(380, (bottom-top)/float64(len(rows)))
		thin = rest
	}
	y = top
	for i := range rows {
		r := &rows[i]
		numSize, nameSize := 66.0, 46.0
		r.h = rest
		switch i {
		case 0:
			numSize, nameSize = 132, 50
		case 1:
			numSize, nameSize = 112, 50
		}
		if len(rows) >= 5 && i < 2 {
			r.h = []float64{200, 180}[i]
		}
		r.num = a.text(0, 0, numSize, r.num.S, extraBold, start)
		r.name = a.text(0, 0, nameSize, r.name.S, bold, start)
		r.gap = wide(r.num.S, numSize, extraBold) + 14
		r.room = r.gap + wide(r.name.S, nameSize, bold)
		if i < 2 { // big enough for the name to go under the number, when it has to
			r.room = math.Max(r.gap, wide(r.name.S, nameSize, bold))
		}
		r.top = y
		y += r.h
		thin = math.Min(thin, r.h)
	}
	thin -= 30
	// the deepest rows of the biggest tiles that leave each its label
	free := func(r row) float64 { return right + 30 - 24 - r.room }
	unit, deep := 0.0, 1.0
	for d := 1.0; d <= 12; d++ {
		u := thin / d
		for _, r := range rows {
			u = math.Min(u, free(r)/math.Ceil(r.n/d))
		}
		if u > unit {
			unit, deep = u, d
		}
	}
	scale := math.Inf(1)
	for _, r := range rows {
		scale = math.Min(scale, free(r)/r.n)
	}
	for _, r := range rows {
		x := r.n * scale
		if unit >= smallest { //nomutant:conditionals-boundary no row's share is exactly 13
			x = math.Ceil(r.n/deep) * unit
			gap := math.Min(10, unit*0.14)
			t := tile{w: unit - gap, h: unit - gap, r: unit * 0.2, edge: math.Min(edgeWidth, unit*0.08), drop: gap}
			y0 := r.top + (r.h-math.Min(r.n, deep)*unit)/2
			var at []pt
			var fills []color.NRGBA
			for i := range int(r.n) {
				col, line := float64(i/int(deep)), float64(i%int(deep))
				q := pt{col*unit - 8, y0 + line*unit} // a little off the card's edge, as cut by it
				if unit > 60 {                        //nomutant:conditionals-boundary no row's share is exactly 60; few and big enough to see they're laid by hand
					t.deg = a.r.between(-3, 3)
					a.tile(t, q.x, q.y, r.fill)
					continue
				}
				at, fills = append(at, q), append(fills, r.fill)
			}
			a.tiles(t, at, fills)
		} else {
			a.tile(tile{w: x + 40, h: thin, r: 14, edge: edgeWidth, drop: 10}, -40, r.top+(r.h-thin)/2, r.fill)
		}
		x += 24
		aside := x+r.gap+wide(r.name.S, r.name.Size, bold) <= right+30 //nomutant:conditionals-boundary no words are exactly that wide
		mid := r.top + r.h/2
		if aside {
			r.num.X, r.num.Y = x, mid+r.num.Size*0.35
			r.name.X, r.name.Y = x+r.gap, r.num.Y
		} else {
			r.num.X, r.num.Y = x, mid+r.num.Size*0.2
			r.name.X, r.name.Y = x+4, r.num.Y+54
		}
		a.labels = append(a.labels, r.num, r.name)
	}
}

// mostStrokes is the most tally marks drawn one for one.
const mostStrokes = 2500

// TallyScale is how many each of a tally's marks stands for: one, till
// there are too many to draw.
func TallyScale(n int) int { return max(1, (n+mostStrokes-1)/mostStrokes) }

// time: tally marks in fives from the top, what they count under them.
func (a *art) time(c Card) {
	a.kicker(c.Kicker, false)
	a.tally((c.Count+TallyScale(c.Count)-1)/TallyScale(c.Count), a.top(225), a.low(1185))
	size := fit(c.Figure, 470, inner, extraBold)
	a.say("figure", a.text(left-16, a.low(math.Min(1590, 1624-storycard.Tail(c.Figure)*size)), size, c.Figure, extraBold, start))
	a.say("line", a.text(left+4, a.low(1680), fit(c.Line, 62, inner-4, bold), c.Line, bold, start))
	notes := together(c.Notes, 42, inner-4)
	size = 42
	if len(notes) > 3 {
		size = 36
		notes = together(c.Notes, size, inner-4)
	}
	a.notes(left+4, a.low(1742), size*1.25, size, inner-4, 4, notes, start)
}

// together joins facts with dots into lines no wider than width, none
// broken across two.
func together(facts []string, size, width float64) []string {
	var out []string
	for _, f := range facts {
		if n := len(out); n > 0 && wide(out[n-1]+" · "+f, size, regular) <= width { //nomutant:conditionals-boundary no words are exactly that wide
			out[n-1] += " · " + f
			continue
		}
		out = append(out, f)
	}
	return out
}

// notes writes lines in the regular weight, at most most of them.
func (a *art) notes(x, y, lead, size, width float64, most int, lines []string, al storycard.Align) {
	var ts []storycard.Text
	for i, l := range lines[:min(len(lines), most)] {
		ts = append(ts, a.text(x, y+float64(i)*lead, fit(l, size, width, regular), l, regular, al))
	}
	a.say("notes", ts...)
}

// tally draws n marks across the card, between top and bottom.
func (a *art) tally(n int, top, bottom float64) {
	if n <= 0 { //nomutant:conditionals-boundary none draws nothing either way
		return
	}
	bundles := (n + 4) / 5
	cols := 1
	for float64((bundles+cols-1)/cols)*0.8*W/float64(cols) > bottom-top {
		cols++
	}
	cw := W / float64(cols)
	ch := cw * 0.8
	k := cw / 370
	y0 := top + (bottom-top-ch*float64((bundles+cols-1)/cols))/4
	stroke := tile{w: 42 * k, h: ch * 0.84, r: 21 * k, edge: math.Min(edgeWidth, 8*k), drop: 12 * k}
	cross := tile{w: 330 * k, h: 42 * k, r: 21 * k, edge: stroke.edge, drop: 12 * k}
	if stroke.w < 10 { //nomutant:conditionals-boundary no number of columns makes it exactly 10; too fine for a shadow
		stroke.drop, cross.drop = 0, 0
	}
	// A bundle of m marks, drawn by hand in one of a few ways.
	bundle := func(m int) []shape {
		var shadows, sheets []shape
		shade := a.shade()
		lay := func(t tile, x, y float64, fill color.NRGBA) {
			d, in := t.shape(x, y)
			if t.drop > 0 {
				shadows = append(shadows, shape{d: d.down(t.drop), fill: shade})
			}
			sheets = append(sheets, a.edged(d, in, fill)...)
		}
		for i := range min(m, 4) {
			stroke.deg = a.r.between(-3, 3)
			lay(stroke, (22+20+float64(i)*76)*k, 0, paper)
		}
		out := append(shadows, sheets...)
		if m == 5 {
			shadows, sheets, shade = nil, nil, a.cast() // it falls on the four
			cross.deg = a.r.between(-28, -24)
			lay(cross, 14*k, stroke.h/2-20*k, TypeColor("show"))
			out = append(append(out, shadows...), sheets...)
		}
		return out
	}
	const hands = 5
	ways := make([]group, min(hands, bundles))
	for i := range ways {
		ways[i].shapes = bundle(5)
	}
	for b := range bundles {
		at := pt{float64(b%cols) * cw, y0 + float64(b/cols)*ch}
		if m := n - 5*b; m < 5 {
			a.groups = append(a.groups, group{shapes: bundle(m), at: []pt{at}})
			continue
		}
		w := &ways[b%len(ways)]
		w.at = append(w.at, at)
	}
	for _, w := range ways {
		if len(w.at) > 0 {
			a.groups = append(a.groups, w)
		}
	}
}

// column stacks a tile per fill from the card's foot, unit apart; when
// they'd be too small to see, a solid piece per run of one colour.
func (a *art) column(x, w, unit float64, fills []color.NRGBA) (at []pt) {
	if unit >= smallest { //nomutant:conditionals-boundary 13 doesn't divide the room
		for k := range fills {
			at = append(at, pt{x, a.h - unit*float64(k+1)})
		}
		return at
	}
	y := a.h
	for i := 0; i < len(fills); {
		n := 1
		for i+n < len(fills) && fills[i+n] == fills[i] {
			n++
		}
		h := float64(n) * unit
		y -= h
		a.tile(tile{w: w, h: math.Max(h-3, 1), r: 6, edge: math.Min(4, h/4), drop: 0}, x, y, fills[i])
		i += n
	}
	return nil
}

// columns draws one per stack, w wide and step apart, the tallest
// reaching room up from the foot, its tiles at most most tall.
func (a *art) columns(stacks [][]color.NRGBA, step, w, room, most float64) {
	tallest := 1
	for _, s := range stacks {
		tallest = max(tallest, len(s))
	}
	unit := math.Min(most, room/float64(tallest))
	var at []pt
	var fills []color.NRGBA
	for i, s := range stacks {
		got := a.column(float64(i)*step+6, w, unit, s)
		at = append(at, got...)
		if got != nil {
			fills = append(fills, s...)
		}
	}
	gap := math.Min(8, unit*0.2)
	a.tiles(tile{w: w, h: unit - gap, r: math.Min(12, unit*0.25), edge: math.Min(edgeWidth, unit*0.12), drop: gap / 2}, at, fills)
}

// months: the busiest as a headline and its count, over a column per
// month from the card's foot.
func (a *art) months(c Card) {
	a.kicker(c.Kicker, false)
	var stacks [][]color.NRGBA
	most := 0
	for _, m := range c.Months {
		n := 0
		for _, t := range m {
			n += max(t.N, 0)
		}
		most = max(most, n)
	}
	room := 1080 + a.e + a.foot
	for _, m := range c.Months {
		var marks []int
		for _, t := range m {
			for range t.N {
				marks = append(marks, typeIndex(t.Type))
			}
		}
		if room/float64(max(most, 1)) >= smallest { //nomutant:conditionals-boundary 13 doesn't divide the room
			shuffle(a.r, marks)
		}
		var s []color.NRGBA
		for _, t := range marks {
			s = append(s, TypeColor(typeOrder[t]))
		}
		stacks = append(stacks, s)
	}
	a.columns(stacks, 90, 78, room, 300)
	for i, l := range c.Letters {
		a.letter(float64(i)*90+45, a.low(1883), l)
	}
	size := 112.0
	for _, l := range c.Head {
		size = math.Min(size, fit(l, 112, 780, extraBold))
	}
	var head []storycard.Text
	for i, l := range c.Head {
		head = append(head, a.text(left, a.top(290)+float64(i)*size, size, l, extraBold, start))
	}
	a.say("line", head...)
	fig := fit(c.Figure, 270, inner*0.7, extraBold)
	x := left - 8 + wide(c.Figure, fig, extraBold) + 24
	a.say("figure", a.text(left-8, a.top(640), fig, c.Figure, extraBold, start), a.text(x, a.top(640), fit(c.Unit, 62, right-x, bold), c.Unit, bold, start))
	var ts []storycard.Text
	for i, n := range c.Notes[:min(len(c.Notes), 2)] {
		size := fit(n, 50, inner, bold)
		if len(c.Notes) > 1 {
			size = fit(n, 44, inner, bold)
		}
		ts = append(ts, a.text(left, a.top(712)+float64(i)*56, size, n, bold, start))
	}
	a.say("notes", ts...)
}

// streak: a bar per week of the year from the card's foot, the streak's
// up its whole height, and the words beside it on the wider side, or
// over it when neither has room for them.
func (a *art) streak(c Card) {
	a.kicker(c.Kicker, false)
	weeks := min(len(c.Logged), 54)
	if weeks == 0 {
		return
	}
	step := W / float64(max(weeks, 53)) // the whole year's, also while it's going
	from, to := float64(c.From)*step, float64(min(c.From+c.Len, weeks))*step
	x, room := to+44, W-to-84
	if from > W-to {
		x, room = left, from-left-40
	}
	beside := room >= 320
	tall, some := 1690.0, 700.0
	if !beside {
		tall, some = 1010, 620
	}
	none := 130.0
	// the streak up to its words, the rest as tall over the foot
	tall += a.e + a.foot
	some += a.foot
	none += a.foot
	quiet := tone(a.p.ground, -0.08, a.p.text)
	w := step - 1.5
	bar := func(h float64) tile { return tile{w: w, h: h + 20, r: 6, edge: 4} }
	for i := range weeks {
		bx := float64(i)*step + 0.75
		switch {
		case i >= c.From && i < c.From+c.Len:
			a.piece(bar(tall), bx, a.h-tall, marked)
		case c.Logged[i]:
			a.piece(bar(some), bx, a.h-some, paper)
		default:
			a.flat(rrect(bx+w*0.15, a.h-none, w*0.7, none+20, 6), quiet)
		}
	}
	for m, l := range c.Letters {
		a.letter(float64(m)*90+45, a.low(1883), l)
	}
	if !beside {
		size := fit(c.Figure, 430, 560, extraBold)
		y := a.top(200) + size*capH
		ux := left - 14 + wide(c.Figure, size, extraBold) + 30
		a.say("figure", a.text(left-14, y, size, c.Figure, extraBold, start), a.text(ux, y, fit(c.Unit, 140, right-ux, extraBold), c.Unit, extraBold, start))
		a.say("line", a.text(left, y+90, fit(c.Line, 50, inner, bold), c.Line, bold, start))
		a.notes(left, y+155, 56, 42, inner, 2, c.Notes, start)
		return
	}
	size, unit := fit(c.Figure, 560, room, extraBold), fit(c.Unit, 140, room, extraBold)
	y := a.top(250) + size*capH
	a.say("figure", a.text(x-8, y, size, c.Figure, extraBold, start), a.text(x, y+unit*0.95, unit, c.Unit, extraBold, start))
	y += unit*0.95 + 20
	var ts []storycard.Text
	for _, l := range storycard.Wrap(c.Line, bold, 50, room, 4) {
		y += 62
		ts = append(ts, a.text(x, y, 50, l, bold, start))
	}
	a.say("line", ts...)
	y += 20
	ts = nil
	for _, n := range c.Notes {
		for _, l := range storycard.Wrap(n, regular, 42, room, 3) {
			if y += 54; y < a.h-some-30 { //nomutant:conditionals-boundary no line is exactly there
				ts = append(ts, a.text(x, y, 42, l, regular, start))
			}
		}
	}
	a.say("notes", ts...)
}

// piece is a tile with no shadow.
func (a *art) piece(t tile, x, y float64, fill color.NRGBA) {
	d, in := t.shape(x, y)
	a.groups = append(a.groups, group{shapes: a.edged(d, in, fill)})
}

// scores: the average across the middle, over a column per score from
// the card's foot, the nines and tens navy.
func (a *art) scores(c Card) {
	a.kicker(c.Kicker, false)
	room := 960.0
	if len(c.Notes) > 1 {
		room = 860
	}
	room += a.e + a.foot
	var stacks [][]color.NRGBA
	for i, n := range c.Scores {
		fill := scoreFill(i)
		s := make([]color.NRGBA, max(n, 0))
		for k := range s {
			s[k] = fill
		}
		stacks = append(stacks, s)
	}
	a.columns(stacks, 108, 96, room, 330)
	for i := range c.Scores {
		a.letter(float64(i)*108+54, a.low(1883), strconv.Itoa(i+1))
	}
	size := fit(c.Figure, 580, 900, extraBold)
	a.say("figure", a.text(W/2, a.top(200)+size*capH, size, c.Figure, extraBold, middle))
	a.say("line", a.text(W/2, a.top(756), fit(c.Line, 56, inner, bold), c.Line, bold, middle))
	var ts []string
	for i, n := range c.Notes {
		most := 1
		if i > 0 {
			most = 2
		}
		ts = append(ts, storycard.Wrap(n, regular, 44, inner, most)...)
	}
	a.notes(W/2, a.top(826), 56, 44, inner, 3, ts, middle)
}

// scoreFill is the tiles' colour for a score of i+1: from white paper for
// a 1 to navy for a 10, so the top scores stand out with no step between
// them. A mix straight from paper to navy greys in the middle, so the
// ramp goes through blues.
func scoreFill(i int) color.NRGBA {
	return scoreRamp[min(max(i, 0), len(scoreRamp)-1)]
}

var scoreRamp = [...]color.NRGBA{
	paper, hex("#f3f0f4"), hex("#e2e6f6"), hex("#c9d6f3"), hex("#a9bfea"),
	hex("#7f9fd9"), hex("#5a7fc2"), hex("#3e5f9f"), hex("#2a3f75"), marked,
}

// people: rings overhead, one per time together, under the photo and
// name of who was there most, and the next two in lines.
func (a *art) people(c Card) {
	a.kicker(c.Kicker, false)
	if len(c.People) == 0 {
		return
	}
	places := []struct{ x, y, r float64 }{{770, 620, 390}, {300, 560, 245}, {455, 905, 180}}
	if len(c.People) == 1 {
		places[0].x, places[0].y, places[0].r = 640, 700, 440
	}
	cols := a.others()
	// the rings grow into the room left over, the rest stands on the foot
	grow := 1 + a.e/1500
	for i, p := range c.People[:min(len(c.People), 3)] {
		a.rings(places[i].x, a.mid(places[i].y), places[i].r*grow, p.N, cols[i])
	}
	cx, cy := 220.0, a.low(1090)
	a.flat(circle(cx, cy, 150), ink)
	a.flat(circle(cx, cy, 138), paper)
	a.pics = append(a.pics, Box{X: cx - 132, Y: cy - 132, W: 264, H: 264, Round: true})
	var head []storycard.Text
	for i, l := range []string{c.People[0].Name, c.People[0].Times} {
		l = storycard.Cut(l, extraBold, 92, inner)
		head = append(head, a.text(left, a.low(1366)+float64(i)*120, fit(l, 122, inner, extraBold), l, extraBold, start))
	}
	a.say("figure", head...)
	y := a.low(1564)
	if c.Line != "" {
		a.say("line", a.text(left, y, fit(c.Line, 50, inner, regular), storycard.Cut(c.Line, regular, 42, inner), regular, start))
		y += 92
	}
	for i, p := range c.People[1:min(len(c.People), 3)] {
		a.flat(circle(130, y, 50), paper)
		a.pics = append(a.pics, Box{X: 84, Y: y - 46, W: 92, H: 92, Round: true})
		times := a.text(right, y+16, 46, p.Times, bold, end)
		name := storycard.Cut(p.Name, bold, 52, right-204-wide(p.Times, 46, bold)-40)
		a.say(fmt.Sprintf("person%d", i+1), a.text(204, y+17, 52, name, bold, start), times)
		y += 112
	}
	if len(c.Notes) > 0 {
		a.say("notes", a.text(left, math.Min(y+24, a.low(1876)), fit(c.Notes[0], 50, inner, extraBold), c.Notes[0], extraBold, start))
	}
}

// ringShadow darkens what it falls on: the ground and other rings.
var ringShadow = color.NRGBA{ink.R, ink.G, ink.B, 64}

// rings are a disc of n rings, as many as show at its size.
func (a *art) rings(x, y, r float64, n int, cols [2]color.NRGBA) {
	const least, core = 9.0, 24.0
	n = min(max(n, 1), int((r-core)/least))
	a.flat(circle(x, y+14, r), ringShadow)
	inside := core
	if n < 3 {
		inside = r * 0.45
	}
	width := (r - inside) / float64(n)
	for k := range n {
		q := r - float64(k)*width
		e := math.Min(edgeWidth, width/4)
		fill := cols[k%2]
		s := a.edged(circle(x, y, q), circle(x, y, q-e), fill)
		a.groups = append(a.groups, group{shapes: s})
	}
}

// bookends: the year's first and last, each cover with its date beside
// it, over a calendar of the year with the days between them navy.
func (a *art) bookends(c Card) {
	a.kicker(c.Kicker, false)
	top := a.low(1580)
	a.flat(rrect(0, top, W, a.h-top, 0), tone(a.p.ground, -0.06, a.p.text))
	var xs []float64
	for _, e := range c.Ends {
		xs = append(xs, math.Min(math.Max(e.At, 0), 1)*W)
	}
	if n := len(xs); n > 0 {
		a.flat(rrect(xs[0], top, math.Max(10, xs[n-1]-xs[0]), a.h-top, 0), marked)
	}
	for k := range 13 {
		a.flat(rrect(float64(k)*90-2, top, 4, a.h-top, 0), a.p.ground)
	}
	for _, x := range xs {
		x = math.Min(math.Max(x, 30), W-30)
		a.flat(circle(x, top, 31), marked)
		a.flat(circle(x, top, 21), paper)
	}
	for k, l := range c.Letters {
		a.letter(float64(k)*90+45, a.low(1785), l)
	}
	width := 430.0
	say := func(i int, e Finish, x, y float64, al storycard.Align) {
		ts := []storycard.Text{
			a.text(x, y, 48, e.When, bold, al),
			a.text(x, y+190, 230, e.Day, extraBold, al),
			a.text(x, y+290, fit(e.Month, 100, width, extraBold), e.Month, extraBold, al),
		}
		for k, l := range storycard.Wrap(e.Title, bold, 46, width, 3) {
			ts = append(ts, a.text(x, y+372+float64(k)*56, 46, l, bold, al))
		}
		a.say(fmt.Sprintf("end%d", i), ts...)
	}
	if len(c.Ends) == 1 {
		a.cover(Box{X: left, Y: a.mid(400), W: 460, H: 690})
		width = 400
		say(0, c.Ends[0], 600, a.mid(560), start)
		return
	}
	// the two apart, a third of the room left over between them
	for i, e := range c.Ends[:min(len(c.Ends), 2)] {
		if i == 0 {
			y := a.top(210) + a.e/3
			a.cover(Box{X: left, Y: y, W: 440, H: 660})
			say(i, e, 566, y+58, start)
		} else {
			y := a.top(862) + 2*a.e/3
			a.cover(Box{X: 560, Y: y, W: 440, H: 660})
			say(i, e, 514, y+94, end)
		}
	}
}

// best: the picks' covers with their scores and names, over a band per
// pick in its cover's tint, as wide as its score.
func (a *art) best(c Card) {
	picks := c.Picks[:min(len(c.Picks), 6)]
	a.bands(picks)
	a.kicker(c.Kicker, true)
	for _, h := range c.Head {
		t := a.text(left-4, a.mid(320), fit(h, 150, inner, extraBold), h, extraBold, start)
		t.Halo = rgba(a.p.ground)
		a.say("line", t)
	}
	cw, per, y0, step := 288.0, 3, 430.0, 720.0
	switch n := len(picks); {
	case n == 1:
		cw, per = 620, 1
	case n == 2:
		cw, per, y0 = 440, 2, 520
	case n < 5:
		cw, per, y0, step = 372, 2, 400, 752
	}
	gap := 0.0
	if per > 1 { //nomutant:conditionals-boundary one alone has nothing to be apart from
		gap = math.Min(60, (inner-float64(per)*cw)/float64(per-1))
	}
	for i, p := range picks {
		col, row := i%per, i/per
		n := float64(min(per, len(picks)-row*per)) // a row's, each in the middle
		x0 := (W - n*cw - (n-1)*gap) / 2
		x, y := x0+float64(col)*(cw+gap), a.mid(y0)+float64(row)*step
		a.ticket(Box{X: x, Y: y, W: cw, H: cw * 1.5}, p)
	}
}

// ticketCaption is how tall a pick's caption is under its cover: its type
// and two lines of title, whatever the title, so a row's tickets match.
const ticketCaption = 168.0

// ticket is a pick on Best of: its cover and, under it, a caption as wide
// in the ground's colour, one piece on a soft shadow, the score on the
// cover's corner.
func (a *art) ticket(b Box, p Pick) {
	const r = 16.0
	x, w, foot := b.X, b.W, b.Y+b.H
	a.soft(x, b.Y, w, b.H+ticketCaption, r)
	a.pics = append(a.pics, b)
	// tucked under the cover, so its round corners show the caption
	a.flat(rrect(x, foot-r, w, ticketCaption+r, r), a.p.ground)
	in := w - 28
	a.labels = append(a.labels, a.text(x+14, foot+46, fit(p.Type, 34, in, regular), p.Type, regular, start))
	for k, l := range storycard.Wrap(p.Title, bold, 40, in, 2) {
		a.labels = append(a.labels, a.text(x+14, foot+96+46*float64(k), 40, l, bold, start))
	}
	if p.Score > 0 {
		tx, ty := x+w-100-14, foot-82-14
		t := a.text(tx+50, ty+58, 52, strconv.Itoa(p.Score), extraBold, middle)
		t.Color = rgba(a.p.ground)
		a.tags = append(a.tags, storycard.Tag{X: tx, Y: ty, W: 100, H: 82, R: 24, Fill: rgba(cream), Text: t})
	}
}

// soft is a soft shadow under a rounded box: layers of the shade, each
// wider than the last, a little below it, so it fades out from the box.
func (a *art) soft(x, y, w, h, r float64) {
	shade := a.shade()
	const layers, spread, drop = 6, 5.0, 12.0
	for k := layers; k >= 1; k-- {
		c := shade
		c.A = 30
		g := float64(k) * spread
		a.flat(rrect(x-g, y-g+drop, w+2*g, h+2*g, r+g), c)
	}
}

// bands are the picks', leaning right and together as wide as covers the
// card, each striped once per point.
func (a *art) bands(picks []Pick) {
	sum := 0
	for _, p := range picks {
		sum += min(max(p.Score, 1), 10)
	}
	const from, gap, lean = -800.0, 26.0, 800.0
	unit := (W - from - gap*float64(len(picks)-1)) / float64(max(sum, 1))
	band := func(x, w float64) path {
		return poly(pt{x, -10}, pt{x + w, -10}, pt{x + w + lean, a.h + 10}, pt{x + lean, a.h + 10})
	}
	x := from
	for _, p := range picks {
		n := min(max(p.Score, 1), 10)
		base := bandOf(hex(p.Tint))
		alt := tone(base, -0.035, cream)
		w := unit * float64(n)
		a.flat(band(x+14, w), a.shade())
		a.flat(band(x, w), base)
		for k := 1; k < n; k += 2 {
			a.flat(band(x+float64(k)*unit, unit), alt)
		}
		x += w + gap
	}
}

// bandOf is a cover's tint as light as it can be under the card's words:
// tints are dark, and would be lost on night.
func bandOf(tint color.NRGBA) color.NRGBA {
	L, _, _ := oklab(tint)
	return tone(tint, 1-L, cream)
}

// staggered is a row of n covers as big as fits them all on the card
// between the corner and the recap's headline, by turns low and high and
// leaning out from the middle, none over another, where the picture has
// them.
func staggered(n int) []Box {
	const span, gap, top, bottom, step, turn = 980.0, 18.0, 205.0, 645.0, 110.0, 2.5
	mid := float64(n-1) / 2
	w := math.Min(270, (span-2*mid*gap)/float64(n))
	h := w * 1.5
	// half of how far the low are under the high: what the outermost, turned
	// the most, has room for
	s, co := math.Sincos(mid * turn * math.Pi / 180)
	off := math.Min(step, bottom-top-h*co-w*s) / 2
	if n == 1 {
		off = 0
	}
	boxes := make([]Box, n)
	for i := range boxes {
		q := float64(i) - mid
		boxes[i] = Box{X: W/2 + q*(w+gap) - w/2, Y: (top+bottom)/2 + off - h/2, W: w, H: h, Deg: q * turn}
		off = -off
	}
	return boxes
}

// end: the best covers in a staggered row, the sign-off, the year's
// numbers, and its marks once more under them.
func (a *art) end(c Card) {
	n := min(c.Covers, 5)
	for _, b := range staggered(n) {
		b.Y = a.mid(b.Y)
		a.cover(b)
	}
	size := 190.0
	for _, l := range c.Head {
		size = math.Min(size, fit(l, 190, inner, extraBold))
	}
	y := a.mid(800)
	if n == 0 {
		y = a.mid(420)
	}
	var head []storycard.Text
	for _, l := range c.Head {
		head = append(head, a.text(left-8, y, size, l, extraBold, start))
		y += size * 0.9
	}
	a.say("title", head...)
	y += 100 - size*0.9
	for i, f := range c.Facts {
		x, fy := left+float64(i%2)*480, y+float64(i/2)*138
		v := fit(f.Value, 72, 440, extraBold)
		v = math.Max(v, 48)
		a.say(fmt.Sprintf("fact%d", i),
			a.text(x, fy, fit(f.Label, 40, 440, regular), f.Label, regular, start),
			a.text(x, fy+68, v, storycard.Cut(f.Value, extraBold, v, 440), extraBold, start))
	}
	y += float64((len(c.Facts)+1)/2)*138 - 20
	var keep []rect
	if a.page {
		keep = append(keep, rect{40, a.low(1710), 1040, a.low(1870)})
	}
	a.scatter(c.Types, y, hug{}, keep...)
}
