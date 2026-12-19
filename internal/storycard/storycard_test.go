package storycard

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"
)

var movie = color.RGBA{0x39, 0x87, 0xe5, 0xff}

func TestRenderSmoke(t *testing.T) {
	cover := image.NewRGBA(image.Rect(0, 0, 400, 600))
	for i := range cover.Pix {
		cover.Pix[i] = byte(i)
	}
	cards := []Card{
		{Kicker: "Wrapped 2026", Title: "People", Figure: "Alex Rivera", Line: "12 times, mostly movies", Details: []string{"Sam, 8 times", "Jordan, 5 times", "3 people new this year"}, Footer: "butaca"},
		{Kicker: "Wrapped 2026", Title: "Month by month", Figure: "March", Line: "your busiest month, with 14 titles finished", Columns: []Column{{Label: "J", Segments: []Segment{{3, movie}}}, {Label: "F"}, {Label: "M", Segments: []Segment{{10, movie}, {4, color.RGBA{0xd9, 0x59, 0x26, 0xff}}}}}, Footer: "butaca"},
		{Kicker: "Wrapped 2026", Title: "Best of 2026", Covers: []Cover{{Image: cover, Caption: "Northbound"}, {Caption: "Δ and Ж", Color: movie}, {Caption: "A very long title that goes on and on beyond two lines of caption text"}}, Footer: "butaca"},
		{Kicker: "Wrapped 2026", Title: "The mix", Figure: "Movies", Line: "45 of your 143", Chips: []Chip{{"Movies 45", movie}, {"Show seasons 30", movie}, {"Books 20", movie}, {"Board games 12", movie}, {"Live events 3", movie}}, Footer: "butaca"},
	}
	for i, c := range cards {
		b, err := JPEG(c)
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if img.Bounds() != image.Rect(0, 0, Width, Height) {
			t.Fatalf("%d: %v", i, img.Bounds())
		}
		if dir := os.Getenv("STORYCARD_OUT"); dir != "" {
			if err := os.WriteFile(dir+"/"+string(rune('a'+i))+".jpg", b, 0o600); err != nil {
				t.Error(err)
			}
		}
	}
}

// A column far shorter than the tallest still shows, a pixel at least,
// and a segment of none shows nothing.
func TestColumnsTiny(t *testing.T) {
	tiny := color.RGBA{0xd9, 0x59, 0x26, 0xff}
	none := color.RGBA{0x26, 0xd9, 0x59, 0xff}
	img := Render(Card{Title: "Scores", Columns: []Column{
		{Label: "8", Segments: []Segment{{500, movie}, {0, none}}},
		{Label: "10", Segments: []Segment{{1, tiny}}},
	}})
	seen := func(x int, c color.RGBA) bool {
		for y := range Height {
			if img.RGBAAt(x, y) == c {
				return true
			}
		}
		return false
	}
	if !seen(margin+inner/2+inner/4, tiny) {
		t.Error("the column of 1 isn't drawn")
	}
	if seen(margin+inner/4, none) {
		t.Error("a segment of 0 is drawn")
	}
}
