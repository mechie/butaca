package wrapbg

import (
	"image/color"
	"math"
	"strconv"

	"github.com/mechie/butaca/internal/storycard"
)

// Slot is a month's place in the album, and whether a cover is stuck in
// it.
type Slot struct {
	Month string
	Full  bool
}

// album: a page of a ring binder with a place for each month, the cover of
// the game most played in it stuck there.
func (a *art) album(c Card) {
	size := 190.0
	for i, l := range c.Head {
		room := inner
		if i == 0 {
			room = corner - left // beside the share button
		}
		size = math.Min(size, fit(l, size, room, extraBold))
	}
	y := a.top(98) + size*capH
	const lead = 0.9
	var title []storycard.Text
	for i, l := range c.Head {
		title = append(title, a.text(left-8, y+float64(i)*size*lead, size, l, extraBold, start))
	}
	a.say("title", title...)
	a.binder(c.Slots, y+float64(len(c.Head)-1)*size*lead+84, a.low(1870))
}

// prints are the album's inks: a pale one for a place, a deeper one for
// what's printed on it.
var prints = [...][2]color.NRGBA{
	{hex("#fbe3a0"), hex("#d3a02c")},
	{hex("#cfe6fb"), hex("#6fa5d6")},
	{hex("#fad3d8"), hex("#dd8492")},
	{hex("#cdeedb"), hex("#62b98b")},
}

// place is where a sticker goes, w by h about at, printed in ink on
// tint: dashed round its edge, with the month's own motif.
func (a *art) place(at pt, w, h float64, month int, tint, print color.NRGBA) {
	x, y := at.x-w/2, at.y-h/2
	a.flat(rrect(x, y, w, h, 16), tint)
	a.flat(dashes(x+9, y+9, w-18, h-18, 11, 17, 11, 4.5), print)
	a.flat(motif(month).mapPts(func(q pt) pt { return pt{at.x + q.x*w*0.31, at.y + q.y*w*0.31} }), print)
}

// sticker is a cover on white paper, w by h about at. A peeling one has
// its lower right corner lifted off tint.
func (a *art) sticker(at pt, w, h, deg float64, peel bool, tint color.NRGBA) {
	const e, r = 9.0, 14.0
	x, y := at.x-w/2, at.y-h/2
	c := 0.0
	if peel {
		c = w * 0.25
	}
	cut := func(e float64) path { // the paper, less the corner lifted
		if !peel {
			return rrect(x+e, y+e, w-2*e, h-2*e, r-e/2)
		}
		return poly(pt{x + e, y + e}, pt{x + w - e, y + e}, pt{x + w - e, y + h - c}, pt{x + w - c, y + h - e}, pt{x + e, y + h - e})
	}
	a.over(shape{d: cut(0).rot(at, deg).by(pt{3, 10}), fill: a.cast()})
	a.over(shape{d: cut(0).rot(at, deg), fill: underCream}, shape{d: cut(2.5).rot(at, deg), fill: paper})
	a.pics = append(a.pics, Box{X: x + e, Y: y + e, W: w - 2*e, H: h - 2*e, Deg: deg, R: 8})
	if !peel {
		return
	}
	tri := func(ps ...pt) path { return poly(ps...).rot(at, deg) }
	var flap path
	flap.moveTo(x+w+1, y+h-c-1)
	flap.cubeTo(pt{x + w - c*0.35, y + h - c*1.02}, pt{x + w - c*0.75, y + h - c}, pt{x + w - c*0.98, y + h - c*0.98})
	flap.cubeTo(pt{x + w - c, y + h - c*0.75}, pt{x + w - c*1.02, y + h - c*0.35}, pt{x + w - c - 1, y + h + 1})
	flap.close()
	a.over(shape{d: tri(pt{x + w + 1, y + h - c}, pt{x + w + 1, y + h + 1}, pt{x + w - c, y + h + 1}), fill: tint},
		shape{d: flap.rot(at, deg).by(pt{-2, 9}), fill: a.cast()}, shape{d: flap.rot(at, deg), fill: hex("#fffdf8")},
		shape{d: tri(pt{x + w + 1, y + h - c - 1}, pt{x + w - c - 1, y + h + 1}, pt{x + w - c*0.8, y + h - c*0.42}, pt{x + w - c*0.42, y + h - c*0.8}), fill: hex("#e6ddcf")})
}

