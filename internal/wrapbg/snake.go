package wrapbg

import (
	"image/color"
	"math"
	"strconv"

	"github.com/mechie/butaca/internal/storycard"
)

// Run is a game's part of the snake, N hours long, or with Rest that of
// several games together. Again is what to say of one played in an earlier
// year too, which has the loop beside its name; "" for a new one.
type Run struct {
	N         int
	Num, Name string
	Rest      bool
	Again     string
}

const (
	mostStripes = 750 // that the snake has; past it, a stripe is several hours
	mostFolds   = 14
	snakeEdge   = 46.0 // between the folds and the card's sides
	folded      = W - 2*snakeEdge
	reach       = 0.52 // how far across the card the head's fold goes
	biteRoom    = 3.6  // from the neck to the apple's far side, in halves of the head
)

var (
	kraft = hex("#eec07a") // brown paper, for the other games played before
	snake = [...]color.NRGBA{hex("#8a3f63"), hex("#2f4675"), hex("#8e3b32"), hex("#17636e")}
)

func (r Run) fill(i int) color.NRGBA {
	switch {
	case r.Rest && r.Again != "":
		return kraft
	case r.Rest:
		return paper
	}
	return snake[i%len(snake)]
}

// played: a paper streamer folded back and forth up the card, a stripe per
// hour and a colour per game, the most played at its head, which is about
// to bite an apple.
func (a *art) played(c Card) {
	a.kicker(c.Kicker, false)
	size := fit(c.Figure, 430, inner, extraBold)
	y := a.top(200) + size*capH
	a.say("figure", a.text(left-size*0.03, y, size, c.Figure, extraBold, start))
	y += math.Max(0, storycard.Tail(c.Figure)*size-34)
	a.say("line", a.text(left, y+92, fit(c.Line, 62, inner, extraBold), c.Line, extraBold, start))
	const most, lead = 3, 56.0
	notes := together(c.Notes, 44, inner)
	a.notes(left, y+160, lead, 44, inner, most, notes, start)
	top := y + 200 + lead*float64(min(len(notes), most))

	const line = 88.0
	foot := a.low(1850) - line*float64(len(c.Runs)-1)
	for i, r := range c.Runs {
		a.run(i, r, foot+line*float64(i))
	}
	a.snake(c.Runs, top, foot-100)
}

// run is the i-th line of the snake's key: an end of the game's streamer from the
// card's edge, its name and its hours.
func (a *art) run(i int, r Run, y float64) {
	fill := r.fill(i)
	t := tile{w: 170, h: 56, r: 4, edge: 4, drop: 8, deg: a.r.between(-2.5, 2.5)}
	a.tile(t, -58, y-45, fill)
	for k := range 3 {
		s := tile{w: 26, h: 48, deg: t.deg}
		d, _ := s.shape(4+float64(k)*36, y-41+(float64(k)-1)*t.deg*0.6)
		a.flat(d, stripe(fill))
	}
	const x, size, loopR, loopGap = 142.0, 48.0, 17.0, 18.0
	num := a.text(right, y, fit(r.Num, 52, 300, extraBold), r.Num, extraBold, end)
	room := right - x - wide(r.Num, num.Size, extraBold) - 30
	if r.Again != "" {
		room -= 2*loopR + loopGap
	}
	name := storycard.Cut(r.Name, bold, size, room)
	if r.Again != "" {
		a.flat(loop(x+wide(name, size, bold)+loopGap+loopR, y-15, loopR), a.p.text)
	}
	a.words = append(a.words, Block{Role: "run" + strconv.Itoa(i), Lines: []storycard.Text{a.text(x, y, size, name, bold, start), num}, Said: r.Again})
}

// stripeHours is how many hours a stripe stands for in a snake of n: one,
// till they'd be too thin to see.
func stripeHours(n int) int {
	per := 1
	for _, k := range []int{5, 10, 25, 50, 100} {
		if n <= mostStripes*per {
			break
		}
		per = k
	}
	return per
}

