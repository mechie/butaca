package storycard

import (
	"image"
	"image/color"
	"testing"
)

// inked is the box of pixels drawn in col.
func inked(img *image.RGBA, col color.RGBA) image.Rectangle {
	var r image.Rectangle
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			if img.RGBAAt(x, y) == col {
				r = r.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return r
}

// A Background's labels are written in the card's ink, each placed by
// its own end: left from X, centred on it, or ending at it; the baseline
// at Y.
func TestLabels(t *testing.T) {
	ink := color.RGBA{0x10, 0x20, 0x30, 0xff}
	for _, c := range []struct {
		align Align
		check func(r image.Rectangle) bool
	}{
		{Left, func(r image.Rectangle) bool { return r.Min.X >= 500 && r.Min.X < 510 }},
		{Center, func(r image.Rectangle) bool { return abs(r.Min.X+r.Max.X-1000) <= 6 }},
		{Right, func(r image.Rectangle) bool { return r.Max.X <= 501 && r.Max.X > 490 }},
	} {
		for _, bold := range []bool{false, true} {
			img := Render(Card{Ink: ink, Labels: []Label{{X: 500, Y: 1500, Size: 60, Text: "HHH", Align: c.align, Bold: bold}}})
			r := inked(img, ink)
			if r.Empty() || !c.check(r) || r.Max.Y > 1501 || r.Max.Y < 1495 || r.Dy() < 35 || r.Dy() > 50 {
				t.Errorf("align %d bold %v: label at %v", c.align, bold, r)
			}
		}
	}
	plain := Render(Card{Ink: ink, Labels: []Label{{X: 500, Y: 1500, Size: 60, Text: "HHH"}}})
	heavy := Render(Card{Ink: ink, Labels: []Label{{X: 500, Y: 1500, Size: 60, Text: "HHH", Bold: true}}})
	if count(plain, ink) >= count(heavy, ink) {
		t.Error("a bold label isn't heavier")
	}
}

// A label's place rounds to the nearest pixel.
func TestLabelsRound(t *testing.T) {
	ink := color.RGBA{0x10, 0x20, 0x30, 0xff}
	at := func(x, y float64) *image.RGBA {
		return Render(Card{Ink: ink, Labels: []Label{{X: x, Y: y, Size: 40, Text: "H"}}})
	}
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	f := face(regular, 40)
	defer f.Close()
	drawString(img, f, ink, 500, 1500, "H")
	want := inked(img, ink)
	if got := inked(at(500, 1500), ink); got != want {
		t.Errorf("at 500, 1500: %v, want %v", got, want)
	}
	for _, p := range [][2]float64{{500.4, 1500.4}, {499.6, 1499.6}} {
		if got := inked(at(p[0], p[1]), ink); got != want {
			t.Errorf("at %v: %v, want %v", p, got, want)
		}
	}
	if got := inked(at(500.6, 1500), ink); got == want {
		t.Error("500.6 rounds down")
	}
}

func count(img *image.RGBA, col color.RGBA) int {
	n := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] == col.R && img.Pix[i+1] == col.G && img.Pix[i+2] == col.B {
			n++
		}
	}
	return n
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
