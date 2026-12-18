// Package storycard draws a Wrapped card as a story-sized picture to
// share: 1080×1920, the Matinee dark colours, Figtree. It knows nothing
// of Butaca's data; the web package hands it the card's words, colours
// and covers.
package storycard

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"sort"
	"strings"
	"sync"
	"unicode"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// The picture's size: a phone story's.
const (
	Width  = 1080
	Height = 1920
)

// Card is what a picture shows, top to bottom: a kicker, a title, the
// big figure, a sentence, detail lines, then one visual (chips,
// columns, a strip of weeks, covers and facts, or people), and the
// footer at the bottom.
type Card struct {
	// Background, when there is one, is a Width×Height picture drawn
	// before anything else, in place of the plain colour.
	Background image.Image
	// Ink, when set, is the one colour of every word and rule over the
	// Background, which keeps its contrast with it. A chip's label and an
	// avatar's initial are on a colour of their own, and keep theirs.
	Ink color.RGBA
	// Labels are the Background's words, written over it in Ink.
	Labels  []Label
	Kicker  string
	Title   string
	Figure  string
	Line    string
	Details []string
	Chips   []Chip
	Columns []Column
	Strip   *Strip
	Covers  []Cover
	Facts   []Fact
	People  []Person
	Footer  string
}

// Strip is a year's weeks, each logged or not, with a run from week
// From to week To (none when From > To) labelled Label, and month
// letters under the weeks they start in.
type Strip struct {
	Weeks    []bool
	From, To int
	Label    string
	Months   []StripMonth
}

// StripMonth is a month's letter under a week.
type StripMonth struct {
	Week  int
	Label string
}

// Fact is a headline number: a label over a value.
type Fact struct {
	Label, Value string
}

// Person is a round photo with a name under it and a note under that;
// with no Image, Initial on a disc in Color.
type Person struct {
	Image   image.Image
	Initial string
	Color   color.RGBA
	Caption string
	Note    string
}

// Chip is a label in a colour, like a type and its count.
type Chip struct {
	Label string
	Color color.RGBA
}

// Column is one of a row of stacked columns, its Segments from the
// baseline up; Label goes under it and its total over it.
type Column struct {
	Label    string
	Segments []Segment
}

// Segment is part of a column.
type Segment struct {
	Value int
	Color color.RGBA
}

// Cover is a cover with a kicker and a caption under it; with no Image,
// a blank ticket in Color.
type Cover struct {
	Image   image.Image
	Kicker  string
	Caption string
	Color   color.RGBA
}

// Matinee's dark tokens (app.css).
var (
	bg     = color.RGBA{0x33, 0x30, 0x2c, 0xff}
	card   = color.RGBA{0x47, 0x42, 0x3c, 0xff}
	line   = color.RGBA{0x57, 0x51, 0x4a, 0xff}
	fg     = color.RGBA{0xf3, 0xee, 0xe8, 0xff}
	muted  = color.RGBA{0xc9, 0xbf, 0xb5, 0xff}
	accent = color.RGBA{0xf4, 0x98, 0xa7, 0xff}
)

var (
	//go:embed fonts/Figtree-Regular.ttf
	regularTTF []byte
	//go:embed fonts/Figtree-Bold.ttf
	boldTTF []byte
	//go:embed fonts/Figtree-ExtraBold.ttf
	extraBoldTTF []byte
)

type weight int

const (
	regular weight = iota
	bold
	extraBold
)

// fonts are parsed once: each weight's Figtree, and the Go font with
// the same weight for what Figtree lacks (Greek, Cyrillic).
var fonts = sync.OnceValue(func() [3][2]*opentype.Font {
	parse := func(b []byte) *opentype.Font {
		f, err := opentype.Parse(b)
		if err != nil {
			panic(err)
		}
		return f
	}
	goR, goB := parse(goregular.TTF), parse(gobold.TTF)
	return [3][2]*opentype.Font{
		{parse(regularTTF), goR},
		{parse(boldTTF), goB},
		{parse(extraBoldTTF), goB},
	}
})

// face is a weight at a size: Figtree, falling back to the Go font
// rune by rune.
func face(w weight, size float64) font.Face {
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
	return &fallbackFace{main: main, fallback: fallback}
}