// streamer is the snake's body laid out: folds of it, deep from edge to
// edge, a stripe unit long. The head's fold is the first, going right from
// from; each next one falls away below it.
type streamer struct {
	n, folds   int
	deep, unit float64
	from, head float64 // where the head's fold starts, and its length
	y0, fall   float64
	g          float64 // half the head's height
}

// lay finds the folds that leave n stripes about half as long as they're
// deep, between top and bottom.
func lay(n int, top, bottom float64) streamer {
	s := streamer{n: n, from: snakeEdge}
	best := math.Inf(1)
	for k := 1; k <= mostFolds; k++ {
		deep := math.Min(130, (bottom-top)/(float64(k)*1.22+0.35))
		unit := math.Min(100, (float64(k)-1+reach)*folded/float64(n))
		if off := math.Abs(math.Log(unit / deep / 0.42)); off < best {
			s.folds, s.deep, s.unit, best = k, deep, unit, off
		}
	}
	if s.folds == 1 { // a short one is broad, and has a tail
		s.deep = math.Min(185, math.Max(s.deep, 220-float64(n)*9))
		s.from = math.Max(left+60, 330-float64(n)*28)
	}
	s.g = math.Max(s.deep*0.7, 62)
	if s.folds == 1 {
		s.unit = math.Min(s.unit*1.3, math.Min(460, W-snakeEdge-biteRoom*s.g-s.from)/float64(n))
	}
	s.head = math.Min(reach*folded, float64(n)*s.unit)
	s.y0 = top + s.g*1.3
	if s.folds > 1 {
		s.fall = math.Min(s.deep*1.3, (bottom-s.y0-s.deep*0.7)/(float64(s.folds)-0.25))
		s.y0 += s.fall * 0.75
	}
	if slack := bottom - s.y0 - s.fall*float64(s.folds-1) - s.deep*0.7; slack > 0 {
		s.y0 += slack * 0.45
	}
	return s
}

// fold is how far along the streamer, from its head, the k-th starts and
// ends.
func (s streamer) fold(k int) (from, to float64) {
	if k == 0 {
		return 0, s.head
	}
	return s.head + float64(k-1)*folded, s.head + float64(k)*folded
}

// x is where the k-th fold is, d along the streamer.
func (s streamer) x(k int, d float64) float64 {
	from, _ := s.fold(k)
	switch {
	case k == 0:
		return s.from + s.head - d
	case k%2 == 0:
		return W - snakeEdge - (d - from)
	}
	return snakeEdge + d - from
}

// y is the middle of the k-th fold at x: each slopes down to the next.
func (s streamer) y(k int, x float64) float64 {
	t := (x - snakeEdge) / folded
	if k%2 == 0 {
		t = 1 - t
	}
	return s.y0 + s.fall*(float64(k)-1+t)
}

// between a hand's turns of the scissors
const snip = 130.0

// cut is the k-th fold's edge at x: its upper one for side -1, its lower
// for 1, as if cut by hand.
func (s streamer) cut(k int, side, x float64) float64 {
	jag := func(i int) float64 { return float64((i*7+k*3+int(side)*5)%5-2) * 1.3 }
	i, f := math.Modf(x / snip)
	return s.y(k, x) + side*s.deep/2 + jag(int(i))*(1-f) + jag(int(i)+1)*f
}

// strip is the k-th fold's paper between two places along the streamer, in
// from its edges.
func (s streamer) strip(k int, d0, d1, in float64) path {
	x0, x1 := s.x(k, d0), s.x(k, d1)
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	xs := []float64{x0}
	for x := (math.Floor(x0/snip) + 1) * snip; x < x1; x += snip { //nomutant:conditionals-boundary a corner twice in one place draws the same
		xs = append(xs, x)
	}
	xs = append(xs, x1)
	ps := make([]pt, 2*len(xs))
	for i, x := range xs {
		ps[i], ps[len(ps)-1-i] = pt{x, s.cut(k, -1, x) + in}, pt{x, s.cut(k, 1, x) - in}
	}
	return poly(ps...)
}

