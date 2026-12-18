package storycard

import (
	"image"
	"image/color"

	"golang.org/x/image/font"
)

// Label is a word a Background leaves for the picture to write, in the
// card's own font and ink: X is its start, middle or end as Align says,
// Y its baseline, both in the picture's pixels.
type Label struct {
	X, Y, Size float64
	Text       string
	Align      Align
	Bold       bool
}

// Align is which end of a Label its X is.
type Align int

const (
	Left Align = iota
	Center
	Right
)

// labels writes a Background's words over it.
func labels(img *image.RGBA, ls []Label, col color.RGBA) {
	for _, l := range ls {
		w := regular
		if l.Bold {
			w = bold
		}
		f := face(w, l.Size)
		x := l.X
		switch l.Align {
		case Center:
			x -= float64(font.MeasureString(f, l.Text).Ceil()) / 2
		case Right:
			x -= float64(font.MeasureString(f, l.Text).Ceil())
		}
		drawString(img, f, col, int(x+0.5), int(l.Y+0.5), l.Text)
		_ = f.Close()
	}
}
