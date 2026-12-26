package wrapbg

import (
	"bytes"
	"fmt"
	"html/template"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"slices"
	"strings"

	"golang.org/x/image/vector"

	"github.com/mechie/butaca/internal/storycard"
)

// The grain: one fixed tile of light and dark specks, laid over the whole
// card, each speck at most grainAlpha opaque. The tile holds them at that
// strength, so the page, which loads it as a file (GrainPNG, served from
// /static/), and the share image, which composites the same pixels, show
// the same grain.
const (
	grainSize  = 240
	grainAlpha = 0.12
)

var grainTile = func() []color.NRGBA {
	r := newRNG("butaca-grain")
	t := make([]color.NRGBA, grainSize*grainSize)
	for i := range t {
		if r.float() > 0.35 { //nomutant:conditionals-boundary a draw of exactly 0.35 doesn't come; sparse specks: finer to the eye, smaller to store
			continue
		}
		v := r.float()*2 - 1
		if v < 0 { //nomutant:conditionals-boundary at 0 either speck is clear
			t[i] = color.NRGBA{0, 0, 0, speck(-v)}
		} else {
			t[i] = color.NRGBA{255, 255, 255, speck(v)}
		}
	}
	return t
}()

// speck is the opacity of a speck of strength v, from 0 to 1.
func speck(v float64) uint8 {
	return uint8(math.Round(v * grainAlpha * 255))
}

// GrainPNG is the grain tile, for the page to serve as a static file.
func GrainPNG() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, grainSize, grainSize))
	for i, c := range grainTile {
		img.SetNRGBA(i%grainSize, i/grainSize, c)
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img) // a bytes.Buffer doesn't fail
	return b.Bytes()
}

func colorAttr(c color.NRGBA) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// fillAttr paints a shape in c, with its opacity where it has one (a
// soft shadow's layers).
func fillAttr(c color.NRGBA) string {
	if c.A == 255 {
		return `fill="` + colorAttr(c) + `"`
	}
	return fmt.Sprintf(`fill="%s" fill-opacity="%.3f"`, colorAttr(c), float64(c.A)/255)
}

// svg starts one over the whole card.
func (d Drawing) svg(s *strings.Builder) {
	fmt.Fprintf(s, `<svg class="wrapbg" viewBox="0 0 %d %d" aria-hidden="true" focusable="false">`, W, d.H)
}

// Layer is the art right under picture i, over those before it, or, past
// the last picture, over them all; "" for none.
func (d Drawing) Layer(i int) template.HTML {
	if !d.layered(i) {
		return ""
	}
	var s strings.Builder
	d.svg(&s)
	for _, g := range d.groups {
		if g.layer == i+1 {
			for _, x := range g.shapes {
				fmt.Fprintf(&s, `<path d="%s" %s/>`, x.d.svg(), fillAttr(x.fill))
			}
		}
	}
	s.WriteString(`</svg>`)
	return template.HTML(s.String()) // #nosec G203 -- built here from numbers
}

// DrawLayer is Layer for the share image; nil for none.
func (d Drawing) DrawLayer(i int) func(*image.RGBA) {
	if !d.layered(i) {
		return nil
	}
	return func(img *image.RGBA) {
		for _, g := range d.groups {
			if g.layer == i+1 {
				for _, x := range g.shapes {
					fill(img, x)
				}
			}
		}
	}
}

func (d Drawing) layered(i int) bool {
	return slices.ContainsFunc(d.groups, func(g group) bool { return g.layer == i+1 })
}