// tail is a lone fold's, from its left end.
func (s streamer) tail() path {
	const join = 3.0 // under the body, so no seam shows
	x0, x1 := snakeEdge-6, s.from+join
	d := s.from - x0
	up, down := s.cut(0, -1, x1), s.cut(0, 1, x1)
	var p path
	p.moveTo(x1, up)
	p.lineTo(x1, down)
	p.cubeTo(pt{s.from - d*0.35, down}, pt{x0 + d*0.35, s.y0 + s.deep*0.62}, pt{x0, s.y0 + s.deep*0.12})
	p.cubeTo(pt{x0 + d*0.3, s.y0 + s.deep*0.2}, pt{s.from - d*0.45, up}, pt{x1, up})
	p.close()
	return p
}

// neck is the streamer's end that the head goes on.
func (s streamer) neck(fill color.NRGBA) neck {
	const join = 3.0
	x := s.from + s.head
	return neck{o: pt{x, s.y(0, x)}, g: s.g, fill: fill, deg: math.Atan2(-s.fall, folded) * 180 / math.Pi,
		up: pt{x - join, s.cut(0, -1, x-join)}, down: pt{x - join, s.cut(0, 1, x-join)}}
}

// snake draws the runs between top and bottom, the last fold first.
func (a *art) snake(runs []Run, top, bottom float64) {
	hours := 0
	for _, r := range runs {
		hours += r.N
	}
	per := float64(stripeHours(hours))
	type part struct {
		from, to int // in stripes
		fill     color.NRGBA
	}
	var parts []part
	n := 0
	for i, r := range runs {
		k := max(1, int(math.Round(float64(r.N)/per)))
		parts = append(parts, part{n, n + k, r.fill(i)})
		n += k
	}
	if n == 0 {
		return
	}
	s := lay(n, top, bottom)
	nk := s.neck(parts[0].fill)
	drop := math.Max(8, s.deep*0.16)
	total := float64(n) * s.unit
	for k := s.folds - 1; k >= 0; k-- {
		d0, d1 := s.fold(k)
		if d1 = math.Min(d1, total); d0 >= d1 {
			continue
		}
		under := s.strip(k, d0, d1, 0)
		if k == 0 { // with the head's, so neither falls on the other
			under = append(under, nk.head()...)
			if s.folds == 1 {
				under = append(under, s.tail()...)
			}
		}
		a.flat(under.down(drop), a.cast())
		for _, p := range parts {
			p0, p1 := math.Max(float64(p.from)*s.unit, d0), math.Min(float64(p.to)*s.unit, d1)
			if p0 >= p1 {
				continue
			}
			fill, in := p.fill, 0.0
			if k%2 == 1 {
				fill = back(fill)
			}
			if contrast(luminance(fill), luminance(a.p.ground)) < shapeContrast { //nomutant:conditionals-boundary an exact ratio doesn't come from bytes
				a.flat(s.strip(k, p0, p1, 0), a.edge(paper))
				in = math.Min(edgeWidth, s.deep*0.06)
			}
			a.flat(s.strip(k, p0, p1, in), fill)
			var others path
			for q := p.from | 1; q < p.to; q += 2 {
				if q0, q1 := math.Max(float64(q)*s.unit, d0), math.Min(float64(q+1)*s.unit, d1); q0 < q1 {
					others = append(others, s.strip(k, q0, q1, in)...)
				}
			}
			if len(others) > 0 {
				a.flat(others, stripe(fill))
			}
		}
	}
	if s.folds == 1 {
		last := parts[len(parts)-1].fill
		a.flat(s.tail(), last)
	}
	a.bite(nk)
}

// back is a streamer's other side.
func back(c color.NRGBA) color.NRGBA {
	if c == paper || c == kraft {
		return tone(c, -0.05, ink)
	}
	return tone(c, -0.045, cream)
}

// stripe is a paper's other tone.
func stripe(c color.NRGBA) color.NRGBA {
	if contrast(luminance(c), luminance(ink)) > 8 { //nomutant:conditionals-boundary an exact ratio doesn't come from bytes
		return tone(c, -0.075, ink)
	}
	return tone(c, 0.075, cream)
}
