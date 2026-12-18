package storycard

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/image/font"
)

var update = flag.Bool("update", false, "rewrite testdata/golden/*.png from the cards drawn now")

// goldenCards are one card of each kind, with every part a card can
// have; a change to how cards are drawn shows as a change to their
// pictures in testdata/golden (rewrite them with -update, and look).
func goldenCards() map[string]Card {
	cover := image.NewRGBA(image.Rect(0, 0, 400, 600))
	for y := range 600 {
		for x := range 400 {
			cover.SetRGBA(x, y, color.RGBA{uint8(x / 2), uint8(y / 3), 0x80, 0xff})
		}
	}
	wide := image.NewRGBA(image.Rect(0, 0, 300, 100))
	for i := range wide.Pix {
		wide.Pix[i] = 0xc0
	}
	photo := image.NewRGBA(image.Rect(0, 0, 120, 120))
	for i := range photo.Pix {
		photo.Pix[i] = []byte{0x2a, 0x9d, 0x8f, 0xff}[i%4]
	}
	back := image.NewRGBA(image.Rect(0, 0, Width, Height))
	for y := range Height {
		for x := range Width {
			if (x/120+y/120)%2 == 0 {
				back.SetRGBA(x, y, color.RGBA{0x60, 0x20, 0x40, 0xff})
			}
		}
	}
	show := color.RGBA{0xd9, 0x59, 0x26, 0xff}
	weeks := make([]bool, 53)
	for _, i := range []int{1, 2, 5, 9, 10, 14, 20, 24, 28, 29, 30, 33, 36, 40, 41, 44, 47, 50, 51, 52} {
		weeks[i] = true
	}
	var months []StripMonth
	for m, w := range []int{0, 5, 9, 13, 18, 22, 26, 31, 35, 39, 44, 48} {
		months = append(months, StripMonth{Week: w, Label: "JFMAMJJASOND"[m : m+1]})
	}
	cards := map[string]Card{
		"people": {Kicker: "Wrapped 2026", Title: "People", Figure: "Alex Rivera", Line: "12 times, mostly movies",
			Details: []string{"Sam, 8 times", "Jordan, 5 times", "3 people new this year"},
			People:  []Person{{Image: photo, Caption: "Alex Rivera", Note: "12 times"}, {Initial: "S", Color: movie, Caption: "Sam", Note: "8 times"}, {Initial: "J", Color: show, Caption: "Jordan Lee-Whitfield of the very long name", Note: "5 times"}},
			Footer:  "butaca"},
		"months": {Kicker: "Wrapped 2026", Title: "Month by month", Figure: "March", Line: "your busiest month, with 14 titles finished",
			Columns: []Column{{Label: "J", Segments: []Segment{{3, movie}}}, {Label: "F"}, {Label: "M", Segments: []Segment{{10, movie}, {4, show}}},
				{Label: "A", Segments: []Segment{{1, show}}}, {Label: "M"}, {Label: "J", Segments: []Segment{{7, movie}}}, {Label: "J"}, {Label: "A"}, {Label: "S"}, {Label: "O"}, {Label: "N"}, {Label: "D", Segments: []Segment{{12, show}}}},
			Footer: "butaca"},
		"covers":    {Kicker: "Wrapped 2026", Title: "Best of 2026", Covers: []Cover{{Image: cover, Caption: "Northbound"}, {Image: wide, Caption: "Wide"}, {Caption: "Δ and Ж", Color: movie}, {Caption: "A very long title that goes on and on beyond two lines of caption text"}}, Footer: "butaca"},
		"one-cover": {Kicker: "Wrapped 2026", Title: "Scores", Figure: "7.4", Line: "your average", Covers: []Cover{{Image: wide, Caption: "Northbound"}}, Footer: "butaca"},
		"chips": {Kicker: "Wrapped 2026", Title: "The mix", Figure: "Movies", Line: "45 of your 143",
			Chips:  []Chip{{"Movies 45", movie}, {"Show seasons 30", show}, {"Books 20", movie}, {"Board games 12", show}, {"Live events 3", movie}, {"Podcasts 1", show}},
			Footer: "butaca"},
		"text": {Background: back, Kicker: "Wrapped 2026", Title: "A title long enough that it has to wrap onto a second line and then a third one",
			Figure: "Supercalifragilisticexpialidocious and more", Line: "A line that is long enough to wrap, and wrap again, and again, until it is cut short somewhere along the way",
			Details: []string{"One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight"}, Footer: "butaca"},
		"empty": {},
		"best": {Kicker: "Wrapped 2026", Title: "Best of 2026", Line: "Your top title of each kind",
			Covers: []Cover{{Image: cover, Kicker: "Movie", Caption: "Northbound"}, {Image: wide, Kicker: "Show season", Caption: "Wide"},
				{Kicker: "Book", Caption: "Δ and Ж", Color: movie}, {Kicker: "Game", Caption: "A very long title that goes on and on beyond two lines of caption text"},
				{Image: cover, Kicker: "Podcast", Caption: "Fog"}, {Kicker: "Live event", Caption: "Fado", Color: show}, {Kicker: "Seventh", Caption: "Never shown"}},
			Footer: "butaca"},
		"recap": {Kicker: "Wrapped 2026", Title: "That was 2026", Line: "Thanks for logging it all.",
			Covers: []Cover{{Image: cover}, {Image: wide}, {Color: movie}, {Image: cover}, {Color: show}},
			Facts:  []Fact{{"Titles", "23"}, {"Hours watched", "45"}, {"Mostly", "Movies"}, {"Busiest", "March"}, {"Streak", "3 weeks"}, {"Most with", "Alex Rivera-Whitfield the Long"}},
			Footer: "butaca"},
		"strip": {Kicker: "Wrapped 2026", Title: "Longest streak", Figure: "3 weeks", Line: "in a row with something logged",
			Details: []string{"19 of 53 weeks had something logged"},
			Strip:   &Strip{Weeks: weeks, From: 28, To: 30, Label: "14 Jul to 3 Aug", Months: months},
			Footer:  "butaca"},
		"strip-edge": {Title: "Longest streak", Strip: &Strip{Weeks: weeks, From: 50, To: 52, Label: "A label long enough to be pushed in", Months: months}},
		"scores": {Kicker: "Wrapped 2026", Title: "How you score", Figure: "7.8", Line: "your average, over 17 scored titles",
			Details: []string{"5 got a 9 or a 10", "Kindest to show seasons (8.3), toughest on movies (7.7)"},
			Columns: []Column{{Label: "1"}, {Label: "2"}, {Label: "3", Segments: []Segment{{1, muted}}}, {Label: "4"}, {Label: "5", Segments: []Segment{{2, muted}}},
				{Label: "6", Segments: []Segment{{3, muted}}}, {Label: "7", Segments: []Segment{{4, muted}}}, {Label: "8", Segments: []Segment{{2, muted}}},
				{Label: "9", Segments: []Segment{{4, accent}}}, {Label: "10", Segments: []Segment{{1, accent}}}},
			Footer: "butaca"},
	}
	// Odd ones: only details, and chips of every width.
	cards["details"] = Card{Title: "Details", Details: strings.Fields("One Two Three Four Five Six Seven Eight Nine Ten Eleven Twelve Thirteen Fourteen Fifteen Sixteen Seventeen Eighteen Nineteen Twenty Twenty-one Twenty-two Twenty-three Twenty-four")}
	cards["chips-odd"] = Card{Chips: []Chip{{"A 1", movie}, {"B 2", show}, {"C 3", movie}, {"D 4", show}, {"E 5", movie}, {"F 6", show},
		{strings.Repeat("A chip too long for any row ", 3), movie}}}
	return cards
}

