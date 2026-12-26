package wrapbg

import (
	"image/color"
	"math"
	"strconv"

	"github.com/mechie/butaca/internal/storycard"
)

// Peak is a game's mountain: its unlocks, how many of them are rare, and
// whether it has the year's rarest.
type Peak struct {
	N, Rare int
	Best    bool
}

// Rarest is the year's rarest unlock, in words, and how rare it is: 0
// for not at all, 1 for a gold ring, 2 for foil.
type Rarest struct {
	Kicker, Name, Game, Players string
	Level                       int
}

// HandMost is the most playing cards a hand shows; past it, the last
// is face down.
const HandMost = 36

var (
	gold   = hex("#f6c945")
	brown  = hex("#6e4f12")
	claret = hex("#a8233a")
	foil   = [4]color.NRGBA{hex("#f498a7"), hex("#f6c945"), hex("#8ec5ff"), hex("#c9a7f0")}
	shine  = hex("#fff6d8") // foil's, for its blue, which is the sky's
	rock   = [...]color.NRGBA{hex("#8a3f63"), hex("#3d6440"), hex("#2f4675"), hex("#5a3a6b"), hex("#8e3b32"),
		hex("#17636e"), hex("#6b5a1f"), hex("#2f6f66"), hex("#3f5fb0")}
	underCream = hex("#cfc6b8") // cream's and white paper's own shadows
	underPaper = hex("#d8cdb8")
)

const (
	// most unlocks a mountain has a layer each for; past it, a layer is
	// tenLayer of them.
	mostLayers = 70
	tenLayer   = 10
	slope      = 0.74 // half a mountain's width to its height
	// past this many mountains they stand in rows, up the card
	mostAbreast = 12
)

// abreast is where mountains stand when there are few, tallest first.
var abreast = [mostAbreast]float64{884, 300, 1030, 60, 590, 420, 760, 180, 930, 510, 690, 360}

// achievements: how many, over a mountain per game, a layer per unlock
// with the rare ones gold at its top, and the rarest at their foot.
func (a *art) achievements(c Card) {
	a.kicker(c.Kicker, false)
	size := fit(c.Figure, 430, inner, extraBold)
	y := a.top(215) + size*capH
	figure := a.text(left-size*0.03, y, size, c.Figure, extraBold, start)
	line := a.text(left, y+104, fit(c.Line, 62, inner, extraBold), c.Line, extraBold, start)
	a.say("figure", figure)
	words := []storycard.Text{line}
	for _, n := range c.Notes {
		words = append(words, a.text(left, y+172, fit(n, 50, inner, bold), n, bold, start))
	}
	a.say("line", words...)

	r := c.Rarest
	const nameW, gameSize = right - 306.0, 40.0
	var name, game []string
	nameSize := 62.0
	if r.Name != "" {
		for name = storycard.Wrap(r.Name, extraBold, nameSize, nameW, 3); len(name) > 1 && nameSize > 48 || len(name) > 2; name = storycard.Wrap(r.Name, extraBold, nameSize, nameW, 3) {
			if nameSize -= 2; nameSize < 40 {
				name = storycard.Wrap(r.Name, extraBold, nameSize, nameW, 2)
				break
			}
		}
	}
	if r.Game != "" {
		game = storycard.Wrap(r.Game, bold, gameSize, nameW, 2)
	}
	base := a.low(1840)
	if r.Kicker != "" {
		base = a.low(1610 - 46*float64(max(len(name), 1)-1) - 46*float64(max(len(game), 1)-1))
	}
	var keep []rect
	for _, t := range append(words, figure) {
		x0, y0, x1, y1 := t.Box()
		keep = append(keep, rect{x0, y0, x1, y1})
	}
	a.mountains(c.Peaks, base, r.Level == 2, append(keep, rect{corner - 10, 0, W, a.top(under + 5)}, rect{0, 0, 640, a.top(140)}))

	a.flat(rrect(0, base-12, W, a.h-base+12, 0), a.cast())
	a.flat(rrect(0, base, W, a.h-base, 0), cream)
	if r.Kicker == "" {
		return
	}
	const icon = 160.0
	y = base + 62
	a.ringed(94, y, icon, r.Level)
	a.pics = append(a.pics, Box{X: 94, Y: y, W: icon, H: icon, R: 28})
	y += 16
	k := a.text(306, y, fit(r.Kicker, 34, nameW*0.8, extraBold), r.Kicker, extraBold, start)
	k.Track, k.Color = 0.08, rgba(claret)
	lines := []storycard.Text{k}
	y += 8
	for _, l := range name {
		y += nameSize * 1.04
		lines = append(lines, a.text(306, y, nameSize, l, extraBold, start))
	}
	y += 6
	for _, l := range game {
		y += 46
		lines = append(lines, a.text(306, y, gameSize, l, bold, start))
	}
	a.say("rarest", append(lines, a.text(306, y+50, fit(r.Players, 40, nameW, bold), r.Players, bold, start))...)
}

