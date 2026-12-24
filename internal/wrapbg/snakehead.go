package wrapbg

import (
	"image/color"
	"math"
)

// neck is where the streamer ends and its head begins: the two corners of
// its end, a little way in, so the head's outline starts on the strip's
// own edges and no seam shows between them.
type neck struct {
	up, down pt      // the strip's corners just inside its end
	o        pt      // the middle of its end
	deg      float64 // the way it's going
	g        float64 // half the head's height
	fill     color.NRGBA
}

// at is a point in the head's own terms, x along the neck and y across
// it, in halves of the head's height.
func (n neck) at(x, y float64) pt {
	s, c := math.Sincos(n.deg * math.Pi / 180)
	x, y = x*n.g, y*n.g
	return pt{n.o.x + x*c - y*s, n.o.y + x*s + y*c}
}

func (n neck) place(p path) path { return p.mapPts(func(q pt) pt { return n.at(q.x, q.y) }) }

// outline is the head's: from the neck's top corner through curves (two
// controls and an end each) back to its bottom one, its last pair of
// controls leading into it.
func (n neck) outline(curves ...pt) path {
	var p path
	p.moveTo(n.up.x, n.up.y)
	for i := 0; i+2 < len(curves); i += 3 {
		p.cubeTo(n.at(curves[i].x, curves[i].y), n.at(curves[i+1].x, curves[i+1].y), n.at(curves[i+2].x, curves[i+2].y))
	}
	k := len(curves) / 3 * 3
	p.cubeTo(n.at(curves[k].x, curves[k].y), n.at(curves[k+1].x, curves[k+1].y), n.down)
	p.close()
	return p
}

// head is the head's outline, its jaws open.
func (n neck) head() path {
	half := (n.down.y - n.up.y) / 2 / n.g // the neck, in the head's terms
	return n.outline(pt{0.35, -half}, pt{0.25, -1.12}, pt{0.95, -1.18}, pt{1.5, -1.24}, pt{1.8, -1.2}, pt{2.3, -1.24}, pt{2.75, -1.27}, pt{2.85, -0.8}, pt{2.45, -0.76},
		pt{1.7, -0.68}, pt{1.15, -0.4}, pt{1.0, 0.1}, pt{1.25, 0.55}, pt{1.7, 0.8}, pt{2.2, 0.85}, pt{2.6, 0.9}, pt{2.5, 1.28}, pt{2.0, 1.25},
		pt{1.0, 1.22}, pt{0.55, half + 0.15})
}

// bite draws the head, and the apple it's about to have.
func (a *art) bite(n neck) {
	put := func(p path, c color.NRGBA) { a.flat(n.place(p), c) }
	var m path // inside its mouth
	m.moveTo(0.9, 0.1)
	m.cubeTo(pt{0.9, -0.6}, pt{1.6, -0.95}, pt{2.1, -0.9})
	m.cubeTo(pt{1.65, -0.4}, pt{1.6, 0.5}, pt{1.95, 0.95})
	m.cubeTo(pt{1.4, 0.9}, pt{0.95, 0.6}, pt{0.9, 0.1})
	m.close()
	put(m, hex("#5c1226"))
	for _, x := range []float64{2.28, 1.88} { // its fangs
		put(poly(pt{x - 0.12, -0.85}, pt{x + 0.14, -0.88}, pt{x + 0.02, -0.42}), paper)
	}
	put(poly(pt{1.95, 0.92}, pt{2.18, 0.94}, pt{2.1, 0.58}), paper)
	a.flat(n.head(), n.fill)
	const x, y, r = 1.32, -0.74, 0.33 // its eye, on the apple
	put(circle(x, y, r), paper)
	put(circle(x+0.36*r, y+0.18*r, r*0.52), ink)
	put(circle(x+0.52*r, y-0.02*r, r*0.15), paper)
	put(ellipse(2.42, -1.02, 0.08, 0.055, false), tone(n.fill, -0.13, cream))
	at := n.at(2.88, 0.12)
	a.apple(at.x, at.y, 0.72*n.g)
}

