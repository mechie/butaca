package storycard

import (
	"image"
	"image/color"
	"math"
	"testing"
)

// Letters as curves lie where they're written.
func TestOutline(t *testing.T) {
	for _, s := range []string{"8", "17", "+104", "Ж", "1 8", "AVATAR"} {
		img := image.NewRGBA(image.Rect(0, 0, 400, 140))
		text(img, Text{X: 10, Y: 120, Size: 100, S: s, Weight: ExtraBold, Color: color.RGBA{A: 255}})
		want := image.Rectangle{}
		for y := range 140 {
			for x := range 400 {
				if img.RGBAAt(x, y).A > 127 {
					want = want.Union(image.Rect(x, y, x+1, y+1))
				}
			}
		}
		x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
		open, contours := false, 0
		for _, g := range Outline(s, ExtraBold, 100) {
			if len(g) == 0 {
				if !open {
					t.Errorf("%q: closes nothing", s)
				}
				open = false
				contours++
				continue
			}
			open = true
			p := g[len(g)-1]
			x0, y0 = math.Min(x0, p[0]+10), math.Min(y0, p[1]+120)
			x1, y1 = math.Max(x1, p[0]+10), math.Max(y1, p[1]+120)
		}
		if open || contours == 0 {
			t.Errorf("%q: %d contours, the last open %t", s, contours, open)
		}
		for _, d := range []float64{x0 - float64(want.Min.X), y0 - float64(want.Min.Y), x1 - float64(want.Max.X), y1 - float64(want.Max.Y)} {
			if math.Abs(d) > 1.5 {
				t.Errorf("%q: %.1f,%.1f to %.1f,%.1f; written at %v", s, x0, y0, x1, y1, want)
				break
			}
		}
	}
}
