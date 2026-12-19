package storycard

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"slices"
	"strings"
	"testing"
)

var (
	white = color.RGBA{255, 255, 255, 255}
	black = color.RGBA{0, 0, 0, 255}
	red   = color.RGBA{255, 0, 0, 255}
	blue  = color.RGBA{0, 0, 255, 255}
)

func TestMeasure(t *testing.T) {
	t.Parallel()
	one := Measure("Movies", Bold, 100, 0)
	if two := Measure("Movies", Bold, 200, 0); math.Abs(two-2*one) > 1e-9 || one < 200 {
		t.Errorf("twice the size is %v, once %v", two, one)
	}
	if got := Measure("Movies", Bold, 100, 0.1); math.Abs(got-one-60) > 1e-9 {
		t.Errorf("tracked by a tenth: %v, want %v", got, one+60)
	}
	if Measure("Movies", Regular, 100, 0) >= one {
		t.Error("the regular weight is as wide as the bold")
	}
	// Figtree pulls a V 78 thousandths of its size under an A
	apart := Measure("A", Bold, 100, 0) + Measure("V", Bold, 100, 0)
	if got := apart - Measure("AV", Bold, 100, 0); math.Abs(got-7.8) > 0.05 {
		t.Errorf("AV is kerned by %v", got)
	}
	// letters neither font has are squares, as Japanese ones are
	if got := Measure("山田", Bold, 100, 0); got != 200 {
		t.Errorf("two squares: %v", got)
	}
	// the fallback font's letters have their own widths
	if got := Measure("ЖЖ", Bold, 100, 0); got <= 0 || got == 200 {
		t.Errorf("Cyrillic: %v", got)
	}
}

func TestBox(t *testing.T) {
	t.Parallel()
	x := Text{X: 100, Y: 200, Size: 100, S: "Movies", Weight: Bold}
	w := Measure("Movies", Bold, 100, 0)
	for al, want := range map[Align]float64{Left: 100, Center: 100 - w/2, Right: 100 - w} {
		x.Align = al
		if x0, y0, x1, y1 := x.Box(); math.Abs(x0-want) > 1e-9 || math.Abs(x1-want-w) > 1e-9 || y0 != 130 || y1 != 200 {
			t.Errorf("align %d: %v, %v to %v, %v", al, x0, y0, x1, y1)
		}
	}
	x.S = "1,784"
	if _, _, _, y1 := x.Box(); math.Abs(y1-211.5) > 1e-9 {
		t.Errorf("a comma's tail ends at %v", y1)
	}
}

func TestFitCutWrap(t *testing.T) {
	t.Parallel()
	const s = "The Extraordinarily Long Voyage Home"
	full := Measure(s, Bold, 50, 0)
	if got := Fit(s, Bold, 50, 0, full); got != 50 {
		t.Errorf("a line that fits shrank to %v", got)
	}
	if got := Fit(s, Bold, 50, 0, full/2); math.Abs(Measure(s, Bold, got, 0)-full/2) > 1e-6 {
		t.Errorf("a line twice too long: %v", got)
	}
	if got := Cut(s, Bold, 50, full); got != s {
		t.Errorf("a line that fits was cut: %q", got)
	}
	// cut as late as fits, and at a word without its space
	width := Measure("The Extraordinarily…", Bold, 50, 0)
	if got := Cut(s, Bold, 50, width); got != "The Extraordinarily…" {
		t.Errorf("cut to %q", got)
	}
	if got := Cut(s, Bold, 50, 1); got != "…" {
		t.Errorf("no room: %q", got)
	}
	// as much of it as fits, of any length
	for _, long := range []string{strings.Repeat("a", 5000), strings.Repeat("a ", 5000), strings.Repeat("a", 70000)} {
		got := strings.TrimSuffix(Cut(long, Bold, 50, 400), "…")
		if !strings.HasPrefix(long, got) || Measure(got+"…", Bold, 50, 0) > 400 || Measure(strings.TrimSpace(long[:len(got)+2])+"…", Bold, 50, 0) <= 400 {
			t.Errorf("%d letters cut to %q", len(long), got)
		}
		if got := Wrap(long, Bold, 50, 400, 2); got[len(got)-1] != Cut(long, Bold, 50, 400) {
			t.Errorf("%d letters wrapped to %q", len(long), got)
		}
	}
	room := Measure("Extraordinarily", Bold, 50, 0)
	if got := Wrap("Long Voyage", Bold, 50, Measure("Long Voyage", Bold, 50, 0), 2); len(got) != 1 {
		t.Errorf("a line that just fits broke: %q", got)
	}
	if got, want := Wrap(s, Bold, 50, room, 4), []string{"The", "Extraordinarily", "Long Voyage", "Home"}; !slices.Equal(got, want) {
		t.Errorf("wrapped to %q, want %q", got, want)
	}
	if got := Wrap(s, Bold, 50, room, 2); len(got) != 2 || got[0] != "The" || !strings.HasSuffix(got[1], "…") || Measure(got[1], Bold, 50, 0) > room {
		t.Errorf("in two lines at most: %q", got)
	}
	if got := Wrap("  ", Bold, 50, 100, 3); got != nil {
		t.Errorf("nothing wrapped to %q", got)
	}
}