// apple is one of cut paper, r in radius: a single body, broad at its
// shoulders, dimpled at its top and narrower at its foot.
func (a *art) apple(x, y, r float64) {
	at := func(dx, dy float64) pt { return pt{x + dx*r, y + dy*r} }
	var b path
	b.moveTo(x, y-0.66*r)
	b.cubeTo(at(0.22, -0.9), at(0.55, -0.98), at(0.78, -0.8))
	b.cubeTo(at(1.12, -0.52), at(1.1, 0.05), at(0.88, 0.45))
	b.cubeTo(at(0.7, 0.8), at(0.48, 1.0), at(0.26, 0.97))
	b.cubeTo(at(0.14, 0.95), at(0.1, 0.9), at(0, 0.9))
	b.cubeTo(at(-0.1, 0.9), at(-0.14, 0.95), at(-0.26, 0.97))
	b.cubeTo(at(-0.48, 1.0), at(-0.7, 0.8), at(-0.88, 0.45))
	b.cubeTo(at(-1.1, 0.05), at(-1.12, -0.52), at(-0.78, -0.8))
	b.cubeTo(at(-0.55, -0.98), at(-0.22, -0.9), at(0, -0.66))
	b.close()
	a.flat(b.down(r*0.2), a.cast())
	red := hex("#c22a3c")
	a.flat(b, red)
	var side path // the side away from the light
	side.moveTo(at(0.86, -0.72).x, at(0.86, -0.72).y)
	side.cubeTo(at(1.12, -0.45), at(1.08, 0.08), at(0.88, 0.45))
	side.cubeTo(at(0.7, 0.8), at(0.48, 1.0), at(0.26, 0.97))
	side.cubeTo(at(0.14, 0.95), at(0.1, 0.9), at(0, 0.9))
	side.cubeTo(at(0.62, 0.72), at(0.95, -0.05), at(0.86, -0.72))
	side.close()
	a.flat(side, hex("#98182f"))
	var dip path
	dip.moveTo(at(-0.36, -0.7).x, at(-0.36, -0.7).y)
	dip.cubeTo(at(-0.2, -0.76), at(-0.08, -0.72), at(0, -0.64))
	dip.cubeTo(at(0.08, -0.72), at(0.2, -0.76), at(0.36, -0.7))
	dip.cubeTo(at(0.22, -0.42), at(-0.22, -0.42), at(-0.36, -0.7))
	dip.close()
	a.flat(dip, hex("#7a1128"))
	var stem path
	stem.moveTo(at(-0.07, -0.56).x, at(-0.07, -0.56).y)
	stem.cubeTo(at(-0.06, -0.85), at(-0.02, -1.05), at(0.08, -1.24))
	stem.lineTo(at(0.24, -1.18).x, at(0.24, -1.18).y)
	stem.cubeTo(at(0.12, -1.0), at(0.08, -0.8), at(0.07, -0.56))
	stem.close()
	a.flat(stem, brown)
	var leaf, half path
	leaf.moveTo(at(0.1, -0.92).x, at(0.1, -0.92).y)
	leaf.cubeTo(at(0.2, -1.3), at(0.6, -1.42), at(0.98, -1.3))
	leaf.cubeTo(at(0.85, -0.95), at(0.45, -0.78), at(0.1, -0.92))
	leaf.close()
	half.moveTo(at(0.1, -0.92).x, at(0.1, -0.92).y)
	half.cubeTo(at(0.4, -1.02), at(0.7, -1.14), at(0.98, -1.3))
	half.cubeTo(at(0.85, -0.95), at(0.45, -0.78), at(0.1, -0.92))
	half.close()
	a.flat(leaf, hex("#2f7d45"))
	a.flat(half, hex("#1d5c33"))
	a.flat(ellipse(x-r*0.62, y-r*0.3, r*0.12, r*0.27, false).rot(pt{x - r*0.62, y - r*0.3}, 18), hex("#e4848c"))
}

// loop is an arrow going round, r in radius: played before.
func loop(x, y, r float64) path {
	const from, to, steps = -20.0, 270.0, 26
	w := r * 0.34
	var out, in []pt
	for i := range steps + 1 {
		s, c := math.Sincos((from + (to-from)*float64(i)/steps) * math.Pi / 180)
		out = append(out, pt{x + r*c, y + r*s})
		in = append(in, pt{x + (r-w)*c, y + (r-w)*s})
	}
	for i := len(in) - 1; i >= 0; i-- {
		out = append(out, in[i])
	}
	m := y - r + w/2
	return append(poly(out...), poly(pt{x - 1, m - r*0.55}, pt{x + r*0.72, m}, pt{x - 1, m + r*0.55})...)
}
