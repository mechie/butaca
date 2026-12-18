package web

import (
	"image"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/storycard"
)

// The page's photos and covers sit where the share image has them: the
// year's page links a stylesheet that places them by the picture's
// slots, as a share of the card.
func TestWrappedSlots(t *testing.T) {
	t.Parallel()
	c := wrappedClient(t)
	contains(t, "page", c.get("/stats/2026/wrapped"), `<link rel="stylesheet" href="/stats/2026/wrapped.css">`)
	w := c.req(http.MethodGet, "/stats/2026/wrapped.css", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Fatalf("GET wrapped.css: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	css := w.Body.String()
	// Two people: 280 of 1080 each, the first 1247 down; two covers, 400
	// wide and 28 apart, under the card's words.
	contains(t, "people", css, "#people .story-people > li { flex: 0 0 30.4348%; }", "#people::before { content: \"\"; grid-area: 1 / 1; padding-top: 115.4630%; }")
	contains(t, "bookends", css, "#bookends .story-covers { grid-template-columns: repeat(2, 43.4783%); column-gap: 3.0435%; }")
	contains(t, "recap", css, "#end .story-covers { grid-template-columns: repeat(2, 43.4783%); column-gap: 3.0435%; }")
	contains(t, "best", css, "#best .story-band { justify-content: start; }")
	lacks(t, "other cards", css, "#year .", "#mix .", "#streak .")
	// Each figure is at most its picture's size: a short one at the
	// biggest, 240 of 920, a long one smaller.
	contains(t, "a short figure", css, "#year { --figure: 26.0870cqi; }")
	contains(t, "a long figure", css, "#people { --figure: 18.4783cqi; }")
	lacks(t, "cards with no figure", css, "#end { --figure", "#best { --figure")
	if w := c.req(http.MethodGet, "/stats/1999/wrapped.css", nil); w.Code != http.StatusNotFound {
		t.Errorf("a year with nothing: %d", w.Code)
	}
}

// The recap's five bare covers sit in one row, as in its picture,
// however narrow the page.
func TestWrappedEndSlots(t *testing.T) {
	t.Parallel()
	end := wrappedCard{Key: "end", Title: "That was 2026", Line: "Thanks for logging it all.", End: true}
	for range 5 {
		end.Covers = append(end.Covers, wrappedCover{Title: "A title", Type: "movie"})
	}
	end.Facts = []wrappedFact{{Label: "Titles", Value: "40"}, {Label: "Hours watched", Value: "35"}}
	got := slotRules("end", storycard.ImageSlots(storyLayout(i18n.For("en"), 2026, end)))
	contains(t, "recap", got, "#end .story-covers { grid-template-columns: repeat(5, 17.5000%); column-gap: 3.0435%; }")
}

// TestSlottedCards: every card on the page with covers or photos has
// them where its picture does, as the art drawn for it is around them.
func TestSlottedCards(t *testing.T) {
	t.Parallel()
	page := wrappedClient(t).get("/stats/2026/wrapped")
	sections := strings.Split(page, `<section class="story-card`)[1:]
	pictured := 0
	for _, s := range sections {
		_, rest, _ := strings.Cut(s, ` id="`)
		key, _, _ := strings.Cut(rest, `"`)
		if s, _, _ = strings.Cut(s, "</section>"); !strings.Contains(s, `class="covers story-covers`) && !strings.Contains(s, `class="story-people"`) {
			continue
		}
		pictured++
		if !slotted[key] {
			t.Errorf("the %s card has covers or photos and isn't placed as in its picture", key)
		}
	}
	if pictured < 3 {
		t.Errorf("only %d cards with covers or photos in %d", pictured, len(sections))
	}
}

func TestSlotRules(t *testing.T) {
	t.Parallel()
	three := []image.Rectangle{image.Rect(80, 1253, 354, 1527), image.Rect(402, 1253, 676, 1527), image.Rect(724, 1253, 998, 1527)}
	got := slotRules("people", three)
	want := `#people { grid-template-rows: min-content 1fr minmax(min-content, 10.6250%); }
#people::before { content: ""; grid-area: 1 / 1; padding-top: 116.0185%; }
#people .story-band { justify-content: start; }
#people .story-people { gap: 5.2174%; }
#people .story-people > li { flex: 0 0 29.7826%; }
#people .story-covers { grid-template-columns: repeat(3, 29.7826%); column-gap: 5.2174%; }
`
	if got != want {
		t.Errorf("three people:\n%s\nwant\n%s", got, want)
	}
	// app.css's own sizes, for before the year's stylesheet, are three
	// people's.
	app, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, "app.css", string(app), "gap: 5.2174%;", "flex: 0 0 29.7826%;")
	// Covers in two rows count the first.
	grid := []image.Rectangle{image.Rect(80, 400, 368, 832), image.Rect(396, 400, 684, 832), image.Rect(712, 400, 1000, 832), image.Rect(80, 1000, 368, 1432)}
	if got := slotRules("best", grid); !strings.Contains(got, "repeat(3, 31.3043%); column-gap: 3.0435%;") {
		t.Errorf("a grid: %s", got)
	}
	one := slotRules("bookends", []image.Rectangle{image.Rect(80, 302, 480, 902)})
	if !strings.Contains(one, "repeat(1, 43.4783%); column-gap: 0.0000%;") || !strings.Contains(one, "padding-top: 27.9630%;") {
		t.Errorf("one cover: %s", one)
	}
	if slotRules("people", nil) != "" {
		t.Error("rules with no slots")
	}
}