// ringed is the paper an achievement's icon lies on: its shadow, and a
// ring for a rare one, gold or in foil's four colours.
func (a *art) ringed(x, y, s float64, level int) {
	o, r := 0.0, 26.0
	if level > 0 {
		o, r = 14, 40
	}
	x0, y0, w := x-o, y-o, s+2*o
	a.flat(rrect(x0, y0+10, w, w, r), underCream)
	if level == 1 {
		a.flat(rrect(x0, y0, w, w, r), gold)
	}
	if level < 2 {
		return
	}
	x1, y1, mid := x0+w, y0+w, pt{x0 + w/2, y0 + w/2}
	k := r * (1 - kappa)
	// a quarter, from one side round a corner to the next side
	facet := func(from, in, c1, c2, out, to pt) path {
		p := path{{'M', []pt{mid}}, {'L', []pt{from}}, {'L', []pt{in}}}
		p.cubeTo(c1, c2, out)
		p.lineTo(to.x, to.y)
		p.close()
		return p
	}
	const far, near = 0.62, 0.38
	a.flat(facet(pt{x0, y0 + w*far}, pt{x0, y0 + r}, pt{x0, y0 + k}, pt{x0 + k, y0}, pt{x0 + r, y0}, pt{x0 + w*far, y0}), foil[0])
	a.flat(facet(pt{x0 + w*far, y0}, pt{x1 - r, y0}, pt{x1 - k, y0}, pt{x1, y0 + k}, pt{x1, y0 + r}, pt{x1, y0 + w*near}), foil[1])
	a.flat(facet(pt{x1, y0 + w*near}, pt{x1, y1 - r}, pt{x1, y1 - k}, pt{x1 - k, y1}, pt{x1 - r, y1}, pt{x0 + w*near, y1}), foil[2])
	a.flat(facet(pt{x0 + w*near, y1}, pt{x0 + r, y1}, pt{x0 + k, y1}, pt{x0, y1 - k}, pt{x0, y1 - r}, pt{x0, y0 + w*far}), foil[3])
}