// fallbackFace draws a rune with main when it has it, else fallback.
type fallbackFace struct{ main, fallback font.Face }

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
	if fa := f.pick(a); fa == f.pick(b) {
		return fa.Kern(a, b)
	}
	return 0
}

func (f *fallbackFace) Metrics() font.Metrics { return f.main.Metrics() }

// Drawable says whether every letter of s can be drawn: Figtree or the
// Go font has it. A title in Japanese, say, can't.
func Drawable(s string) bool {
	fs := fonts()[regular]
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			continue
		}
		if !has(fs[0], r) && !has(fs[1], r) {
			return false
		}
	}
	return true
}

func has(f *opentype.Font, r rune) bool {
	i, err := f.GlyphIndex(nil, r)
	return err == nil && i != 0
}

// The layout, in pixels. A card is three bands, the same on the page:
// its words at the top (to WordsEnd), its picture (to ArtEnd), and the
// footer. Words never run into the picture's band; covers and people
// move up into the words' band when the words leave room.
const (
	margin = 80
	inner  = Width - 2*margin
	topY   = 110
	// WordsEnd is where the words' band ends and the picture's begins.
	WordsEnd = 960
	// ArtEnd is where the picture's band ends and the footer's begins.
	ArtEnd  = 1716
	ruleY   = ArtEnd + 24
	footerY = ruleY + 88 // the footer's baseline
	artGap  = 64         // between the words and covers or people under them
)

// Render draws c.
func Render(c Card) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	fill(img, img.Bounds(), bg)
	if c.Background != nil {
		draw.Draw(img, img.Bounds(), c.Background, c.Background.Bounds().Min, draw.Over)
	}
	in := inkOf(c)
	labels(img, c.Labels, in.fg)
	lay(c, img)
	if c.Footer != "" {
		fill(img, image.Rect(margin, ruleY, Width-margin, ruleY+3), in.line)
		f := face(extraBold, 44)
		defer f.Close()
		drawString(img, f, in.muted, margin, footerY, c.Footer)
	}
	return img
}

// ImageSlots are where Render puts c's covers and photos, in order:
// covers, then people. A background drawn for c keeps its shapes out
// of them.
func ImageSlots(c Card) []image.Rectangle {
	return lay(c, nil).slots
}

