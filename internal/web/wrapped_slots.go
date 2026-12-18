package web

import (
	"fmt"
	"image"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/storycard"
)

// The page puts a card's photos and covers where its share image has
// them (storycard.ImageSlots), in proportion to the card, so the page,
// the picture and a background drawn around them line up. Where depends
// on the image's words, and a page can carry no style of its own (the
// CSP), so the year's page links a stylesheet made for it.

// slotted are the cards placed by their image's slots: the ones with
// photos or covers among their art (TestSlottedCards).
var slotted = map[string]bool{"people": true, "bookends": true, "best": true, "end": true}

// wrappedCSS is /stats/{year}/wrapped.css: the year's slotted cards'
// photos and covers placed as in their share images, and each card's
// figure no bigger than its image's, so a long one keeps to a line.
func (s *server) wrappedCSS(w http.ResponseWriter, r *http.Request) {
	f, ok := s.wrappedYear(w, r)
	if !ok {
		return
	}
	p := reqCtx(r.Context()).printer
	var b strings.Builder
	for _, c := range s.wrappedCards(p, f, false) {
		sc := storyLayout(p, f.Year, c)
		if sc.Figure != "" {
			fmt.Fprintf(&b, "#%s { --figure: %.4fcqi; }\n", c.Key, 100*storycard.FigureWidth(sc))
		}
		if slotted[c.Key] {
			b.WriteString(slotRules(c.Key, storycard.ImageSlots(sc)))
		}
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-cache")
	_, _ = io.WriteString(w, b.String())
}

// slotRules place the card with id key's photos or covers at slots, the
// first row of its picture's: an empty box beside its words as tall as
// the first slot is from the card's top, so they start there unless the
// words run longer, and each as wide, and as far from the next, as in
// the picture. The foot keeps its share under the art. Padding in % is of
// the card's width, as the rows of a card that grows at its foot keep
// their place from the top; widths and gaps are of the band inside its
// margins.
func slotRules(key string, slots []image.Rectangle) string {
	if len(slots) == 0 {
		return ""
	}
	first := slots[0]
	inner := float64(storycard.Width - 2*first.Min.X)
	gap := 0
	n := 1
	for n < len(slots) && slots[n].Min.Y == first.Min.Y {
		n++
	}
	if n > 1 {
		gap = slots[1].Min.X - first.Max.X
	}
	pct := func(v, of float64) string { return strconv.FormatFloat(100*v/of, 'f', 4, 64) + "%" }
	var b strings.Builder
	rule := func(sel, decl string, args ...any) {
		fmt.Fprintf(&b, "#%s%s { %s }\n", key, sel, fmt.Sprintf(decl, args...))
	}
	rule("", "grid-template-rows: min-content 1fr minmax(min-content, %s);", pct(storycard.Height-storycard.ArtEnd, storycard.Height))
	rule("::before", `content: ""; grid-area: 1 / 1; padding-top: %s;`, pct(float64(first.Min.Y), storycard.Width))
	rule(" .story-band", "justify-content: start;")
	rule(" .story-people", "gap: %s;", pct(float64(gap), inner))
	rule(" .story-people > li", "flex: 0 0 %s;", pct(float64(first.Dx()), inner))
	rule(" .story-covers", "grid-template-columns: repeat(%d, %s); column-gap: %s;", n, pct(float64(first.Dx()), inner), pct(float64(gap), inner))
	return b.String()
}