// slot is a month's place, the i-th, w by h about at.
func (a *art) slot(at pt, w, h float64, i int, s Slot, tint, print color.NRGBA) {
	a.place(at, w, h, i, tint, print)
	if !s.Full {
		return
	}
	deg := a.r.between(-3, 3)
	if math.Abs(deg) < 0.8 {
		deg += math.Copysign(1, deg)
	}
	a.sticker(pt{at.x + a.r.between(-5, 5), at.y + a.r.between(-5, 4)}, w-2, h-2, deg, i == 2 || i == 7 || i == 9, tint)
}

// binder: one page of a ring binder, its places numbered.
func (a *art) binder(slots []Slot, top, bottom float64) {
	const x0, x1 = 44.0, W - 44.0
	y0, y1 := top+44, bottom
	sheet := func(dx, dy, deg float64, f color.NRGBA) {
		d := rrect(x0, y0, x1-x0, y1-y0, 26).rot(pt{W / 2, y0}, deg).by(pt{dx, dy})
		a.flat(d.down(12), a.cast())
		a.flat(d, f)
	}
	sheet(0, 14, 1.0, hex("#8ec5ff"))
	sheet(0, 8, -0.7, hex("#f6c945"))
	sheet(0, 0, 0, cream)
	const n = 9
	for i := range n {
		x := x0 + (x1-x0)*(float64(i)+0.5)/n
		a.flat(rrect(x-17, y0+26, 34, 34, 9), tone(a.p.ground, -0.25, cream))
		a.flat(rrect(x-1, y0-34, 20, 86, 10), a.cast())
		a.flat(rrect(x-8, y0-42, 18, 88, 9), marked)
		a.flat(rrect(x-4, y0-34, 5, 66, 2.5), hex("#6d76a8"))
	}
	// a taller card has more room between the rows, not bigger covers
	const cols, rows = 3, 4
	pitch := (y1 - y0 - a.e - 92) / rows
	colW := (x1 - x0 - 36) / cols
	h := math.Min(pitch-30, (colW-82)/0.685)
	w := h * 0.685
	pitch += a.e / (rows - 1)
	for i, s := range slots {
		at := pt{x0 + 14 + colW*float64(i%cols+1) - w/2 - 4, y0 + 84 + float64(i/cols)*pitch + h/2}
		p := prints[i%4]
		a.slot(at, w, h, i, s, p[0], p[1])
		// a printed tab down its side
		tx, ty := at.x-w/2-38, at.y-h/2+12
		a.labels = append(a.labels, a.text(tx, ty+32, 40, strconv.Itoa(i+1), extraBold, middle), a.text(tx, ty+68, fit(s.Month, 31, 74, extraBold), s.Month, extraBold, middle))
	}
}

