package wrapbg

import (
	"image/color"
	"math"
	"strings"

	"github.com/mechie/butaca/internal/storycard"
)

// group is shapes drawn together, once as they are or, with at, once
// moved to each of its places: a year can be thousands of one mark.
type group struct {
	shapes []shape
	at     []pt
	layer  int // 0 under all the pictures, else right under the layer-th, or over them all
}

// art is a card being laid out: its shapes, back to front, its words and
// its pictures.
type art struct {
	p      palette
	r      *rng
	page   bool // for the page, not a picture
	groups []group
	labels []storycard.Text
	words  []Block
	pics   []Box
	tags   []storycard.Tag

	// h is how tall the card is, lead how much of its top is under the
	// story's marks and foot of its bottom under the phone's bar; e is
	// the room left over from the picture's layout.
	h, lead, foot, e float64
}

// top is a height in the picture's layout, on the card, for what hangs
// from the top; low for what stands on the foot; mid, between them.
func (a *art) top(y float64) float64 { return y + a.lead }
func (a *art) low(y float64) float64 { return y + a.lead + a.e }
func (a *art) mid(y float64) float64 { return y + a.lead + a.e/2 }

// The layout's margins, and the corner at the top right that is left for
// the share button or the picture's brand.
const (
	left   = 80.0
	right  = W - 80.0
	inner  = right - left
	corner = 710.0 // the corner's left
	under  = 200.0 // and its bottom

	shareX, shareY, shareR = W - shareY, 122.0, 66.0 // the button (app.css, .story-share)
)

var (
	paper  = hex("#fff8ec") // white paper, for marks that aren't a type's
	marked = hex("#191c38") // navy paper, for what the card's words point at
)

// edgeWidth is how wide a shape's edge is, at most.
const edgeWidth = 5.0

// tight is the tracking of words at display sizes.
const tight = -0.03

func rgba(c color.NRGBA) color.RGBA { return color.RGBA(c) } // both opaque here

// flat draws a shape with no shadow.
func (a *art) flat(d path, fill color.NRGBA) {
	a.groups = append(a.groups, group{shapes: []shape{{d: d, fill: fill}}})
}

// shade is the ground's, under a piece of paper.
func (a *art) shade() color.NRGBA {
	if a.p.text == cream {
		return color.NRGBA{0x0b, 0x0d, 0x1f, 255}
	}
	return tone(a.p.ground, -0.10, a.p.text)
}

// cast is a shadow that also falls on other paper, darkening whatever it
// lies on: over the ground, as deep as shade.
func (a *art) cast() color.NRGBA {
	g, c := a.p.ground, ink
	want, _, _ := oklab(a.shade())
	for c.A = 1; c.A < 128; c.A++ {
		if l, _, _ := oklab(over(g, c)); l <= want { //nomutant:conditionals-boundary no blend of bytes is exactly there
			break
		}
	}
	return c
}

// over is c laid on g.
func over(g, c color.NRGBA) color.NRGBA {
	t := float64(c.A) / 255
	mix := func(a, b uint8) uint8 { return uint8(math.Round(float64(a)*(1-t) + float64(b)*t)) }
	return color.NRGBA{mix(g.R, c.R), mix(g.G, c.G), mix(g.B, c.B), 255}
}

// edged is a shape in fill, with an edge where it would fade into the
// ground: in is d less the edge.
func (a *art) edged(d, in path, fill color.NRGBA) []shape {
	if contrast(luminance(fill), luminance(a.p.ground)) >= shapeContrast { //nomutant:conditionals-boundary an exact ratio doesn't come from bytes
		return []shape{{d: d, fill: fill}}
	}
	return []shape{{d: d, fill: a.edge(fill)}, {d: in, fill: fill}}
}

// edge is a deeper shade of a shape's colour, or of the ground's for
// white paper, that stands out from the ground.
func (a *art) edge(fill color.NRGBA) color.NRGBA {
	if fill == paper {
		fill = a.p.ground
	}
	return toneTo(fill, 0, a.p.ground, shapeContrast)
}

// tile is a piece of paper w by h with corners rounded by r, turned deg
// degrees, its shadow drop below it.
type tile struct {
	w, h, r, deg, edge, drop float64
}

func (t tile) shape(x, y float64) (d, in path) {
	c := pt{x + t.w/2, y + t.h/2}
	e := t.edge
	return rrect(x, y, t.w, t.h, t.r).rot(c, t.deg), rrect(x+e, y+e, t.w-2*e, t.h-2*e, math.Max(t.r-e, 0)).rot(c, t.deg)
}

// tile draws one.
func (a *art) tile(t tile, x, y float64, fill color.NRGBA) {
	d, in := t.shape(x, y)
	a.groups = append(a.groups, group{shapes: append([]shape{{d: d.down(t.drop), fill: a.shade()}}, a.edged(d, in, fill)...)})
}

// tiles draws many alike, fills[i] at at[i]: their shadows first, so
// none falls on its neighbour.
func (a *art) tiles(t tile, at []pt, fills []color.NRGBA) {
	if len(at) == 0 {
		return
	}
	d, in := t.shape(0, 0)
	a.groups = append(a.groups, group{shapes: []shape{{d: d.down(t.drop), fill: a.shade()}}, at: at})
	var order []color.NRGBA
	by := map[color.NRGBA][]pt{}
	for i, f := range fills {
		if by[f] == nil {
			order = append(order, f)
		}
		by[f] = append(by[f], at[i])
	}
	for _, f := range order {
		a.groups = append(a.groups, group{shapes: a.edged(d, in, f), at: by[f]})
	}
}