// SVG is the art for the page, over the card's ground and grain (its
// CSS, with GrainPNG): shapes, and the art's own words. The page says
// those elsewhere to a screen reader.
func (d Drawing) SVG() template.HTML {
	var s strings.Builder
	d.svg(&s)
	for i, g := range d.groups {
		if g.layer > 0 {
			continue
		}
		if len(g.at) < 2 {
			to := pt{}
			if len(g.at) == 1 {
				to = g.at[0]
			}
			for _, x := range g.shapes {
				fmt.Fprintf(&s, `<path d="%s" %s/>`, x.d.by(to).svg(), fillAttr(x.fill))
			}
			continue
		}
		id := fmt.Sprintf("%s-g%d", d.key, i)
		fmt.Fprintf(&s, `<defs><g id="%s">`, id)
		for _, x := range g.shapes {
			fmt.Fprintf(&s, `<path d="%s" %s/>`, x.d.svg(), fillAttr(x.fill))
		}
		s.WriteString(`</g></defs>`)
		for _, q := range g.at {
			fmt.Fprintf(&s, `<use href="#%s" x="%s" y="%s"/>`, id, num(q.x), num(q.y))
		}
	}
	texts := append([]storycard.Text(nil), d.labels...)
	for _, b := range d.Words { // their halos only: the page writes them itself
		for _, t := range b.Lines {
			if t.Halo.A > 0 {
				halo := max(storycard.HaloLeast, t.Size*storycard.HaloWidth)
				svgText(&s, t, fmt.Sprintf(` fill="%[1]s" stroke="%[1]s" stroke-width="%[2]s" stroke-linejoin="round"`, colorAttr(color.NRGBA(t.Halo)), num(2*halo)))
			}
		}
	}
	for _, t := range texts {
		svgText(&s, t, fmt.Sprintf(` fill="%s"`, colorAttr(color.NRGBA(t.Color))))
	}
	s.WriteString(`</svg>`)
	return template.HTML(s.String()) // #nosec G203 -- built here from numbers, and escaped words
}

func svgText(s *strings.Builder, t storycard.Text, paint string) {
	anchor := map[storycard.Align]string{storycard.Left: "start", storycard.Center: "middle", storycard.Right: "end"}[t.Align]
	fmt.Fprintf(s, `<text x="%s" y="%s" font-size="%s" font-weight="%d" text-anchor="%s"`, num(t.X), num(t.Y), num(t.Size), t.Weight, anchor)
	if t.Track != 0 {
		fmt.Fprintf(s, ` letter-spacing="%.2f"`, t.Track*t.Size)
	}
	fmt.Fprintf(s, `%s>%s</text>`, paint, template.HTMLEscapeString(t.S))
}

// Image draws the art at the share image's size, 1080×1920: the ground,
// the shapes and the grain. The share image writes the words over it.
func (d Drawing) Image() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	draw.Draw(img, img.Bounds(), image.NewUniform(d.Ground), image.Point{}, draw.Src)
	for _, g := range d.groups {
		if g.layer > 0 {
			continue
		}
		at := g.at
		if len(at) == 0 {
			at = []pt{{}}
		}
		for _, q := range at {
			for _, s := range g.shapes {
				fill(img, shape{d: s.d.by(q), fill: s.fill})
			}
		}
	}
	grain(img)
	return img
}

// fill rasterizes a shape over only its own box, so the cost follows the
// shape's size rather than the card's.
func fill(img *image.RGBA, s shape) {
	minx, miny, maxx, maxy := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, sg := range s.d {
		for _, q := range sg.pts {
			minx, miny = math.Min(minx, q.x), math.Min(miny, q.y)
			maxx, maxy = math.Max(maxx, q.x), math.Max(maxy, q.y)
		}
	}
	if math.IsInf(minx, 0) {
		return
	}
	box := image.Rect(int(math.Floor(minx)), int(math.Floor(miny)), int(math.Ceil(maxx))+1, int(math.Ceil(maxy))+1).Intersect(img.Bounds())
	if box.Empty() {
		return
	}
	r := vector.NewRasterizer(box.Dx(), box.Dy())
	ox, oy := float64(box.Min.X), float64(box.Min.Y)
	at := func(q pt) (float32, float32) { return float32(q.x - ox), float32(q.y - oy) }
	for _, sg := range s.d {
		switch sg.op {
		case 'M':
			r.MoveTo(at(sg.pts[0]))
		case 'L':
			r.LineTo(at(sg.pts[0]))
		case 'C':
			ax, ay := at(sg.pts[0])
			bx, by := at(sg.pts[1])
			cx, cy := at(sg.pts[2])
			r.CubeTo(ax, ay, bx, by, cx, cy)
		case 'Z':
			r.ClosePath()
		}
	}
	r.Draw(img, box, image.NewUniform(s.fill), image.Point{})
}

func grain(img *image.RGBA) {
	for y := range H {
		for x := range W {
			g := grainTile[(y%grainSize)*grainSize+x%grainSize]
			if g.A == 0 {
				continue
			}
			a := float64(g.A) / 255
			i := img.PixOffset(x, y)
			for k, v := range [3]uint8{g.R, g.G, g.B} {
				d := float64(img.Pix[i+k])
				img.Pix[i+k] = uint8(math.Round(float64(v)*a + d*(1-a)))
			}
		}
	}
}
