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
	"strconv"
	"strings"

	"golang.org/x/image/vector"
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

// SVG is the art band for the page, its viewBox the band alone, so a box
// of the band's shape (W by ArtBottom-ArtTop) shows it as the share image
// does. The card under it takes the ground and the grain (GrainPNG); the
// SVG draws nothing a screen reader reads.
func (b Background) SVG() template.HTML {
	var s strings.Builder
	fmt.Fprintf(&s, `<svg class="wrapbg" viewBox="0 %d %d %d" aria-hidden="true" focusable="false">`, ArtTop, W, ArtBottom-ArtTop)
	for _, x := range b.shapes {
		fmt.Fprintf(&s, `<path d="%s" fill="%s"`, x.d.svg(), colorAttr(x.fill))
		if x.fill.A < 255 {
			fmt.Fprintf(&s, ` fill-opacity="%s"`, strconv.FormatFloat(math.Round(float64(x.fill.A)/255*1000)/1000, 'f', -1, 64))
		}
		s.WriteString("/>")
	}
	for _, l := range b.labels {
		fmt.Fprintf(&s, `<text x="%s" y="%s" font-size="%s" text-anchor="%s" fill="%s"`, num(l.X), num(l.Y), num(l.Size), l.Anchor, colorAttr(b.Text))
		if l.Bold {
			s.WriteString(` font-weight="700"`)
		}
		fmt.Fprintf(&s, `>%s</text>`, template.HTMLEscapeString(l.Text))
	}
	s.WriteString(`</svg>`)
	return template.HTML(s.String()) // #nosec G203 -- built here from numbers, and escaped words
}

// artBand is the band the art keeps to, in the share image as on the page.
var artBand = image.Rect(0, ArtTop, W, ArtBottom)

// Image draws the background at the share image's size, 1080×1920: the
// ground, the art's shapes and the grain; the share image draws the
// labels with its own font.
func (b Background) Image() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	draw.Draw(img, img.Bounds(), image.NewUniform(b.Ground), image.Point{}, draw.Src)
	for _, s := range b.shapes {
		fill(img, s)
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
	box := image.Rect(int(math.Floor(minx)), int(math.Floor(miny)), int(math.Ceil(maxx))+1, int(math.Ceil(maxy))+1).Intersect(artBand).Intersect(img.Bounds())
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
