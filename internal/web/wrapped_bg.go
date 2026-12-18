package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"image"
	"image/color"
	"math"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storycard"
	"github.com/mechie/butaca/internal/wrapbg"
)

// Wrapped's cards draw their own numbers as cut paper in the band under
// their words (internal/wrapbg, decision "Wrapped card backgrounds"):
// the same drawing inline on the page and in the share image.

// paperBackground is a card's wrapbg drawing as Wrapped's cards take it.
type paperBackground struct {
	card  wrapbg.Card
	draw  wrapbg.Background
	chart bool
}

func (b paperBackground) SVG() template.HTML { return b.draw.SVG() }

func (b paperBackground) Image(w, h int) image.Image {
	if w != wrapbg.W || h != wrapbg.H {
		return nil // storycard's size is wrapbg's (TestWrappedBackgrounds)
	}
	return b.draw.Image()
}

func (b paperBackground) ShowsChart() bool { return b.chart }

// Ground names the card's ground for its class (ground-night, …): the
// page draws it, and the grain, under the art (app.css).
func (b paperBackground) Ground() string { return b.draw.Name }

// Ink is the colour the card's words take: the ground keeps its
// contrast with it.
func (b paperBackground) Ink() color.RGBA {
	t := b.draw.Text
	return color.RGBA{t.R, t.G, t.B, 255}
}

// Labels are the art's words, for the share image to write in its own
// font.
func (b paperBackground) Labels() []storycard.Label {
	var out []storycard.Label
	for _, l := range b.draw.Labels() {
		sl := storycard.Label{X: l.X, Y: l.Y, Size: l.Size, Text: l.Text, Bold: l.Bold}
		switch l.Anchor {
		case wrapbg.Middle:
			sl.Align = storycard.Center
		case wrapbg.End:
			sl.Align = storycard.Right
		}
		out = append(out, sl)
	}
	return out
}

// paperCard is what a card's art draws from, and whether that is the
// card's own chart. Words in it come translated.
func (s *server) paperCard(p *i18n.Printer, f wrappedFacts, c wrappedCard) (wrapbg.Card, bool) {
	types := func() []wrapbg.TypeCount {
		var out []wrapbg.TypeCount
		for _, t := range f.ByType {
			out = append(out, wrapbg.TypeCount{Type: t.Type, N: t.Count})
		}
		return out
	}
	var letters [12]string
	for m := range letters {
		letters[m] = p.T(fmt.Sprintf("month.initial.%d", m+1))
	}
	switch c.Key {
	case "year":
		return wrapbg.Card{Kind: wrapbg.Opening, Types: types()}, false
	case "mix":
		pc := wrapbg.Card{Kind: wrapbg.Mix, Types: types()}
		for _, ch := range c.Chips { // a chip per type, as ByType
			pc.Names = append(pc.Names, ch.Label)
		}
		return pc, true
	case "time":
		return wrapbg.Card{Kind: wrapbg.Time, Hours: (f.Watched.Minutes() + 30) / 60}, false
	case "months":
		pc := wrapbg.Card{Kind: wrapbg.Months, Busiest: f.Busiest, Letters: letters}
		for _, m := range f.Months {
			if m.Month < 1 || m.Month > 12 {
				continue
			}
			for _, seg := range m.Segments {
				pc.Months[m.Month-1] = append(pc.Months[m.Month-1], wrapbg.TypeCount{Type: seg.Type, N: seg.Count})
			}
		}
		return pc, true
	case "streak":
		pc := wrapbg.Card{Kind: wrapbg.Streak, Letters: letters}
		if st := c.Strip; st != nil {
			pc.From, pc.Len, pc.Span = st.From, st.To-st.From+1, st.Label
			for _, w := range st.Weeks {
				pc.Logged = append(pc.Logged, w.Class != "empty")
			}
			for _, m := range st.Months { // January on, as far as the strip goes
				pc.Starts = append(pc.Starts, m.Week)
			}
		}
		return pc, true
	case "scores":
		return wrapbg.Card{Kind: wrapbg.Scores, Scores: f.scores.Spread}, true
	case "people":
		pc := wrapbg.Card{Kind: wrapbg.People, Boxes: boxes(p, f.Year, c)}
		for _, p := range f.Companions[:min(3, len(f.Companions))] { // as the card's people
			pc.People = append(pc.People, p.Times)
		}
		return pc, false
	case "bookends":
		pc := wrapbg.Card{Kind: wrapbg.Bookends, Letters: letters, Boxes: boxes(p, f.Year, c)}
		ends := []store.RecentPass{f.Bookends.First}
		if f.Bookends.Last.ID != f.Bookends.First.ID { // as the card's covers
			ends = append(ends, f.Bookends.Last)
		}
		for _, rp := range ends {
			pc.Marks = append(pc.Marks, yearPart(f.Year, rp.Finished))
		}
		return pc, false
	case "best":
		pc := wrapbg.Card{Kind: wrapbg.Best}
		for _, t := range f.Top {
			if len(t.Rows) > 0 && len(pc.Picks) < 6 { // as the card's covers
				r := t.Rows[0]
				pc.Picks = append(pc.Picks, wrapbg.Pick{Tint: s.Covers.Tint(r.CoverPath), Score: int(math.Round(r.Score))})
			}
		}
		return pc, false
	}
	return wrapbg.Card{Kind: wrapbg.Plain}, false
}