// dashes go round a rounded rectangle, on and off units long, t thick.
func dashes(x, y, w, h, r, on, off, t float64) path {
	var line []pt
	for _, c := range [][3]float64{{x + w - r, y + r, -90}, {x + w - r, y + h - r, 0}, {x + r, y + h - r, 90}, {x + r, y + r, 180}} {
		for i := range 7 {
			s, k := math.Sincos((c[2] + 15*float64(i)) * math.Pi / 180)
			line = append(line, pt{c[0] + r*k, c[1] + r*s})
		}
	}
	line = append(line, line[0])
	total := 0.0
	for i := 1; i < len(line); i++ {
		total += math.Hypot(line[i].x-line[i-1].x, line[i].y-line[i-1].y)
	}
	n := math.Round(total / (on + off))
	at := func(s float64) (pt, pt) { // a point along it and the way across
		for i := 1; i < len(line); i++ {
			a, b := line[i-1], line[i]
			d := math.Hypot(b.x-a.x, b.y-a.y)
			if s <= d || i == len(line)-1 {
				return pt{a.x + (b.x-a.x)*s/d, a.y + (b.y-a.y)*s/d}, pt{-(b.y - a.y) / d * t / 2, (b.x - a.x) / d * t / 2}
			}
			s -= d
		}
		return line[0], pt{}
	}
	var p path
	for i := range int(n) {
		var up, down []pt
		for k := range 4 {
			q, d := at(total/n*float64(i) + on*float64(k)/3)
			up, down = append(up, pt{q.x - d.x, q.y - d.y}), append(down, pt{q.x + d.x, q.y + d.y})
		}
		for k := 3; k >= 0; k-- {
			up = append(up, down[k])
		}
		p = append(p, poly(up...)...)
	}
	return p
}