// mountains stands a peak per game on base, tallest at the back, as tall
// as keeps them all clear of keep.
func (a *art) mountains(peaks []Peak, base float64, foiled bool, keep []rect) {
	if len(peaks) == 0 || peaks[0].N < 1 {
		return
	}
	per := 1
	if peaks[0].N > mostLayers {
		per = tenLayer
	}
	at, lay := a.sierra(peaks, base, keep)
	for i, p := range peaks {
		if p.N < 1 {
			continue
		}
		x, foot := at[i].x, at[i].y
		h := float64(p.N) * lay
		half := h * slope
		if p.N > 1 {
			half += 26
		}
		down := base - foot
		fill := rock[i%len(rock)]
		a.flat(poly(pt{x + 13, foot - h + 4}, pt{x + 13 + half + down*slope, base + 10}, pt{x + 13 - half - down*slope, base + 10}), a.cast())
		a.flat(poly(pt{x, foot - h}, pt{x + half, foot}, pt{x + half + down*slope, base + 10}, pt{x - half - down*slope, base + 10}, pt{x - half, foot}), fill)
		tip := 0.0 // how much of it, from the top, is foil
		if p.Best && foiled {
			tip = math.Max(1/float64(p.N), math.Min(0.5, 90/h))
		}
		// a layer's edges are cut by hand, but at the very top and foot, and
		// where foil goes over them
		wobble := func(layer, side int) float64 {
			if layer == 0 || layer == p.N || float64(layer) < tip*float64(p.N)+1 && tip > 0 || len(peaks) > mostAbreast {
				return 0
			}
			return float64((layer*7+i*3+side*5)%5-2) * 2
		}
		layer := func(from, to int) path {
			t0, t1 := float64(from)/float64(p.N), float64(to)/float64(p.N)
			y0, y1 := foot-h*(1-t0), foot-h*(1-t1)
			return poly(pt{x - half*t0 + wobble(from, 0), y0}, pt{x + half*t0 + wobble(from, 1), y0}, pt{x + half*t1 + wobble(to, 1), y1}, pt{x - half*t1 + wobble(to, 0), y1})
		}
		var other path
		for k, to := 0, p.N; to > 0; k, to = k+1, to-per {
			if k%2 == 1 {
				other = append(other, layer(max(to-per, 0), to)...)
			}
		}
		if len(other) > 0 {
			a.flat(other, tone(fill, 0.065, cream))
		}
		if n := min(p.Rare, p.N); n > 0 {
			// straight underneath, so no rock shows where a layer cuts in
			t := float64(n) / float64(p.N)
			top := poly(pt{x, foot - h}, pt{x + half*t, foot - h*(1-t)}, pt{x - half*t, foot - h*(1-t)})
			var pale path
			for k := 0; per == 1 && k < n; k++ {
				top = append(top, layer(k, k+1)...)
				if k%2 == 1 {
					pale = append(pale, layer(k, k+1)...)
				}
			}
			a.flat(top, gold)
			if len(pale) > 0 {
				a.flat(pale, tone(gold, 0.06, ink))
			}
		}
		if t := tip; t > 0 {
			foot := foot - h*(1-t)
			for j, f := range foil {
				if f == foil[2] {
					f = shine
				}
				l, r := x-half*t+half*t*float64(j)/2, x-half*t+half*t*float64(j+1)/2
				a.flat(poly(pt{x, foot - h*t}, pt{l, foot}, pt{r, foot}), f)
			}
		}
	}
}

// sierra is where each peak's foot is and how tall a layer is: a few
// abreast on base, more in rows up the card, each where the ones before
// it leave most sky.
func (a *art) sierra(peaks []Peak, base float64, keep []rect) ([]pt, float64) {
	n := len(peaks)
	lift := 0.0
	if n > mostAbreast {
		lift = 250
	}
	at, tops := make([]pt, n), make([]pt, n)
	place := func(lay float64) bool {
		for i, p := range peaks {
			foot := base - lift*math.Pow(1-float64(i)/math.Max(1, float64(n-1)), 1.2)
			top := pt{W / 2, foot - float64(p.N)*lay}
			switch {
			case n == 1:
			case n <= mostAbreast:
				top.x = abreast[i]
			case i == 0:
				top.x = 640
			default:
				most := -1.0
				for j := range mostAbreast {
					_, f := math.Modf(float64(i)*0.618034 + float64(j)*0.0831)
					x := 30 + 1020*f
					room := math.Inf(1)
					for _, q := range tops[:i] {
						room = math.Min(room, math.Hypot(x-q.x, (top.y-q.y)*1.2))
					}
					if room > most {
						most, top.x = room, x
					}
				}
			}
			for _, k := range keep {
				aside := math.Max(0, math.Max(k.x0-top.x, top.x-k.x1))
				if top.y+math.Max(0, aside-28)/slope < k.y1+18 {
					return false
				}
			}
			at[i], tops[i] = pt{top.x, foot}, top
		}
		return true
	}
	lay := math.Min(560, (1500+a.e)/float64(peaks[0].N))
	for !place(lay) && lay > 0.01 {
		lay *= 0.985
	}
	return at, lay
}