func TestDrawable(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]bool{"Pel·lícules": true, "Жук": true, "two\nlines": true, "": true, "a\ab": true, "山田": false, "Film 山": false} {
		if got := Drawable(s); got != want {
			t.Errorf("Drawable(%q) = %v", s, got)
		}
	}
}

// plain is a card with nothing on it but white.
func plain() Card { return Card{Background: image.NewUniform(white)} }

// inked is the box of what isn't white in img.
func inked(img *image.RGBA) image.Rectangle {
	var r image.Rectangle
	for y := range Height {
		for x := range Width {
			if img.RGBAAt(x, y) != white {
				r = r.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return r
}

// Words are drawn in the room they were measured at, on their baseline.
func TestRenderText(t *testing.T) {
	t.Parallel()
	for _, al := range []Align{Left, Center, Right} {
		c := plain()
		x := Text{X: 540, Y: 900, Size: 200, S: "HIH", Weight: ExtraBold, Align: al, Color: black}
		c.Texts = []Text{x}
		got := inked(Render(c))
		x0, y0, x1, y1 := x.Box()
		for what, d := range map[string]float64{"left": float64(got.Min.X) - x0, "right": x1 - float64(got.Max.X)} {
			if d < 0 || d > 25 { // the letters' own sides
				t.Errorf("align %d: %s is %v off", al, what, d)
			}
		}
		if math.Abs(float64(got.Min.Y)-y0) > 2 || math.Abs(float64(got.Max.Y)-y1) > 2 {
			t.Errorf("align %d: from %d to %d, want %v to %v", al, got.Min.Y, got.Max.Y, y0, y1)
		}
	}
	c := plain()
	c.Texts = []Text{{X: 100, Y: 900, Size: 100, S: "HH", Weight: Bold, Color: black}}
	near := inked(Render(c))
	c.Texts[0].Track = 0.5
	if far := inked(Render(c)); far.Dx() != near.Dx()+50 {
		t.Errorf("tracked by 50: %d wide, %d without", far.Dx(), near.Dx())
	}
	// kerned as measured
	c.Texts[0] = Text{X: 40, Y: 900, Size: 250, S: "AVAVA", Weight: Bold, Color: black}
	if got, want := float64(inked(Render(c)).Dx()), Measure("AVAVA", Bold, 250, 0); math.Abs(got-want) > 10 {
		t.Errorf("AVAVA is %v wide, measured %v", got, want)
	}
}

// A halo reaches past its letters, as the page's stroke does, and never
// over another line.
func TestRenderHalo(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ size, reach float64 }{{400, 24}, {100, HaloLeast}} {
		card := plain()
		card.Texts = []Text{{X: 300, Y: 900, Size: c.size, S: "H", Weight: Bold, Color: black}}
		bare := inked(Render(card))
		card.Texts[0].Halo = red
		if got := inked(Render(card)); math.Abs(float64(bare.Min.X-got.Min.X)-c.reach) > 1 || math.Abs(float64(got.Max.Y-bare.Max.Y)-c.reach) > 1 {
			t.Errorf("size %v: halo %v round %v, want %v", c.size, got, bare, c.reach)
		}
	}
	card := plain()
	card.Texts = []Text{{X: 300, Y: 900, Size: 100, S: "H", Weight: Bold, Color: black}}
	alone := Render(card)
	card.Texts = append(card.Texts, Text{X: 300, Y: 905, Size: 100, S: "H", Weight: Bold, Color: black, Halo: red})
	both := Render(card)
	for y := 800; y < 900; y++ {
		for x := 300; x < 400; x++ {
			if alone.RGBAAt(x, y) == black && both.RGBAAt(x, y) != black {
				t.Fatalf("a halo lies over a letter at %d,%d", x, y)
			}
		}
	}
}

// halves is a picture red on its left and blue on its right.
func halves(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, map[bool]color.RGBA{true: red, false: blue}[x < w/2])
		}
	}
	return img
}