// boxes are where the share image puts c's covers and photos, for the
// art to meet them.
func boxes(p *i18n.Printer, year int, c wrappedCard) []wrapbg.Box {
	var out []wrapbg.Box
	for _, r := range storycard.ImageSlots(storyLayout(p, year, c)) {
		out = append(out, wrapbg.Box{X: float64(r.Min.X), Y: float64(r.Min.Y), W: float64(r.Dx()), H: float64(r.Dy())})
	}
	return out
}

// yearPart is how far through the year a fuzzy date is, 0 to 1: a
// month alone is its middle, a year alone or another year's date the
// year's middle.
func yearPart(year int, d fuzzy.Date) float64 {
	if d.Year() != year || d.Month() == 0 {
		return 0.5
	}
	day := d.Day()
	if day == 0 {
		day = 15
	}
	t := time.Date(year, time.Month(d.Month()), day, 0, 0, 0, 0, time.UTC)
	last := time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC).YearDay()
	return float64(t.YearDay()-1) / float64(last-1)
}

// wrappedBackground draws the art of the card at place in the story,
// seeded by the user, the year and the card so each Wrapped, and each
// card in it, looks its own.
func (s *server) wrappedBackground(p *i18n.Printer, f wrappedFacts, c wrappedCard, place int) cardBackground {
	pc, chart := s.paperCard(p, f, c)
	pc.Key, pc.Place = c.Key, place
	return paperBackground{card: pc, draw: wrapbg.Draw(f.User, f.Year, pc), chart: chart}
}

// wrappedJPEGs keeps share images, which take a moment to draw, by all
// they show: tapping through Share, then Download, then all of them
// draws each once.
var wrappedJPEGs = wrapbg.NewCache(32 << 20)

// wrappedJPEG is a card's share image.
func (s *server) wrappedJPEG(p *i18n.Printer, f wrappedFacts, c wrappedCard) ([]byte, error) {
	words, err := json.Marshal(c) // everything the card shows; its bg is unexported
	if err != nil {
		return nil, err
	}
	var pc wrapbg.Card
	if b, ok := c.bg.(paperBackground); ok {
		pc = b.card
	}
	key := wrapbg.Key(f.User, f.Year, pc, string(words), p.T("wrapped.title", f.Year))
	return wrappedJPEGs.Get(key, func() ([]byte, error) {
		return storycard.JPEG(s.storyCard(p, f.Year, c))
	})
}