// perfect: the games at 100% as a hand of playing cards, each its cover
// in white paper with its achievements in the corners.
func (a *art) perfect(c Card) {
	a.kicker(c.Kicker, false)
	var head []storycard.Text
	for i, l := range c.Head {
		head = append(head, a.text(left-6, a.top(325+175*float64(i)), fit(l, 180, inner, extraBold), l, extraBold, start))
	}
	a.say("figure", head...)
	if c.Line != "" {
		a.say("line", a.text(left, a.top(590), fit(c.Line, 50, inner, bold), c.Line, bold, start))
	}
	n := len(c.Hand)
	switch {
	case n == 0:
		return
	case n == 1 && c.More == 0:
		a.playing(c.Hand[0], pt{W / 2, a.mid(1262)}, 620, -4, 620)
		return
	case n <= 3 && c.More == 0:
		w, off := 560.0, 0.5
		if n == 3 {
			w, off = 530, 0.42
		}
		last := float64(n - 1)
		const turn = 9.0
		sin, cos := math.Sincos(turn * last / 2 * math.Pi / 180)
		x0 := 16 + w/2*cos + w*0.885*sin
		step := math.Min(400, (W-w*off-x0)/last)
		sag := step * turn * math.Pi / 180 / 2
		for i, k := range c.Hand {
			o := float64(i) - last/2
			see := step
			if i == n-1 {
				see = w
			}
			a.playing(k, pt{x0 + float64(i)*step, a.mid(1225) + sag*o*o}, w, o*turn, see)
		}
		return
	}
	total := n
	if c.More > 0 {
		total++
	}
	rows := 4
	switch {
	case total <= 14:
		rows = 2
	case total <= 24:
		rows = 3
	}
	pitch := 1290 / float64(rows)
	h := pitch * 1.13
	w := h / playingShape
	i := 0
	for q := range rows {
		m := total / rows
		if q >= rows-total%rows {
			m++
		}
		step := w * 1.07
		if m > 1 {
			step = math.Min(step, (1112-w)/float64(m-1))
		}
		x0 := 14 + w/2
		if step >= w {
			x0 = W/2 - step*float64(m-1)/2
		}
		for j := range m {
			at := pt{x0 + float64(j)*step, a.mid(640) + pitch*float64(q) + h/2}
			deg, see := a.r.between(-2, 2), step
			if j == m-1 {
				see = w
			}
			if i < n {
				a.playing(c.Hand[i], at, w, deg, see)
			} else {
				a.faceDown(c.More, at, w, deg)
			}
			i++
		}
	}
}

// playingShape is a playing card's height to its width.
const playingShape = 1.77

// over adds shapes over the pictures there are so far, and under the
// next.
func (a *art) over(shapes ...shape) {
	a.groups = append(a.groups, group{shapes: shapes, layer: len(a.pics) + 1})
}

// sheet is a playing card's white paper, w wide about at.
func (a *art) sheet(at pt, w, deg float64) {
	h := w * playingShape
	x, y, r := at.x-w/2, at.y-h/2, w*0.075
	const e = 4.0
	a.over(shape{d: rrect(x-w*0.025, y+w*0.03, w, h, r).rot(at, deg), fill: a.cast()})
	a.over(a.edged(rrect(x, y, w, h, r).rot(at, deg), rrect(x+e, y+e, w-2*e, h-2*e, r-e).rot(at, deg), paper)...)
}

// playing is a game's playing card, w wide about at and turned deg
// degrees: its cover, and in two corners how many achievements it had (0
// for not known) and a medal, in the see of it the next card leaves.
func (a *art) playing(count int, at pt, w, deg, see float64) {
	a.sheet(at, w, deg)
	h := w * playingShape
	x, y := at.x-w/2, at.y-h/2
	side, top := w*0.06, h*0.125
	size, mr := top*0.66, top*0.27
	room := math.Min(see, w) - side*1.5 - 2.6*mr
	for _, turn := range []float64{0, 180} {
		mx := x + side + mr
		if count > 0 {
			s := strconv.Itoa(count)
			z := fit(s, size, room, extraBold)
			a.over(shape{d: letters(s, x+side, y+top/2+z*0.36, z).rot(at, deg+turn), fill: ink})
			mx += storycard.Measure(s, extraBold, z, 0) + mr*0.45
		}
		for _, m := range medal(mx, y+top/2-mr*0.3, mr) {
			a.over(shape{d: m.d.rot(at, deg+turn), fill: m.fill})
		}
	}
	cw := w - 2*side
	a.pics = append(a.pics, Box{X: x + side, Y: y + (h-cw*1.5)/2, W: cw, H: cw * 1.5, Deg: deg, R: w * 0.035})
}

