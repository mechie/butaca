package storycard

import (
	_ "embed"
	"image"
	"image/color"
	"math"
	"sort"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Weight is one of Figtree's, as the cards use it.
type Weight int

const (
	Regular   Weight = 400
	Bold      Weight = 700
	ExtraBold Weight = 800
)

// Align is which end of a Text its X is.
type Align int

const (
	Left Align = iota
	Center
	Right
)

// Text is a line of words on a card: X is its start, middle or end as
// Align says, Y its baseline, both in the picture's pixels. Track is
// extra space after each letter, as a share of the size.
type Text struct {
	X, Y, Size float64
	S          string
	Weight     Weight
	Align      Align
	Track      float64
	Color      color.RGBA
	// Halo, when set, rings the letters in a colour, to clear what they
	// lie over.
	Halo color.RGBA
}

// HaloWidth is how far past its letters a halo reaches, as a share of
// their size, and at least HaloLeast.
const (
	HaloWidth = 0.06
	HaloLeast = 11.0
)

// Box is the room t takes: its letters from the top of a capital to the
// baseline, or under it to a comma's tail.
func (t Text) Box() (x0, y0, x1, y1 float64) {
	w := Measure(t.S, t.Weight, t.Size, t.Track)
	x := t.X
	switch t.Align {
	case Center:
		x -= w / 2
	case Right:
		x -= w
	}
	return x, t.Y - capHeight*t.Size, x + w, t.Y + Tail(t.S)*t.Size
}

// Tail is how far under the baseline a comma in s reaches, at size 1.
func Tail(s string) float64 {
	if strings.Contains(s, ",") {
		return 0.115
	}
	return 0
}

// capHeight is a capital's, or a figure's, in Figtree.
const capHeight = 0.7

// perEm is how wide s is at size 1. A letter neither font has is taken
// as square: the page finds one for it, most often a Chinese or Japanese
// character, which is.
func perEm(s string, w Weight) float64 {
	const size = 1000
	f := face(w, size)
	sum := int64(0)  // as an Int26_6, which a very long title overflows
	prev := rune(-1) //nomutant:invert-negatives no letter kerns with rune 1
	for _, r := range s {
		if prev >= 0 { //nomutant:conditionals-boundary no text has rune 0
			sum += int64(f.Kern(prev, r))
		}
		if !drawable(r) {
			sum += size * 64
		} else if a, ok := f.GlyphAdvance(r); ok {
			sum += int64(a)
		}
		prev = r
	}
	return float64(sum) / 64 / size
}

// Measure is how wide s is at a size and tracking.
func Measure(s string, w Weight, size, track float64) float64 {
	return size * (perEm(s, w) + track*float64(len([]rune(s))))
}

// Fit is the size s fits width at, at most size.
func Fit(s string, w Weight, size, track, width float64) float64 {
	if full := Measure(s, w, size, track); full > width { //nomutant:conditionals-boundary at width, it is scaled by 1
		return size * width / full
	}
	return size
}

// Cut shortens s with an ellipsis until it fits width.
func Cut(s string, w Weight, size, width float64) string {
	if Measure(s, w, size, 0) <= width {
		return s
	}
	r := []rune(s)
	cut := func(n int) string { return strings.TrimRightFunc(string(r[:n]), unicode.IsSpace) + "…" }
	over := sort.Search(len(r), func(n int) bool { return Measure(cut(n), w, size, 0) > width })
	return cut(max(over-1, 0))
}

// Wrap breaks s at spaces into at most most lines no wider than width,
// the last one cut when there's more.
func Wrap(s string, w Weight, size, width float64, most int) []string {
	var out []string
	for _, word := range strings.Fields(s) {
		if n := len(out); n > 0 {
			line := out[n-1] + " " + word
			fits := Measure(line, w, size, 0) <= width
			if fits || n == most {
				out[n-1] = line
				if !fits { // the rest would only be cut
					break
				}
				continue
			}
		}
		out = append(out, word)
	}
	for i, l := range out {
		out[i] = Cut(l, w, size, width)
	}
	return out
}

var (
	//go:embed fonts/Figtree-Regular.ttf
	regularTTF []byte
	//go:embed fonts/Figtree-Bold.ttf
	boldTTF []byte
	//go:embed fonts/Figtree-ExtraBold.ttf
	extraBoldTTF []byte
)

// fonts are parsed once: each weight's Figtree, and the Go font with
// the same weight for what Figtree lacks (Greek, Cyrillic).
var fonts = sync.OnceValue(func() map[Weight][2]*opentype.Font {
	parse := func(b []byte) *opentype.Font {
		f, err := opentype.Parse(b)
		if err != nil {
			panic(err)
		}
		return f
	}
	goR, goB := parse(goregular.TTF), parse(gobold.TTF)
	return map[Weight][2]*opentype.Font{
		Regular:   {parse(regularTTF), goR},
		Bold:      {parse(boldTTF), goB},
		ExtraBold: {parse(extraBoldTTF), goB},
	}
})

// face is a weight at a size: Figtree, falling back to the Go font
// rune by rune.
func face(w Weight, size float64) font.Face {
	fs := fonts()[w]
	opts := &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone}
	main, err := opentype.NewFace(fs[0], opts)
	if err != nil {
		panic(err)
	}
	fallback, err := opentype.NewFace(fs[1], opts)
	if err != nil {
		panic(err)
	}
	kern := func(f *opentype.Font) float64 { return size * 64 / float64(f.UnitsPerEm()) }
	return &fallbackFace{main: main, fallback: fallback, mainKern: kern(fs[0]), fallbackKern: kern(fs[1])}
}

