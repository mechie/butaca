package storycard

import (
	"strings"
	"testing"
)

// Text stops at the words' band, by whole lines.
func TestPenText(t *testing.T) {
	lh := lineHeight(42)
	long := strings.Repeat("a few more words ", 12)
	for _, c := range []struct {
		name     string
		from, to int
	}{
		{"two lines left", WordsEnd - 2*lh - 5, WordsEnd - 5},
		{"one exactly", WordsEnd - lh, WordsEnd},
		{"none", WordsEnd - lh + 1, WordsEnd - lh + 1},
	} {
		p := &pen{y: c.from}
		p.text(long, regular, 42, muted, 3)
		if p.y != c.to {
			t.Errorf("%s: y %d, want %d", c.name, p.y, c.to)
		}
	}
}

// whole says whether text fits uncut, in its lines and above WordsEnd.
func TestPenWhole(t *testing.T) {
	lh := lineHeight(42)
	long := strings.Repeat("a few more words ", 4)
	for _, c := range []struct {
		s     string
		y     int
		lines int
		want  bool
	}{
		{"Short", WordsEnd - lh, 1, true},
		{"Short", WordsEnd - lh + 1, 1, false},
		{long, topY, 1, false},
		{long, topY, 2, true},
		{long, WordsEnd - lh, 2, false},
		{strings.Repeat("W", 100), topY, 2, false},
	} {
		p := &pen{y: c.y}
		if got := p.whole(c.s, regular, 42, c.lines); got != c.want {
			t.Errorf("whole(%d chars at %d in %d lines) = %v", len(c.s), c.y, c.lines, got)
		}
	}
}

// Each card's picture sits in the art band, filling it as far as it
// can, and what comes after it starts below it.
func TestLay(t *testing.T) {
	title := topY + lineHeight(42) + 14
	if y := lay(Card{Title: "T", Line: "L"}, nil).y; y != title+lineHeight(54)+24 {
		t.Errorf("words alone end at %d", y)
	}
	three := []Fact{{"A", "1"}, {"B", "2"}, {"C", "3"}}
	if y := lay(Card{Title: "T", Facts: three}, nil).y; y != title+artGap+2*factRow {
		t.Errorf("facts alone end at %d", y)
	}
	if y := lay(Card{Title: "T", People: []Person{{Caption: "A"}, {Caption: "B"}}}, nil).y; y != ArtEnd-40 {
		t.Errorf("people end at %d", y)
	}
	if y := lay(Card{Title: "T", Strip: &Strip{Weeks: make([]bool, 53)}}, nil).y; y != ArtEnd-20 {
		t.Errorf("the strip ends at %d", y)
	}

	var covers []Cover
	for range 7 {
		covers = append(covers, Cover{Kicker: "Movie", Caption: "A title"})
	}
	six := append(three, three...)
	c := Card{Title: "T", Covers: covers, Facts: six}
	slots := ImageSlots(c)
	if len(slots) != 6 {
		t.Fatalf("%d slots", len(slots))
	}
	words := 16 + lineHeight(kickerSize) + 16 + captionLines*lineHeight(captionSize)
	limit := ArtEnd - 40 - 3*factRow
	used := slots[5].Max.Y + words
	if used > limit || limit-used > 6 {
		t.Errorf("covers end at %d, the facts start at %d", used, limit)
	}
	if slots[0].Min.Y != title+artGap || slots[3].Min.Y-slots[0].Max.Y != words+rowGap || slots[1].Min.X-slots[0].Max.X != coverGap {
		t.Errorf("slots %v", slots)
	}
	if y := lay(c, nil).y; y != used+56+3*factRow {
		t.Errorf("covers and facts end at %d", y)
	}
}

// The strip's label is drawn over the run.
func TestStripLabel(t *testing.T) {
	weeks := make([]bool, 53)
	c := Card{Title: "T", Strip: &Strip{Weeks: weeks, From: 10, To: 12}}
	bare := Render(c)
	c.Strip.Label = "Since 9 Nov"
	if d := differ(Render(c), bare); d == "" {
		t.Error("no label")
	}
}
