package wrapbg

import (
	"math"

	"github.com/mechie/butaca/internal/storycard"
)

// Leaf is a calendar's: a month's, or with Year a pad of a year's twelve.
type Leaf struct {
	Name string
	Year bool
}

// comeback: a torn-off calendar leaf per month away, whole years as pads,
// tumbling down to the game come back to.
func (a *art) comeback(c Card) {
	a.kicker(c.Kicker, false)
	size := fit(c.Figure, 430, inner, extraBold)
	y := a.top(200) + size*capH
	a.say("figure", a.text(left-size*0.03, y, size, c.Figure, extraBold, start))
	a.say("line", a.text(left, y+100, fit(c.Line, 62, inner, extraBold), c.Line, extraBold, start))

	const cw, ch = 380.0, 570.0
	cy := a.low(1262)
	a.leaves(c.Leaves, y+170, cy-28)
	a.cover(Box{X: left, Y: cy, W: cw, H: ch, Deg: -3})

	const tx = left + cw + 60
	const room = right - tx
	const most, least = 76.0, 50.0
	ns := most
	name := storycard.Wrap(c.Unit, extraBold, ns, room, 4)
	for ; ns > least && (len(name) > 3 || widest(name, ns) > room); name = storycard.Wrap(c.Unit, extraBold, ns, room, 4) {
		ns -= 2
	}
	const lead, note, gap = 1.04, 58.0, 14.0
	ty := cy + ch/2 - (float64(len(name))*ns*lead+gap+note*float64(len(c.Notes)))/2 + ns*0.8
	var game, notes []storycard.Text
	for _, l := range name {
		game = append(game, a.text(tx, ty, fit(l, ns, room, extraBold), l, extraBold, start))
		ty += ns * lead
	}
	ty += gap
	small := 44.0
	for _, l := range c.Notes {
		small = math.Min(small, fit(l, small, room, bold))
	}
	for _, l := range c.Notes {
		notes = append(notes, a.text(tx, ty, small, l, bold, start))
		ty += note
	}
	a.say("game", game...)
	a.say("notes", notes...)
}

func widest(lines []string, size float64) float64 {
	w := 0.0
	for _, l := range lines {
		w = math.Max(w, wide(l, size, extraBold))
	}
	return w
}

// leaves strews them in rows from top to bottom, as big as they fit; the
// outermost hang off the card.
func (a *art) leaves(list []Leaf, top, bottom float64) {
	const (
		most = 14 // in a row
		tall = 1.14
	)
	n := len(list)
	if n == 0 {
		return
	}
	per, w := 1, 0.0
	for per = 2; ; per++ {
		w = math.Min(300, W/(float64(per)*0.94+0.06))
		if rows := (n + per - 1) / per; per == most || (float64(rows)*0.95+0.25)*w*tall <= bottom-top {
			break
		}
	}
	span := W + 2*math.Max(0, w*0.16-13) // small ones keep their names on the card
	rows := (n + per - 1) / per
	down := float64(max(rows-1, 1))
	stepY := math.Min(w*1.13, (bottom-top-w*1.2)/down)
	y0 := top + (bottom-top-float64(rows-1)*stepY-w*1.2)/2 + w*0.6
	for row := range rows {
		m := n / rows // the first rows take what's left over
		if row < n%rows {
			m++
		}
		step := math.Min((span-w)/float64(max(m-1, 1)), w*1.15)
		turn := 5 + 7*float64(row)/down
		for k := range m {
			at := pt{W/2 + (float64(k)-float64(m-1)/2)*step + a.r.between(-w*0.03, w*0.03), y0 + float64(row)*stepY + a.r.between(-w*0.05, w*0.05)}
			a.leaf(list[k], at, w, a.r.between(-turn, turn))
		}
		list = list[m:]
	}
}

// leaf is one about at, a year's on the eleven others of its pad.
func (a *art) leaf(l Leaf, at pt, w, deg float64) {
	if !l.Year {
		a.paperLeaf(l, at, w*0.86, deg, true)
		return
	}
	deg /= 2
	for q := 11; q > 0; q-- {
		d := float64(q) * w * 0.011
		a.paperLeaf(Leaf{Year: true}, pt{at.x + d*0.5, at.y + d}, w*0.8, deg+float64((q*5)%4-1)*0.5, q == 11)
	}
	a.paperLeaf(l, at, w*0.86, deg, false)
}

// paperLeaf is a leaf's paper, w wide about at: a coloured strip at its head,
// its foot torn, blank with no name.
func (a *art) paperLeaf(l Leaf, at pt, w, deg float64, shadow bool) {
	h := w * 1.14
	x, y := at.x-w/2, at.y-h/2
	torn := func(e float64) path {
		ps := []pt{{x + e, y + e}, {x + w - e, y + e}, {x + w - e, y + h - e}}
		for i := 6; i > 0; i-- {
			ps = append(ps, pt{x + w*float64(i)/7, y + h - e - w*0.028*float64((i*3+int(at.x))%3)})
		}
		return poly(append(ps, pt{x + e, y + h - e})...).rot(at, deg)
	}
	if shadow {
		a.flat(torn(0).down(math.Max(7, w*0.05)), a.cast())
	}
	e := math.Min(4, w*0.03)
	for _, s := range a.edged(torn(0), torn(e), paper) {
		a.flat(s.d, s.fill)
	}
	band := claret
	if l.Year {
		band = marked
	}
	a.flat(rrect(x+e, y+e, w-2*e, h*0.23, 0).rot(at, deg), band)
	if l.Name == "" {
		return
	}
	for _, k := range []float64{0.27, 0.73} {
		a.flat(circle(x+w*k, y+h*0.125, w*0.042).rot(at, deg), paper)
	}
	s := storycard.Fit(l.Name, extraBold, w*0.58, 0, w*0.78)
	a.flat(letters(l.Name, at.x-storycard.Measure(l.Name, extraBold, s, 0)/2, y+h*0.61+s*0.36, s).rot(at, deg), ink)
}
