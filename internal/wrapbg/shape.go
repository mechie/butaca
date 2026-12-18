package wrapbg

import (
	"image/color"
	"math"
	"strconv"
	"strings"
)

type pt struct{ x, y float64 }

// seg is one path command: M, L, C (two controls and an end) or Z.
type seg struct {
	op  byte
	pts []pt
}

type path []seg

func (p *path) moveTo(x, y float64) { *p = append(*p, seg{'M', []pt{{x, y}}}) }
func (p *path) lineTo(x, y float64) { *p = append(*p, seg{'L', []pt{{x, y}}}) }
func (p *path) cubeTo(a, b, c pt)   { *p = append(*p, seg{'C', []pt{a, b, c}}) }
func (p *path) close()              { *p = append(*p, seg{'Z', nil}) }

// shape is a path filled with one colour (A below 255 is see-through).
type shape struct {
	d    path
	fill color.NRGBA
	flat bool // drawn on its own piece of paper: no shadow of its own
	in   path // d less an edge, for a shape that may need one (cutPaper)
}

// kappa places a cubic's controls so four of them draw a circle.
const kappa = 0.5522847498

// ellipse draws clockwise, or anticlockwise when rev, so that a reversed
// one inside another cuts a hole (nonzero fill).
func ellipse(cx, cy, rx, ry float64, rev bool) path {
	kx, ky := rx*kappa, ry*kappa
	var p path
	p.moveTo(cx+rx, cy)
	if !rev {
		p.cubeTo(pt{cx + rx, cy + ky}, pt{cx + kx, cy + ry}, pt{cx, cy + ry})
		p.cubeTo(pt{cx - kx, cy + ry}, pt{cx - rx, cy + ky}, pt{cx - rx, cy})
		p.cubeTo(pt{cx - rx, cy - ky}, pt{cx - kx, cy - ry}, pt{cx, cy - ry})
		p.cubeTo(pt{cx + kx, cy - ry}, pt{cx + rx, cy - ky}, pt{cx + rx, cy})
	} else {
		p.cubeTo(pt{cx + rx, cy - ky}, pt{cx + kx, cy - ry}, pt{cx, cy - ry})
		p.cubeTo(pt{cx - kx, cy - ry}, pt{cx - rx, cy - ky}, pt{cx - rx, cy})
		p.cubeTo(pt{cx - rx, cy + ky}, pt{cx - kx, cy + ry}, pt{cx, cy + ry})
		p.cubeTo(pt{cx + kx, cy + ry}, pt{cx + rx, cy + ky}, pt{cx + rx, cy})
	}
	p.close()
	return p
}

func circle(cx, cy, r float64) path { return ellipse(cx, cy, r, r, false) }

// ring is a circle with a hole: w thick.
func ring(cx, cy, r, w float64) path {
	return append(ellipse(cx, cy, r, r, false), ellipse(cx, cy, r-w, r-w, true)...)
}

// pill is a rectangle with its short sides rounded right round.
func pill(x, y, w, h float64) path { return rrect(x, y, w, h, math.Inf(1)) }

// rrect is a rectangle with corners rounded by r, at most half its
// short side.
func rrect(x, y, w, h, r float64) path {
	r = math.Min(r, math.Min(w, h)/2)
	k := r * kappa
	var p path
	p.moveTo(x+r, y)
	p.lineTo(x+w-r, y)
	p.cubeTo(pt{x + w - r + k, y}, pt{x + w, y + r - k}, pt{x + w, y + r})
	p.lineTo(x+w, y+h-r)
	p.cubeTo(pt{x + w, y + h - r + k}, pt{x + w - r + k, y + h}, pt{x + w - r, y + h})
	p.lineTo(x+r, y+h)
	p.cubeTo(pt{x + r - k, y + h}, pt{x, y + h - r + k}, pt{x, y + h - r})
	p.lineTo(x, y+r)
	p.cubeTo(pt{x, y + r - k}, pt{x + r - k, y}, pt{x + r, y})
	p.close()
	return p
}

func poly(ps ...pt) path {
	var p path
	p.moveTo(ps[0].x, ps[0].y)
	for _, q := range ps[1:] {
		p.lineTo(q.x, q.y)
	}
	p.close()
	return p
}

// halfDisc is the top half of a circle.
func halfDisc(cx, cy, r float64) path {
	k := r * kappa
	var p path
	p.moveTo(cx-r, cy)
	p.cubeTo(pt{cx - r, cy - k}, pt{cx - k, cy - r}, pt{cx, cy - r})
	p.cubeTo(pt{cx + k, cy - r}, pt{cx + r, cy - k}, pt{cx + r, cy})
	p.close()
	return p
}

// sparkle is a four-pointed star with curved sides.
func sparkle(cx, cy, r float64) path {
	var p path
	p.moveTo(cx, cy-r)
	q := r * 0.12
	p.cubeTo(pt{cx + q, cy - q}, pt{cx + q, cy - q}, pt{cx + r, cy})
	p.cubeTo(pt{cx + q, cy + q}, pt{cx + q, cy + q}, pt{cx, cy + r})
	p.cubeTo(pt{cx - q, cy + q}, pt{cx - q, cy + q}, pt{cx - r, cy})
	p.cubeTo(pt{cx - q, cy - q}, pt{cx - q, cy - q}, pt{cx, cy - r})
	p.close()
	return p
}

// rot turns a path deg degrees about c.
func (p path) rot(c pt, deg float64) path {
	s, co := math.Sincos(deg * math.Pi / 180)
	return p.mapPts(func(q pt) pt {
		dx, dy := q.x-c.x, q.y-c.y
		return pt{c.x + dx*co - dy*s, c.y + dx*s + dy*co}
	})
}

// down is p moved down by dy.
func (p path) down(dy float64) path {
	return p.mapPts(func(q pt) pt { return pt{q.x, q.y + dy} })
}

func (p path) mapPts(f func(pt) pt) path {
	out := make(path, len(p))
	for i, s := range p {
		q := make([]pt, len(s.pts))
		for j, v := range s.pts {
			q[j] = f(v)
		}
		out[i] = seg{s.op, q}
	}
	return out
}

// num writes a coordinate to one decimal: plenty at 1080 wide.
func num(v float64) string {
	s := strconv.FormatFloat(math.Round(v*10)/10, 'f', 1, 64)
	s = strings.TrimSuffix(s, ".0")
	if s == "-0" {
		return "0"
	}
	return s
}

func (p path) svg() string {
	var b strings.Builder
	for _, s := range p {
		b.WriteByte(s.op)
		for i, q := range s.pts {
			if i > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(num(q.x))
			b.WriteByte(' ')
			b.WriteString(num(q.y))
		}
	}
	return b.String()
}
