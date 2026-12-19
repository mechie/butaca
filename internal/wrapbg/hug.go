package wrapbg

import (
	"image"
	"math"

	"github.com/mechie/butaca/internal/storycard"
)

// hug is how far every part of a card is from its words: from the
// letters' own outline, with their holes and the gaps between them
// filled in, so that marks follow the words' shape without getting among
// them.
type hug struct {
	far  []float64
	rows int
}

// hug works in cells, and on a margin round the card, for the words'
// outline to be as open towards its edges as elsewhere.
const (
	cell      = 4
	hugMargin = 40                   // cells
	hugW      = W/cell + 2*hugMargin //nomutant:arithmetic-base more cells than the card has only take longer
	// hugFill is the radius of the disc that has to fit in a gap for it
	// to be open.
	hugFill = 74.0
)

// newHug measures from words, and from shapes drawn under or beside
// them, on a card h tall.
func newHug(h int, words []storycard.Text, shapes ...path) hug {
	img := storycard.Letters(words, h)
	for _, s := range shapes {
		fill(img, shape{d: s, fill: ink})
	}
	hugH := h/cell + 2*hugMargin //nomutant:arithmetic-base more cells than the card has only take longer
	from := make([]bool, hugW*hugH)
	for y := range h {
		for x := range W {
			if img.Pix[img.PixOffset(x, y)+3] > 127 { //nomutant:conditionals-boundary a hair of a pixel's edge either way
				from[(y/cell+hugMargin)*hugW+x/cell+hugMargin] = true
			}
		}
	}
	far := distances(from, hugH)
	// where a disc of hugFill clear of the words can be, and then what
	// none of them covers
	for i, d := range far {
		from[i] = d > hugFill //nomutant:conditionals-boundary no steps of a cell add up to exactly that
	}
	open := distances(from, hugH)
	for i, d := range open {
		from[i] = d > hugFill //nomutant:conditionals-boundary no steps of a cell add up to exactly that
	}
	return hug{distances(from, hugH), hugH}
}

// at is how far x, y is from the words; with none, far.
func (h hug) at(x, y float64) float64 {
	if h.far == nil {
		return math.Inf(1)
	}
	p := image.Pt(int(x)/cell+hugMargin, int(y)/cell+hugMargin)
	if !p.In(image.Rect(0, 0, hugW, h.rows)) {
		return math.Inf(1)
	}
	return h.far[p.Y*hugW+p.X]
}

// distances is how far each cell is from the nearest that from has, in
// the card's pixels, to within a few percent: in steps to a cell's
// neighbours, swept down and then up.
func distances(from []bool, hugH int) []float64 {
	d := make([]float64, len(from))
	for i, f := range from {
		if !f {
			d[i] = math.Inf(1)
		}
	}
	near := func(x, y, dx, dy int, step float64) {
		if nx, ny := x+dx, y+dy; nx >= 0 && nx < hugW && ny >= 0 && ny < hugH { //nomutant:conditionals-boundary the outermost cells are margin, off the card
			i := y*hugW + x
			d[i] = math.Min(d[i], d[ny*hugW+nx]+step*cell)
		}
	}
	sweep := func(x, y, s int) {
		near(x, y, -s, 0, 1)
		near(x, y, 0, -s, 1)
		near(x, y, -s, -s, math.Sqrt2)
		near(x, y, s, -s, math.Sqrt2)
	}
	for y := range hugH {
		for x := range hugW {
			sweep(x, y, 1)
		}
	}
	for y := hugH - 1; y >= 0; y-- { //nomutant:arithmetic-base,conditionals-boundary past the last cell is nothing to sweep, and the first is margin
		for x := hugW - 1; x >= 0; x-- { //nomutant:arithmetic-base,conditionals-boundary past the last cell is nothing to sweep, and the first is margin
			sweep(x, y, -1)
		}
	}
	return d
}