func TestRenderPics(t *testing.T) {
	t.Parallel()
	c := plain()
	c.Pics = []Pic{
		{X: 100, Y: 100, W: 200, H: 300, Image: halves(400, 600)},
		{X: 400, Y: 100, W: 200, H: 200, Round: true, Image: halves(400, 600)},
		{X: 100, Y: 600, W: 200, H: 300, Fill: blue, Dot: red},
		{X: 400, Y: 600, W: 200, H: 200, Round: true, Fill: blue, Dot: red, Initial: "I"},
		{X: 700, Y: 600, W: 200, H: 300, Deg: 90, Image: halves(400, 600)},
	}
	c.Tags = []Tag{{X: 250, Y: 350, W: 100, H: 100, R: 20, Fill: black, Text: Text{X: 300, Y: 435, Size: 100, S: "I", Weight: Bold, Align: Center, Color: red}}}
	img := Render(c)
	for _, p := range []struct {
		what string
		x, y int
		want color.RGBA
	}{
		{"a cover's left", 150, 250, red}, {"its right", 250, 250, blue}, {"its rounded corner", 101, 101, white}, {"past it", 305, 250, white},
		{"a photo's left", 450, 200, red}, {"its right", 550, 200, blue}, {"outside its disc", 410, 110, white},
		{"a blank", 120, 700, blue}, {"its dot", 200, 750, red}, {"beside the dot", 230, 750, blue},
		{"an initial", 500, 700, red}, {"beside it", 440, 700, blue},
		{"turned, its left is on top", 660, 700, red}, {"its right below", 660, 800, blue}, {"where it was upright", 800, 610, white},
		{"a tag", 260, 400, black}, {"its letter", 300, 400, red}, {"its corner over the cover", 251, 351, blue},
	} {
		if got := img.RGBAAt(p.x, p.y); got != p.want {
			t.Errorf("%s at %d,%d: %v, want %v", p.what, p.x, p.y, got, p.want)
		}
	}
}

// A turned picture turns clockwise about its middle.
func TestRenderTurned(t *testing.T) {
	t.Parallel()
	c := plain()
	p := Pic{X: 300, Y: 500, W: 200, H: 300, Deg: 30, Image: halves(400, 600)}
	c.Pics = []Pic{p}
	img := Render(c)
	sin, cos := math.Sincos(math.Pi / 6)
	for _, q := range []struct {
		dx, dy float64
		want   color.RGBA
	}{{-85, -120, red}, {-85, 120, red}, {85, -120, blue}, {85, 120, blue}, {-110, 0, white}, {110, 0, white}, {0, -160, white}, {0, 160, white}} {
		x, y := 400+q.dx*cos-q.dy*sin, 650+q.dx*sin+q.dy*cos
		if got := img.RGBAAt(int(x), int(y)); got != q.want {
			t.Errorf("%v, %v from the middle: %v, want %v", q.dx, q.dy, got, q.want)
		}
	}
}

func TestCoverCrop(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		in   image.Rectangle
		w, h int
		want image.Rectangle
	}{
		{image.Rect(0, 0, 400, 100), 100, 100, image.Rect(150, 0, 250, 100)},
		{image.Rect(0, 0, 100, 400), 100, 100, image.Rect(0, 150, 100, 250)},
		{image.Rect(10, 20, 210, 320), 200, 300, image.Rect(10, 20, 210, 320)},
		{image.Rect(0, 0, 900, 1), 100, 300, image.Rect(449, 0, 450, 1)},
		{image.Rect(0, 0, 1, 900), 300, 100, image.Rect(0, 449, 1, 450)},
	} {
		if got := coverCrop(c.in, c.w, c.h); got != c.want {
			t.Errorf("%v in %d×%d: %v, want %v", c.in, c.w, c.h, got, c.want)
		}
	}
}

func TestJPEG(t *testing.T) {
	t.Parallel()
	b, err := JPEG(plain())
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, Width, Height) {
		t.Errorf("bounds %v", img.Bounds())
	}
}