func TestGolden(t *testing.T) {
	dir := filepath.Join("testdata", "golden")
	for name, c := range goldenCards() {
		t.Run(name, func(t *testing.T) {
			got := Render(c)
			path := filepath.Join(dir, name+".png")
			if *update {
				if err := os.MkdirAll(dir, 0o750); err != nil {
					t.Fatal(err)
				}
				f, err := os.Create(path) // #nosec G304 -- a test's own testdata
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(f, got); err != nil {
					t.Fatal(err)
				}
				return
			}
			f, err := os.Open(path) // #nosec G304 -- a test's own testdata
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			want, err := png.Decode(f)
			if err != nil {
				t.Fatal(err)
			}
			if d := differ(got, want); d != "" {
				t.Errorf("%s differs from %s (rewrite it with -update if the change is meant): %s", name, path, d)
			}
		})
	}
}

// differ says where two pictures differ by more than rounding: a
// channel off by more than 2, which a font drawn on another CPU can be.
func differ(a, b image.Image) string {
	if a.Bounds() != b.Bounds() {
		return fmt.Sprintf("size %v, want %v", a.Bounds(), b.Bounds())
	}
	n, first := 0, image.Point{}
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y++ {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x++ {
			r1, g1, b1, a1 := a.At(x, y).RGBA()
			r2, g2, b2, a2 := b.At(x, y).RGBA()
			if far(r1, r2) || far(g1, g2) || far(b1, b2) || far(a1, a2) {
				if n == 0 {
					first = image.Pt(x, y)
				}
				n++
			}
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%d pixels, the first at %v", n, first)
}

func far(a, b uint32) bool {
	a, b = a>>8, b>>8
	return a > b+2 || b > a+2
}

func TestDrawable(t *testing.T) {
	for s, want := range map[string]bool{"Alex Rivera": true, "Δ and Ж\t\n": true, "a\x00b\u2028c": true, "": true, "日本": false, "a 日": false} {
		if got := Drawable(s); got != want {
			t.Errorf("Drawable(%q) = %v", s, got)
		}
	}
}

// The edges of fitting text: exactly as wide fits, and a width nothing
// fits in leaves the ellipsis.
func TestFit(t *testing.T) {
	f := face(regular, 44)
	defer f.Close()
	w := func(s string) int { return font.MeasureString(f, s).Ceil() }
	if got := wrap(f, "ab cd", w("ab cd"), 2); !slices.Equal(got, []string{"ab cd"}) {
		t.Errorf("wrap at its width: %q", got)
	}
	if got := wrap(f, "abcdef g", w("abc…"), 2); !slices.Equal(got, []string{"abc…", "g"}) {
		t.Errorf("wrap after a cut word: %q", got)
	}
	if got := wrap(f, "ab cd ef", w("ab cd"), 1); !slices.Equal(got, []string{cut(f, "ab cd…", w("ab cd"))}) {
		t.Errorf("wrap past its lines: %q", got)
	}
	if got := wrap(f, " ", 100, 2); len(got) != 0 {
		t.Errorf("wrap of a space: %q", got)
	}
	if got := cut(f, "abcdef", w("abcdef")); got != "abcdef" {
		t.Errorf("cut at its width: %q", got)
	}
	if got := cut(f, "abcdef", w("abc…")); got != "abc…" {
		t.Errorf("cut to abc…: %q", got)
	}
	if got := cut(f, "abcdef", 1); got != "…" {
		t.Errorf("cut to nothing: %q", got)
	}
	if got := cut(f, strings.Repeat("W", 20000), w("WWW…")); got != "WWW…" {
		t.Errorf("cut of a long word: %q", got)
	}
	if got := cut(f, "ab cdef", w("ab …")); got != "ab…" {
		t.Errorf("cut at a space: %q", got)
	}
}

func TestCoverCrop(t *testing.T) {
	for _, c := range []struct {
		b    image.Rectangle
		w, h int
		want image.Rectangle
	}{
		{image.Rect(0, 0, 400, 600), 200, 300, image.Rect(0, 0, 400, 600)},
		{image.Rect(10, 20, 310, 120), 200, 300, image.Rect(127, 20, 193, 120)}, // wide: the middle third
		{image.Rect(10, 20, 110, 420), 200, 300, image.Rect(10, 145, 110, 295)}, // tall: the middle
		{image.Rect(0, 0, 100, 100), 50, 50, image.Rect(0, 0, 100, 100)},
	} {
		if got := coverCrop(c.b, c.w, c.h); got != c.want {
			t.Errorf("coverCrop(%v, %d, %d) = %v, want %v", c.b, c.w, c.h, got, c.want)
		}
	}
}

// A radius past half a side is half that side.
func TestRoundRectRadius(t *testing.T) {
	for _, r := range []image.Rectangle{image.Rect(10, 10, 50, 130), image.Rect(10, 10, 130, 50)} {
		big, half := image.NewRGBA(image.Rect(0, 0, 140, 140)), image.NewRGBA(image.Rect(0, 0, 140, 140))
		roundRect(big, r, 500, image.NewUniform(movie))
		roundRect(half, r, float32(min(r.Dx(), r.Dy()))/2, image.NewUniform(movie))
		if d := differ(big, half); d != "" {
			t.Errorf("%v: %s", r, d)
		}
	}
}

// The figure keeps its largest size while it fits the width exactly,
// and shrinks a pixel short of it.
func TestFigureSize(t *testing.T) {
	f := face(extraBold, 240)
	w := font.MeasureString(f, "2026").Ceil()
	f.Close()
	if got := figureSize("2026", w); got != 240 {
		t.Errorf("at its own width: %v", got)
	}
	if got := figureSize("2026", w-1); got >= 240 {
		t.Errorf("a pixel short: %v", got)
	}
	if got := figureSize("2026", 1); got != 110 {
		t.Errorf("nowhere near: %v, want the smallest", got)
	}
}

// Chips share a row while they fit it exactly, gap included.
func TestChipRows(t *testing.T) {
	f := face(bold, chipSize)
	chips := []Chip{{"Movies 3", movie}, {"Books 2", movie}}
	w := chipWidth(f, chips[0]) + chipGap + chipWidth(f, chips[1])
	f.Close()
	if got := chipRows(chips, w); len(got) != 1 {
		t.Errorf("at their own width: %d rows", len(got))
	}
	if got := chipRows(chips, w-1); len(got) != 2 || len(got[0]) != 1 {
		t.Errorf("a pixel short: %v", got)
	}
}

func TestFigureWidth(t *testing.T) {
	t.Parallel()
	if got := FigureWidth(Card{Figure: "24"}); got != 240.0/920 {
		t.Errorf("a short figure: %v", got)
	}
	if got := FigureWidth(Card{Figure: "September 2026, all of it"}); got != 110.0/920 {
		t.Errorf("the longest: %v", got)
	}
}
