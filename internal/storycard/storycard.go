// Package storycard draws a Wrapped card as a story-sized picture to
// share, 1080×1920, from a layout of words and pictures over a
// background, and measures words in its font, so the layout (wrapbg) can
// fit them. It knows nothing of Butaca's data.
package storycard

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/math/f64"
	"golang.org/x/image/vector"
)

// The picture's size: a phone story's.
const (
	Width  = 1080
	Height = 1920
)

// Card is what a picture shows, back to front.
type Card struct {
	Background image.Image // 1080×1920
	Pics       []Pic
	Over       func(*image.RGBA) // draws over the pictures; nil for nothing
	Texts      []Text
	Tags       []Tag
}

// Pic is a cover or a photo: Image cropped to its box, in rounded
// corners or, when Round, a disc, turned Deg degrees about its middle.
// With no Image it's a blank in Fill: an Initial on a disc, or a ticket
// with a dot in Dot. Under draws what lies between it and the pictures
// before it.
type Pic struct {
	X, Y, W, H, Deg float64
	R               float64 // its corners' radius; 0 for a cover's
	Round           bool
	Under           func(*image.RGBA)
	Image           image.Image
	Fill, Dot       color.RGBA
	Initial         string
}

// Tag is a few letters on a patch of paper, over a picture's corner.
type Tag struct {
	X, Y, W, H, R float64
	Fill          color.RGBA
	Text          Text
}

// Render draws c.
func Render(c Card) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	draw.Draw(img, img.Bounds(), c.Background, c.Background.Bounds().Min, draw.Src)
	for _, t := range c.Texts { // first, so no line's halo lies over another line
		halo(img, t)
	}
	for _, p := range c.Pics {
		if p.Under != nil {
			p.Under(img)
		}
		pic(img, p)
	}
	if c.Over != nil {
		c.Over(img)
	}
	for _, t := range c.Texts {
		text(img, t)
	}
	for _, t := range c.Tags {
		roundRect(img, rect(t.X, t.Y, t.W, t.H), float32(t.R), image.NewUniform(t.Fill))
		text(img, t.Text)
	}
	return img
}

// JPEG encodes a rendered card: photos, covers and drawn backgrounds
// keep their grain at a fraction of a PNG's size.
func JPEG(c Card) ([]byte, error) {
	var b bytes.Buffer
	err := jpeg.Encode(&b, Render(c), &jpeg.Options{Quality: jpegQuality})
	return b.Bytes(), err
}

// jpegQuality keeps text edges clean on a phone's screen, at about a
// third of a megabyte for a card in grain.
const jpegQuality = 80

func text(img *image.RGBA, t Text) {
	f := face(t.Weight, t.Size)
	defer f.Close()
	drawText(img, f, t, t.Color, 0, 0)
}

// halo draws t's halo: its letters, stamped round a circle.
func halo(img *image.RGBA, t Text) {
	if t.Halo.A == 0 {
		return
	}
	f := face(t.Weight, t.Size)
	defer f.Close()
	r := max(HaloLeast, t.Size*HaloWidth)
	const turns = 32
	for i := range turns {
		s, c := math.Sincos(2 * math.Pi * float64(i) / turns)
		drawText(img, f, t, t.Halo, r*c, r*s)
	}
	drawText(img, f, t, t.Halo, 0, 0)
}

func rect(x, y, w, h float64) image.Rectangle {
	r := func(v float64) int { return int(math.Round(v)) }
	return image.Rect(r(x), r(y), r(x+w), r(y+h))
}

const coverRadius = 16

func pic(img *image.RGBA, p Pic) {
	box := rect(0, 0, p.W, p.H)
	w, h := box.Dx(), box.Dy()
	face1 := image.NewRGBA(box)
	rad := float32(coverRadius)
	if p.R > 0 {
		rad = float32(p.R)
	}
	if p.Round {
		rad = float32(w)
	}
	if p.Image != nil {
		scaled := image.NewRGBA(box)
		xdraw.CatmullRom.Scale(scaled, box, p.Image, coverCrop(p.Image.Bounds(), w, h), xdraw.Src, nil)
		roundRect(face1, box, rad, scaled)
	} else {
		roundRect(face1, box, rad, image.NewUniform(p.Fill))
		if p.Initial != "" {
			text(face1, Text{X: p.W / 2, Y: p.H/2 + 0.42*p.W*capHeight/2, Size: 0.42 * p.W, S: p.Initial, Weight: ExtraBold, Align: Center, Color: p.Dot})
		} else {
			d := p.W / 5
			roundRect(face1, rect((p.W-d)/2, (p.H-d)/2, d, d), float32(d), image.NewUniform(p.Dot))
		}
	}
	if p.Deg == 0 {
		draw.Draw(img, box.Add(rect(p.X, p.Y, 0, 0).Min), face1, image.Point{}, draw.Over)
		return
	}
	s, c := math.Sincos(p.Deg * math.Pi / 180)
	cx, cy := p.X+p.W/2, p.Y+p.H/2
	xdraw.CatmullRom.Transform(img, f64.Aff3{
		c, -s, cx - c*p.W/2 + s*p.H/2,
		s, c, cy - s*p.W/2 - c*p.H/2,
	}, face1, box, xdraw.Over, nil)
}

// roundRect fills r with corners of radius rad.
func roundRect(img draw.Image, r image.Rectangle, rad float32, src image.Image) {
	w, h := float32(r.Dx()), float32(r.Dy())
	rad = min(rad, w/2, h/2)
	z := vector.NewRasterizer(r.Dx(), r.Dy())
	const k = 0.5523 // a quarter circle's Bézier handles
	z.MoveTo(rad, 0)
	z.LineTo(w-rad, 0)
	z.CubeTo(w-rad+k*rad, 0, w, rad-k*rad, w, rad)
	z.LineTo(w, h-rad)
	z.CubeTo(w, h-rad+k*rad, w-rad+k*rad, h, w-rad, h)
	z.LineTo(rad, h)
	z.CubeTo(rad-k*rad, h, 0, h-rad+k*rad, 0, h-rad)
	z.LineTo(0, rad)
	z.CubeTo(0, rad-k*rad, rad-k*rad, 0, rad, 0)
	z.ClosePath()
	z.Draw(img, r, src, r.Min)
}

// coverCrop is the middle of b in a w×h shape.
func coverCrop(b image.Rectangle, w, h int) image.Rectangle {
	bw, bh := b.Dx(), b.Dy()
	// Wider: cut the sides.
	if bw*h > bh*w { //nomutant:conditionals-boundary the same shape crops to itself either way
		cw := max(1, bh*w/h)
		x := b.Min.X + (bw-cw)/2
		return image.Rect(x, b.Min.Y, x+cw, b.Max.Y)
	}
	ch := max(1, bw*h/w)
	y := b.Min.Y + (bh-ch)/2
	return image.Rect(b.Min.X, y, b.Max.X, y+ch)
}