// lay lays c out, drawing it on img unless img is nil.
func lay(c Card, img *image.RGBA) *pen {
	p := &pen{img: img, y: topY, ink: inkOf(c)}
	if c.Kicker != "" {
		p.text(c.Kicker, bold, 34, p.ink.muted, 1)
		p.y += 22
	}
	if c.Title != "" {
		p.text(strings.ToUpper(c.Title), extraBold, 42, p.ink.fg, 2)
		p.y += 14
	}
	if c.Figure != "" {
		p.text(c.Figure, extraBold, figureSize(c.Figure, inner), p.ink.accent, 2)
		p.y += 32
	}
	if c.Line != "" {
		p.text(c.Line, regular, 54, p.ink.fg, 4)
		p.y += 24
	}
	for _, d := range c.Details {
		if !p.whole(d, regular, 42, 3) {
			break
		}
		p.text(d, regular, 42, p.ink.muted, 3)
		p.y += 12
	}
	top := min(WordsEnd, p.y+artGap)
	switch {
	case len(c.Covers) > 0 || len(c.Facts) > 0:
		p.y = top
		if len(c.Covers) > 0 {
			p.covers(c.Covers, ArtEnd-40-factsHeight(c.Facts))
			p.y += 56
		}
		p.facts(c.Facts)
	case len(c.People) > 0:
		p.y = max(top, ArtEnd-40-peopleHeight(len(c.People)))
		p.people(c.People)
	case c.Strip != nil:
		p.y = ArtEnd - 20 - stripHeight
		p.strip(*c.Strip)
	case len(c.Columns) > 0:
		p.y = ArtEnd - 20 - columnsHeight
		p.columns(c.Columns)
	case len(c.Chips) > 0:
		p.y = max(WordsEnd, ArtEnd-40-chipsHeight(c.Chips))
		p.chips(c.Chips)
	}
	return p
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

// pen writes down the picture, y being the top of what comes next. With
// no img it only lays out, noting where pictures go in slots.
type pen struct {
	img   *image.RGBA
	y     int
	slots []image.Rectangle
	ink   ink
}

// ink is what words and rules are drawn in: the text, the quieter text,
// the figure, and rules.
type ink struct{ fg, muted, accent, line color.RGBA }

// inkOf is c's ink: its Ink for everything when set.
func inkOf(c Card) ink {
	if c.Ink.A != 0 {
		return ink{c.Ink, c.Ink, c.Ink, c.Ink}
	}
	return ink{fg, muted, accent, line}
}

func lineHeight(size float64) int { return int(size * 1.22) }

// text writes s wrapped to the inner width, at most lines lines (the
// last ending in "…" when it's cut), and no lower than WordsEnd.
func (p *pen) text(s string, w weight, size float64, col color.RGBA, lines int) {
	lh := lineHeight(size)
	lines = min(lines, (WordsEnd-p.y)/lh)
	if lines <= 0 {
		return
	}
	f := face(w, size)
	defer f.Close()
	ascent := f.Metrics().Ascent.Round()
	for _, l := range wrap(f, s, inner, lines) {
		drawString(p.img, f, col, margin, p.y+ascent, l)
		p.y += lh
	}
}

// whole says s fits in the words' band uncut.
func (p *pen) whole(s string, w weight, size float64, lines int) bool {
	f := face(w, size)
	defer f.Close()
	ls := wrap(f, s, inner, lines+1)
	return len(ls) <= lines && p.y+len(ls)*lineHeight(size) <= WordsEnd &&
		strings.Join(ls, " ") == strings.Join(strings.Fields(s), " ")
}

// FigureWidth is the size of c's big figure, as a share of the width
// inside the margins that it fits.
func FigureWidth(c Card) float64 { return figureSize(c.Figure, inner) / inner }

// figureSize is the big figure's size, to fit it on one line of width,
// smaller as it gets longer; past the smallest it wraps to two.
func figureSize(s string, width int) float64 {
	size := 240.0
	for ; size > 110; size -= 10 {
		f := face(extraBold, size)
		w := font.MeasureString(f, s).Ceil()
		f.Close()
		if w <= width {
			break
		}
	}
	return size
}

// wrap breaks s into lines no wider than width, at spaces (a word wider
// than a line is cut), at most max lines.
func wrap(f font.Face, s string, width, maxLines int) []string {
	words := strings.Fields(s)
	var out []string
	cur := ""
	i := 0
	for ; i < len(words); i++ {
		try := words[i]
		if cur != "" {
			try = cur + " " + words[i]
		}
		if font.MeasureString(f, try).Ceil() <= width {
			cur = try
			continue
		}
		if cur == "" {
			cur = cut(f, words[i], width)
			continue
		}
		out = append(out, cur)
		cur = ""
		i--
		if len(out) == maxLines {
			break
		}
	}
	if cur != "" && len(out) < maxLines { //nomutant:conditionals-boundary the loop only stops at maxLines lines with cur emptied
		out = append(out, cur)
	}
	// Stopped at maxLines, the word at i+1 and those after it are left out.
	if n := len(out); n > 0 && i+1 < len(words) {
		out[n-1] = cut(f, out[n-1]+"…", width)
	}
	return out
}

// cut shortens s with an ellipsis until it fits width.
func cut(f font.Face, s string, width int) string {
	if font.MeasureString(f, s).Ceil() <= width {
		return s
	}
	r := []rune(strings.TrimSuffix(s, "…"))
	fit := func(n int) string { return strings.TrimRightFunc(string(r[:n]), unicode.IsSpace) + "…" }
	n := sort.Search(len(r), func(n int) bool { return font.MeasureString(f, fit(n)).Ceil() > width }) - 1
	if n <= 0 {
		return "…"
	}
	return fit(n)
}

// drawString, fill and roundRect draw nothing on no picture, when a
// card is only laid out.
func drawString(img *image.RGBA, f font.Face, col color.RGBA, x, y int, s string) {
	if img == nil {
		return
	}
	d := font.Drawer{Dst: img, Src: image.NewUniform(col), Face: f, Dot: fixed.P(x, y)}
	d.DrawString(s)
}

func fill(img *image.RGBA, r image.Rectangle, col color.RGBA) {
	if img == nil {
		return
	}
	draw.Draw(img, r, image.NewUniform(col), image.Point{}, draw.Src)
}

// roundRect fills r with corners of radius rad.
func roundRect(img *image.RGBA, r image.Rectangle, rad float32, src image.Image) {
	if img == nil {
		return
	}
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

// Chips: rows of pills, a dot in the chip's colour before its label.
const (
	chipSize = 44.0
	chipH    = 88
	chipGap  = 20
)

func chipWidth(f font.Face, c Chip) int {
	return 40 + 24 + 18 + font.MeasureString(f, c.Label).Ceil() + 40
}

// chipRows lays chips out in rows of width.
func chipRows(chips []Chip, width int) [][]Chip {
	f := face(bold, chipSize)
	defer f.Close()
	var rows [][]Chip
	x := width + 1 //nomutant:arithmetic-base any chip is wider than 2, so the first starts a row either way
	for _, c := range chips {
		w := min(chipWidth(f, c), width)
		if x+w > width {
			rows = append(rows, nil)
			x = 0
		}
		rows[len(rows)-1] = append(rows[len(rows)-1], c)
		x += w + chipGap
	}
	return rows
}

func chipsHeight(chips []Chip) int {
	n := len(chipRows(chips, inner))
	return n*chipH + (n-1)*chipGap
}

func (p *pen) chips(chips []Chip) {
	f := face(bold, chipSize)
	defer f.Close()
	ascent := f.Metrics().Ascent.Round()
	for _, row := range chipRows(chips, inner) {
		x := margin
		for _, c := range row {
			w := min(chipWidth(f, c), inner)
			roundRect(p.img, image.Rect(x, p.y, x+w, p.y+chipH), chipH/2, image.NewUniform(card)) //nomutant:arithmetic-base roundRect clamps the radius to half the height
			dot := image.Rect(x+40, p.y+chipH/2-12, x+64, p.y+chipH/2+12)
			roundRect(p.img, dot, 12, image.NewUniform(c.Color))
			label := cut(f, c.Label, w-40-24-18-40)
			drawString(p.img, f, fg, x+40+24+18, p.y+(chipH-ascent)/2+ascent-4, label)
			x += w + chipGap
		}
		p.y += chipH + chipGap
	}
}

// Columns: a row of stacked columns over a baseline, each total over
// its column and its label under the baseline.
const columnsHeight = 560

func (p *pen) columns(cols []Column) {
	most := 0
	for _, c := range cols {
		most = max(most, total(c))
	}
	if most == 0 {
		return
	}
	top, base := p.y+60, p.y+columnsHeight-70
	slot := inner / len(cols)
	bar := slot * 4 / 5
	small := face(bold, 34)
	defer small.Close()
	for i, c := range cols {
		x := margin + i*slot + (slot-bar)/2
		y := base
		for _, s := range c.Segments {
			if s.Value <= 0 {
				continue
			}
			h := max(1, s.Value*(base-top)/most)
			fill(p.img, image.Rect(x, y-h, x+bar, y), s.Color)
			if y < base { // a gap from the type below, leaving this one showing
				fill(p.img, image.Rect(x, y-min(3, h-1), x+bar, y), bg)
			}
			y -= h
		}
		if n := total(c); n > 0 {
			label := itoa(n)
			drawString(p.img, small, p.ink.fg, x+(bar-font.MeasureString(small, label).Ceil())/2, y-14, label)
		}
		lw := font.MeasureString(small, c.Label).Ceil()
		drawString(p.img, small, p.ink.muted, x+(bar-lw)/2, base+52, c.Label)
	}
	fill(p.img, image.Rect(margin, base, Width-margin, base+3), p.ink.line)
	p.y += columnsHeight //nomutant:invert-assignments,remove-self-assignments nothing is drawn after the picture but the footer, at its own place
}

func total(c Column) int {
	n := 0
	for _, s := range c.Segments {
		n += s.Value
	}
	return n
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// Covers: a grid of 2:3 covers, three to a row, each with a kicker and
// a caption under it, as large as fits above bottom; covers with
// neither are one row.
const (
	coverGap     = 28
	rowGap       = 40
	kickerSize   = 30.0
	captionSize  = 36.0
	captionLines = 2
	coverMax     = 400
)

// coverGrid is the grid's columns and rows, its covers' width, and the
// height of the words under each.
func coverGrid(covers []Cover, height int) (cols, rows, w, words int) {
	kickers, captions := false, false
	for _, c := range covers {
		kickers = kickers || c.Kicker != ""
		captions = captions || c.Caption != ""
	}
	cols = min(len(covers), 3)
	if !kickers && !captions {
		cols = len(covers)
	}
	rows = (len(covers) + cols - 1) / cols
	if kickers {
		words = 16 + lineHeight(kickerSize)
	}
	if captions {
		words += 16 + captionLines*lineHeight(captionSize)
	}
	w = min(coverMax, (inner-(cols-1)*coverGap)/cols)
	w = min(w, ((height-(rows-1)*rowGap)/rows-words)*2/3)
	return cols, rows, max(w, 1), words
}

func (p *pen) covers(covers []Cover, bottom int) {
	if len(covers) > 6 { //nomutant:conditionals-boundary six cut to six is the same
		covers = covers[:6]
	}
	cols, rows, w, words := coverGrid(covers, bottom-p.y)
	h := w * 3 / 2
	kf, cf := face(bold, kickerSize), face(bold, captionSize)
	defer kf.Close()
	defer cf.Close()
	for i, c := range covers {
		x := margin + i%cols*(w+coverGap)
		y := p.y + i/cols*(h+words+rowGap)
		r := image.Rect(x, y, x+w, y+h)
		p.slots = append(p.slots, r)
		if p.img != nil {
			if c.Image != nil {
				scaled := image.NewRGBA(image.Rect(0, 0, w, h))
				xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), c.Image, coverCrop(c.Image.Bounds(), w, h), xdraw.Src, nil)
				roundRect(p.img, r, 14, &shifted{scaled, r.Min})
			} else {
				roundRect(p.img, r, 14, image.NewUniform(card))
				d := min(56, w/3)
				roundRect(p.img, image.Rect(x+(w-d)/2, y+(h-d)/2, x+(w+d)/2, y+(h+d)/2), float32(d)/2, image.NewUniform(c.Color)) //nomutant:arithmetic-base roundRect caps the radius at half the side
			}
		}
		y += h
		if c.Kicker != "" {
			y += 16
			drawString(p.img, kf, p.ink.muted, x, y+kf.Metrics().Ascent.Round(), cut(kf, c.Kicker, w))
			y += lineHeight(kickerSize)
		}
		if c.Caption != "" {
			y += 16
			for _, l := range wrap(cf, c.Caption, w, captionLines) {
				drawString(p.img, cf, p.ink.fg, x, y+cf.Metrics().Ascent.Round(), l)
				y += lineHeight(captionSize)
			}
		}
	}
	p.y += rows*(h+words) + (rows-1)*rowGap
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

// shifted is an image moved to start at off, for drawing a scaled cover
// through a mask at its place.
type shifted struct {
	*image.RGBA
	off image.Point
}

func (s *shifted) Bounds() image.Rectangle { return s.RGBA.Bounds().Add(s.off) }

func (s *shifted) At(x, y int) color.Color { return s.RGBA.At(x-s.off.X, y-s.off.Y) }

// People: a row of up to three discs from the left, a name under each
// and a note under that.
const (
	personGap = 48
	personMax = 280
	noteSize  = 32.0
)

func personWidth(n int) int {
	n = min(max(n, 1), 3)
	return min(personMax, (inner-(n-1)*personGap)/n)
}

func peopleHeight(n int) int {
	return personWidth(n) + 24 + captionLines*lineHeight(captionSize) + lineHeight(noteSize)
}

func (p *pen) people(people []Person) {
	if len(people) > 3 { //nomutant:conditionals-boundary three people cut to three are the same
		people = people[:3]
	}
	w := personWidth(len(people))
	f, nf := face(bold, captionSize), face(regular, noteSize)
	defer f.Close()
	defer nf.Close()
	initial := face(extraBold, float64(w)*0.42)
	defer initial.Close()
	ascent := f.Metrics().Ascent.Round()
	x := margin
	for _, c := range people {
		r := image.Rect(x, p.y, x+w, p.y+w)
		p.slots = append(p.slots, r)
		switch {
		case p.img == nil:
		case c.Image != nil:
			scaled := image.NewRGBA(image.Rect(0, 0, w, w))
			xdraw.CatmullRom.Scale(scaled, scaled.Bounds(), c.Image, coverCrop(c.Image.Bounds(), w, w), xdraw.Src, nil)
			roundRect(p.img, r, float32(w)/2, &shifted{scaled, r.Min}) //nomutant:arithmetic-base roundRect clamps the radius to half the side
		default:
			roundRect(p.img, r, float32(w)/2, image.NewUniform(c.Color)) //nomutant:arithmetic-base roundRect clamps the radius to half the side
			m := initial.Metrics()
			tw := font.MeasureString(initial, c.Initial).Round()
			base := p.y + (w+m.Ascent.Round()-m.Descent.Round())/2
			drawString(p.img, initial, fg, x+(w-tw)/2, base, c.Initial)
		}
		y := p.y + w + 24
		for _, l := range wrap(f, c.Caption, w, captionLines) {
			drawString(p.img, f, p.ink.fg, x, y+ascent, l)
			y += lineHeight(captionSize)
		}
		if c.Note != "" {
			drawString(p.img, nf, p.ink.muted, x, y+nf.Metrics().Ascent.Round(), cut(nf, c.Note, w))
		}
		x += w + personGap
	}
	p.y += peopleHeight(len(people))
}

// Strip: the year's weeks as a row of bars, short for a week with
// nothing, taller for one with something, tallest in the accent for the
// run, which has its label over it; month letters under the weeks they
// start in.
const (
	stripHeight = 440
	stripRun    = 280
	stripLogged = 140
	stripEmpty  = 10
)

func (p *pen) strip(s Strip) {
	n := len(s.Weeks)
	if n == 0 {
		return
	}
	base := p.y + stripHeight - 70
	pitch := float64(inner) / float64(n)
	bar := max(2, int(pitch*0.6))
	at := func(i int) int { return margin + int(float64(i)*pitch) }
	for i, logged := range s.Weeks {
		h, col := stripEmpty, p.ink.line
		switch {
		case i >= s.From && i <= s.To:
			h, col = stripRun, p.ink.accent
		case logged:
			h, col = stripLogged, p.ink.fg
		}
		fill(p.img, image.Rect(at(i), base-h, at(i)+bar, base), col)
	}
	small := face(bold, 34)
	defer small.Close()
	for _, m := range s.Months {
		lw := font.MeasureString(small, m.Label).Ceil()
		drawString(p.img, small, p.ink.muted, at(m.Week)+(bar-lw)/2, base+52, m.Label)
	}
	if s.Label != "" && s.From <= s.To {
		lw := font.MeasureString(small, s.Label).Ceil()
		mid := (at(s.From) + at(s.To) + bar) / 2
		x := min(max(margin, mid-lw/2), Width-margin-lw)
		drawString(p.img, small, p.ink.fg, x, base-stripRun-24, s.Label)
	}
	p.y += stripHeight
}

// Facts: label and value pairs, two to a row.
const (
	factLabel = 30.0
	factValue = 64.0
	factRow   = 30 + 10 + 78 + 36
)

func factsHeight(facts []Fact) int {
	return (len(facts) + 1) / 2 * factRow
}

func (p *pen) facts(facts []Fact) {
	lf, vf := face(bold, factLabel), face(extraBold, factValue)
	defer lf.Close()
	defer vf.Close()
	half := (inner - coverGap) / 2
	for i, f := range facts {
		x := margin + i%2*(half+coverGap)
		y := p.y + i/2*factRow
		drawString(p.img, lf, p.ink.muted, x, y+lf.Metrics().Ascent.Round(), cut(lf, strings.ToUpper(f.Label), half))
		drawString(p.img, vf, p.ink.fg, x, y+40+vf.Metrics().Ascent.Round(), cut(vf, f.Value, half))
	}
	p.y += factsHeight(facts)
}