// faceDown is a playing card's back, with how many more there are.
func (a *art) faceDown(more int, at pt, w, deg float64) {
	a.sheet(at, w, deg)
	h := w * playingShape
	x, y, side := at.x-w/2, at.y-h/2, w*0.06
	a.over(shape{d: rrect(x+side, y+side, w-2*side, h-2*side, w*0.045).rot(at, deg), fill: claret})
	var pips path
	q := w * 0.054
	for i := range 5 {
		for _, j := range []int{0, 1, 2, 6, 7, 8} {
			px, py := x+w*(0.18+0.16*float64(i)), y+h*(0.1+0.1*float64(j))
			pips = append(pips, poly(pt{px, py - q}, pt{px + q, py}, pt{px, py + q}, pt{px - q, py})...)
		}
	}
	a.over(shape{d: pips.rot(at, deg), fill: hex("#c4515b")})
	s := "+" + strconv.Itoa(more)
	size := storycard.Fit(s, extraBold, w*0.36, 0, w*0.6)
	cx := at.x - math.Max(0, at.x+w/2-W)/2 // the middle of what's on the card
	a.over(shape{d: letters(s, cx-storycard.Measure(s, extraBold, size, 0)/2, at.y+size*0.35, size).rot(at, deg), fill: gold})
}

// medal is the 100% medal (partials.html, medal) on white paper, its
// disc r in radius about cx, cy.
func medal(cx, cy, r float64) []shape {
	k := r / 11.8
	at := func(x, y float64) pt { return pt{cx + x*k, cy + y*k} }
	ribbon := append(poly(at(-6, 6.5), at(-9.5, 19.5), at(-4.5, 17.3), at(-1.5, 20.5), at(0.5, 9.5)),
		poly(at(6, 6.5), at(9.5, 19.5), at(4.5, 17.3), at(1.5, 20.5), at(-0.5, 9.5))...)
	// a dozen scallops, a curve each
	disc := path{{'M', []pt{at(0, -9.93)}}}
	for i := range 12 {
		sin, cos := math.Sincos((float64(i)*30 + 15) * math.Pi / 180)
		turn := func(u, v float64) pt { return at(u*cos+v*sin, u*sin-v*cos) }
		disc.cubeTo(turn(-2.9, 12.54), turn(2.9, 12.54), turn(2.57, 9.59))
	}
	disc.close()
	const thick = 2.8
	stroke := func(a, b pt) path {
		l := math.Hypot(b.x-a.x, b.y-a.y)
		m := pt{(a.x + b.x) / 2, (a.y + b.y) / 2}
		return pill(m.x-l/2-thick*k/2, m.y-thick*k/2, l+thick*k, thick*k).rot(m, math.Atan2(b.y-a.y, b.x-a.x)*180/math.Pi)
	}
	tick := append(stroke(at(-4.4, 0.3), at(-1.4, 3.3)), stroke(at(-1.4, 3.3), at(4.2, -2.7))...)
	return []shape{{append(ribbon.down(1.4*k), disc.down(1.4*k)...), underPaper}, {ribbon, claret}, {disc, gold}, {tick, brown}}
}

// letters is s in ExtraBold as a shape, from x along the baseline y.
func letters(s string, x, y, size float64) path {
	var p path
	last := pt{}
	for _, g := range storycard.Outline(s, extraBold, size) {
		q := make([]pt, len(g))
		for i, v := range g {
			q[i] = pt{x + v[0], y + v[1]}
		}
		switch len(q) {
		case 0:
			p.close()
			continue
		case 1:
			p.lineTo(q[0].x, q[0].y)
		case 2: // a quadratic's as a cubic
			mid := func(a pt) pt { return pt{a.x + (q[0].x-a.x)*2/3, a.y + (q[0].y-a.y)*2/3} }
			p.cubeTo(mid(last), mid(q[1]), q[1])
		case 3:
			p.cubeTo(q[0], q[1], q[2])
		}
		if n := len(p); n == 1 || p[n-2].op == 'Z' {
			p[n-1].op = 'M'
		}
		last = q[len(q)-1]
	}
	return p
}