// motif is what's printed where a month's sticker goes, from -1 to 1 each
// way: a thing found in games, twelve of them.
func motif(month int) path {
	join := func(ps ...path) (out path) {
		for _, p := range ps {
			out = append(out, p...)
		}
		return out
	}
	hole := func(x, y, r float64) path { return ellipse(x, y, r, r, true) }
	switch month {
	case 0: // a d-pad
		return join(poly(pt{-0.32, -0.95}, pt{0.32, -0.95}, pt{0.32, -0.32}, pt{0.95, -0.32}, pt{0.95, 0.32}, pt{0.32, 0.32}, pt{0.32, 0.95}, pt{-0.32, 0.95}, pt{-0.32, 0.32}, pt{-0.95, 0.32}, pt{-0.95, -0.32}, pt{-0.32, -0.32}), hole(0, 0, 0.2))
	case 1: // a heart
		var p path
		p.moveTo(0, 0.9)
		p.cubeTo(pt{-0.5, 0.45}, pt{-1, 0.1}, pt{-1, -0.35})
		p.cubeTo(pt{-1, -0.95}, pt{-0.25, -1.05}, pt{0, -0.45})
		p.cubeTo(pt{0.25, -1.05}, pt{1, -0.95}, pt{1, -0.35})
		p.cubeTo(pt{1, 0.1}, pt{0.5, 0.45}, pt{0, 0.9})
		p.close()
		return p
	case 2: // a key
		return join(ring(0, -0.55, 0.45, 0.2), rrect(-0.1, -0.15, 0.2, 1.15, 0.03), rrect(0.05, 0.45, 0.36, 0.17, 0.03), rrect(0.05, 0.78, 0.46, 0.17, 0.03)).rot(pt{}, 35)
	case 3: // a potion
		return join(rrect(-0.24, -1, 0.48, 0.2, 0.05), poly(pt{-0.17, -0.74}, pt{0.17, -0.74}, pt{0.17, -0.3}, pt{0.78, 0.72}, pt{0.66, 0.92}, pt{-0.66, 0.92}, pt{-0.78, 0.72}, pt{-0.17, -0.3}), hole(-0.18, 0.5, 0.15), hole(0.2, 0.2, 0.1), hole(0.28, 0.62, 0.08))
	case 4: // a mushroom
		var cap path
		cap.moveTo(-0.95, 0.12)
		cap.cubeTo(pt{-1, -1.2}, pt{1, -1.2}, pt{0.95, 0.12})
		cap.close()
		return join(cap, hole(-0.45, -0.25, 0.17), hole(0.12, -0.55, 0.17), hole(0.5, -0.15, 0.14), rrect(-0.34, 0.22, 0.68, 0.66, 0.2))
	case 5: // a sword
		return join(poly(pt{0, -1.15}, pt{0.17, -0.9}, pt{0.17, 0.3}, pt{-0.17, 0.3}, pt{-0.17, -0.9}), rrect(-0.5, 0.36, 1, 0.17, 0.06), rrect(-0.1, 0.57, 0.2, 0.34, 0.03), circle(0, 1.02, 0.15)).rot(pt{}, 40)
	case 6: // a ghost
		var p path
		p.moveTo(-0.75, 0.9)
		p.lineTo(-0.75, -0.2)
		p.cubeTo(pt{-0.75, -1.2}, pt{0.75, -1.2}, pt{0.75, -0.2})
		p.lineTo(0.75, 0.9)
		p.lineTo(0.5, 0.65)
		p.lineTo(0.25, 0.9)
		p.lineTo(0, 0.65)
		p.lineTo(-0.25, 0.9)
		p.lineTo(-0.5, 0.65)
		p.close()
		return join(p, ellipse(-0.27, -0.2, 0.14, 0.2, true), ellipse(0.27, -0.2, 0.14, 0.2, true))
	case 7: // a crown
		return join(poly(pt{-0.95, -0.6}, pt{-0.45, -0.05}, pt{0, -0.85}, pt{0.45, -0.05}, pt{0.95, -0.6}, pt{0.75, 0.45}, pt{-0.75, 0.45}), rrect(-0.75, 0.55, 1.5, 0.2, 0.05), circle(-0.95, -0.68, 0.11), circle(0, -0.95, 0.11), circle(0.95, -0.68, 0.11))
	case 8: // a gem
		return join(poly(pt{-0.55, -0.7}, pt{-0.08, -0.7}, pt{-0.36, -0.22}, pt{-0.97, -0.22}), poly(pt{0.08, -0.7}, pt{0.55, -0.7}, pt{0.97, -0.22}, pt{0.36, -0.22}), poly(pt{0, -0.6}, pt{0.24, -0.22}, pt{-0.24, -0.22}),
			poly(pt{-0.95, -0.1}, pt{-0.38, -0.1}, pt{-0.08, 0.82}), poly(pt{0.38, -0.1}, pt{0.95, -0.1}, pt{0.08, 0.82}), poly(pt{-0.26, -0.1}, pt{0.26, -0.1}, pt{0, 0.78}))
	case 9: // a bomb
		return join(circle(-0.12, 0.25, 0.68), ellipse(-0.36, 0.02, 0.16, 0.16, true), rrect(0.2, -0.55, 0.34, 0.3, 0.04).rot(pt{0.37, -0.4}, 42), sparkle(0.72, -0.74, 0.34))
	case 10: // a shield
		half := func(s float64) path {
			var p path
			p.moveTo(s*0.06, -0.9)
			p.cubeTo(pt{s * 0.3, -0.72}, pt{s * 0.55, -0.66}, pt{s * 0.82, -0.66})
			p.lineTo(s*0.82, 0)
			p.lineTo(s*0.06, 0)
			p.close()
			p.moveTo(s*0.06, 0.12)
			p.lineTo(s*0.8, 0.12)
			p.cubeTo(pt{s * 0.72, 0.55}, pt{s * 0.4, 0.82}, pt{s * 0.06, 0.98})
			p.close()
			return p
		}
		return join(half(-1), half(1))
	}
	// a cup
	var bowl path
	bowl.moveTo(-0.52, -0.85)
	bowl.lineTo(0.52, -0.85)
	bowl.cubeTo(pt{0.52, 0}, pt{0.35, 0.25}, pt{0, 0.3})
	bowl.cubeTo(pt{-0.35, 0.25}, pt{-0.52, 0}, pt{-0.52, -0.85})
	bowl.close()
	return join(bowl, ring(-0.6, -0.45, 0.32, 0.12), ring(0.6, -0.45, 0.32, 0.12), rrect(-0.09, 0.2, 0.18, 0.42, 0), rrect(-0.45, 0.62, 0.9, 0.26, 0.05))
}