// fallbackFace draws a rune with main when it has it, else fallback.
type fallbackFace struct {
	main, fallback font.Face
	// opentype.Face.Kern gives a font's own units whatever its size;
	// these make them the size's.
	mainKern, fallbackKern float64
}

func (f *fallbackFace) pick(r rune) font.Face {
	if _, ok := f.main.GlyphAdvance(r); ok {
		return f.main
	}
	return f.fallback
}

func (f *fallbackFace) Close() error { return nil }

func (f *fallbackFace) Glyph(dot fixed.Point26_6, r rune) (image.Rectangle, image.Image, image.Point, fixed.Int26_6, bool) {
	return f.pick(r).Glyph(dot, r)
}

func (f *fallbackFace) GlyphBounds(r rune) (fixed.Rectangle26_6, fixed.Int26_6, bool) {
	return f.pick(r).GlyphBounds(r)
}

func (f *fallbackFace) GlyphAdvance(r rune) (fixed.Int26_6, bool) {
	return f.pick(r).GlyphAdvance(r)
}

func (f *fallbackFace) Kern(a, b rune) fixed.Int26_6 {
	fa := f.pick(a)
	if fa != f.pick(b) {
		return 0
	}
	k := f.mainKern
	if fa == f.fallback {
		k = f.fallbackKern
	}
	return fixed.Int26_6(math.Round(float64(fa.Kern(a, b)) * k))
}

func (f *fallbackFace) Metrics() font.Metrics { return f.main.Metrics() }

// Drawable says whether every letter of s can be drawn: Figtree or the
// Go font has it. A title in Japanese, say, can't.
func Drawable(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			continue
		}
		if !drawable(r) {
			return false
		}
	}
	return true
}

func drawable(r rune) bool {
	fs := fonts()[Regular]
	return has(fs[0], r) || has(fs[1], r)
}

func has(f *opentype.Font, r rune) bool {
	i, err := f.GlyphIndex(nil, r)
	return err == nil && i != 0
}

// drawText writes t on img, moved by dx and dy, in col.
func drawText(img *image.RGBA, f font.Face, t Text, col color.RGBA, dx, dy float64) {
	x0, _, _, _ := t.Box()
	dot := fixed.Point26_6{X: fixed.Int26_6((x0 + dx) * 64), Y: fixed.Int26_6((t.Y + dy) * 64)} //nomutant:arithmetic-base dx and dy go round a circle, either way
	track := fixed.Int26_6(t.Track * t.Size * 64)
	d := font.Drawer{Dst: img, Src: image.NewUniform(col), Face: f, Dot: dot}
	prev := rune(-1) //nomutant:invert-negatives no letter kerns with rune 1
	for _, r := range t.S {
		if prev >= 0 { //nomutant:conditionals-boundary no text has rune 0
			d.Dot.X += f.Kern(prev, r)
		}
		d.DrawString(string(r))
		d.Dot.X += track
		prev = r
	}
}

// Letters is the picture's size with only ts drawn on it, to keep other
// things off their shapes.
func Letters(ts []Text, height int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, Width, height))
	for _, t := range ts {
		t.Color = color.RGBA{A: 255}
		text(img, t)
	}
	return img
}

// Outline is the letters of s as curves from 0, 0 along the baseline, y
// down: a point starts a contour or draws a line, two a quadratic to the
// second, three a cubic to the third, and none closes the contour.
func Outline(s string, w Weight, size float64) [][][2]float64 {
	fs, f := fonts()[w], face(w, size)
	var out [][][2]float64
	var buf sfnt.Buffer
	x, prev := fixed.Int26_6(0), rune(-1)
	for _, r := range s {
		if prev >= 0 {
			x += f.Kern(prev, r)
		}
		prev = r
		from := fs[0]
		if !has(from, r) {
			from = fs[1]
		}
		i, err := from.GlyphIndex(&buf, r)
		if err != nil {
			continue
		}
		segs, err := from.LoadGlyph(&buf, i, fixed.Int26_6(size*64), nil)
		if err != nil {
			continue
		}
		for k, g := range segs {
			n := 1
			switch g.Op {
			case sfnt.SegmentOpMoveTo:
				if k > 0 {
					out = append(out, nil)
				}
			case sfnt.SegmentOpQuadTo:
				n = 2
			case sfnt.SegmentOpCubeTo:
				n = 3
			}
			pts := make([][2]float64, n)
			for j, p := range g.Args[:n] {
				pts[j] = [2]float64{float64(p.X+x) / 64, float64(p.Y) / 64}
			}
			out = append(out, pts)
		}
		if len(segs) > 0 {
			out = append(out, nil)
		}
		if a, ok := f.GlyphAdvance(r); ok {
			x += a
		}
	}
	return out
}