// text is a line of the card's words in its ink.
func (a *art) text(x, y, size float64, s string, w storycard.Weight, al storycard.Align) storycard.Text {
	t := storycard.Text{X: x, Y: y, Size: size, S: s, Weight: w, Align: al, Color: rgba(a.p.text)}
	if size >= 90 { //nomutant:conditionals-boundary nothing is asked for at exactly 90
		t.Track = tight
	}
	return t
}

// say adds a block of words.
func (a *art) say(role string, lines ...storycard.Text) {
	if len(lines) > 0 {
		a.words = append(a.words, Block{Role: role, Lines: lines})
	}
}

// fit is the size, at most size, that s fits width at.
func fit(s string, size, width float64, w storycard.Weight) float64 {
	track := 0.0
	if size >= 90 { //nomutant:conditionals-boundary nothing is asked for at exactly 90
		track = tight
	}
	got := storycard.Fit(s, w, size, track, width)
	if got < 90 { //nomutant:conditionals-boundary nothing fits at exactly 90
		got = storycard.Fit(s, w, size, 0, width) // as text sets it
	}
	return got
}

func wide(s string, size float64, w storycard.Weight) float64 {
	track := 0.0
	if size >= 90 { //nomutant:conditionals-boundary nothing is asked for at exactly 90
		track = tight
	}
	return storycard.Measure(s, w, size, track)
}

// kicker is the card's title, small, over its words.
func (a *art) kicker(s string, halo bool) {
	s = strings.ToUpper(s)
	const track = 0.08
	t := storycard.Text{X: left, Y: a.top(128), S: s, Weight: storycard.ExtraBold, Track: track, Color: rgba(a.p.text),
		Size: storycard.Fit(s, storycard.ExtraBold, 42, track, corner-left-60)}
	if halo {
		t.Halo = rgba(a.p.ground)
	}
	a.say("title", t)
}

// letter is a month's initial or a score at the foot of the card, on a
// disc of the ground to clear the column behind it.
func (a *art) letter(x, y float64, s string) {
	a.flat(circle(x, y-15, 32), a.p.ground)
	a.labels = append(a.labels, a.text(x, y, 42, s, storycard.ExtraBold, storycard.Center))
}

// cover keeps a place for a cover, with its shadow.
func (a *art) cover(b Box) {
	a.pics = append(a.pics, b)
	a.flat(rrect(b.X+4, b.Y+14, b.W, b.H, 16).rot(pt{b.X + b.W/2, b.Y + b.H/2}, b.Deg), a.shade())
}

// brand is the picture's mark in its top right corner: the year's name,
// and under it, as wide, the armchair and "butaca", in one shade of the
// ground.
type brand struct {
	words  []storycard.Text
	cx, cy float64 // the armchair's middle
	size   float64
}

func (a *art) brand(c Card) brand {
	const (
		width = 260.0
		chair = 1.22 // the armchair's size and the gap after it, to the letters'
		gap   = 0.25
	)
	tint := rgba(toneTo(a.p.ground, 0, a.p.ground, minContrast))
	year := a.text(right, 96, fit(c.Brand, 60, width, storycard.Bold), c.Brand, storycard.Bold, storycard.Right)
	size := width / (wide("butaca", 1, storycard.Bold) + chair + gap)
	b := brand{cx: right - width + chair*size/2, cy: 146, size: chair * size}
	name := a.text(right, b.cy+0.36*size, size, "butaca", storycard.Bold, storycard.Right)
	year.Color, name.Color = tint, tint
	b.words = []storycard.Text{year, name}
	return b
}

// corner draws the brand, on a picture.
func (a *art) corner(c Card) {
	if a.page {
		return
	}
	b := a.brand(c)
	if c.Kind == Best { // over its bands
		for i := range b.words {
			b.words[i].Halo = rgba(a.p.ground)
		}
		a.flat(circle(b.cx, b.cy, 0.7*b.size), a.p.ground)
	}
	a.labels = append(a.labels, b.words...)
	a.armchair(b.cx, b.cy, b.size, color.NRGBA(b.words[0].Color))
}

// armchair is the app's icon, size tall, about cx, cy.
func (a *art) armchair(cx, cy, size float64, fill color.NRGBA) {
	k := size / 310
	at := func(x, y float64) pt { return pt{cx + (x-256)*k, cy + (y-266)*k} }
	box := func(x, y, w, h, r, grow float64) path {
		q := at(x-grow, y-grow)
		return rrect(q.x, q.y, (w+2*grow)*k, (h+2*grow)*k, (r+grow)*k)
	}
	a.flat(box(150, 372, 32, 48, 11, 0), fill)
	a.flat(box(330, 372, 32, 48, 11, 0), fill)
	a.flat(box(156, 112, 200, 236, 64, 0), fill)
	for _, b := range [][5]float64{{166, 290, 180, 96, 30}, {100, 232, 84, 160, 42}, {328, 232, 84, 160, 42}} {
		a.flat(box(b[0], b[1], b[2], b[3], b[4], 8), a.p.ground)
		a.flat(box(b[0], b[1], b[2], b[3], b[4], 0), fill)
	}
	a.flat(poly(at(202, 218), at(244, 264), at(314, 183), at(294, 165), at(243, 224), at(222, 200)), a.p.ground)
}

// others are the light palettes but the card's own, each with a paler
// shade.
func (a *art) others() [][2]color.NRGBA {
	var out [][2]color.NRGBA
	for _, p := range []palette{yellow, pink, mint, sky} {
		if p.name != a.p.name {
			out = append(out, [2]color.NRGBA{p.ground, tone(p.ground, 0.08, ink)})
		}
	}
	return out
}
