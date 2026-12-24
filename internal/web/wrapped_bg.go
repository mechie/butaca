package web

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/storycard"
	"github.com/mechie/butaca/internal/wrapbg"
)

// The page shows a card as its picture is laid out (wrapbg.Drawing): the
// art as inline SVG, and over it the words as text, and the covers and
// photos, each with an id. A page can carry no style of its own (the
// CSP), so where each goes is in a stylesheet made with it, wrapped.css,
// in shares of the card's width.

// SVG is the card's art, Ground its ground's class (ground-night, …) and
// Ink its words' ("dark" or "light").
func (c wrappedCard) SVG() template.HTML { return c.drawn().SVG() }
func (c wrappedCard) Ground() string     { return c.drawn().Name }

// Layer is the art under the card's i-th picture and over those before.
func (c wrappedCard) Layer(i int) template.HTML { return c.drawn().Layer(i) }
func (c wrappedCard) Ink() string {
	if c.drawn().Ink.R > 128 { //nomutant:conditionals-boundary the inks are ink and cream, far from it
		return "light"
	}
	return "dark"
}

// wrappedWords is some of the card's words on the page: lines, each
// placed by its id, and where they link.
type wrappedWords struct {
	ID, Role, URL string
	Said          string // after them, for screen readers
	Lines         []wrappedText
}

type wrappedText struct{ ID, Text string }

// Heading is the card's title, or its headline when that says it.
func (c wrappedCard) Heading() wrappedWords {
	for _, w := range c.allWords() {
		if w.Role == "title" {
			return w
		}
	}
	return wrappedWords{}
}

// Words are the rest, in reading order.
func (c wrappedCard) Words() []wrappedWords {
	var out []wrappedWords
	for _, w := range c.allWords() {
		if w.Role != "title" {
			out = append(out, w)
		}
	}
	return out
}

func (c wrappedCard) allWords() []wrappedWords {
	var out []wrappedWords
	for i, b := range c.drawn().Words {
		w := wrappedWords{ID: fmt.Sprintf("%s-w%d", c.Key, i), Role: b.Role, URL: c.URLs[b.Role], Said: b.Said}
		for j, t := range b.Lines {
			w.Lines = append(w.Lines, wrappedText{fmt.Sprintf("%s-%d", w.ID, j), t.S})
		}
		out = append(out, w)
	}
	return out
}

// Scores are the tags on the covers.
func (c wrappedCard) Scores() []wrappedText {
	var out []wrappedText
	for i, t := range c.drawn().Tags {
		out = append(out, wrappedText{fmt.Sprintf("%s-t%d", c.Key, i), t.Text.S})
	}
	return out
}

// wrappedSheets keeps the stylesheets of pages served, so each page gets
// its own even when the library changes before the browser asks for it.
var wrappedSheets = wrapbg.NewCache(4 << 20)

func sheetKey(user int64, version string) string {
	return strconv.FormatInt(user, 10) + "/" + version
}

func wrappedRules(cards []wrappedCard) []byte {
	var b bytes.Buffer
	if len(cards) > 0 {
		if d := cards[0].drawn(); d.H != storycard.Height {
			// as tall as the screen: the share button under the marks
			// (shareY less its radius, from the top), the recap's links
			// over the phone's bar
			fmt.Fprintf(&b, ".wrapped.fill { --card-h: %.4f; --share-top: %.3f%%; --foot: %s; }\n",
				float64(d.H)/storycard.Width, 100*(d.Top+56)/float64(d.H), share(d.Foot))
		}
	}
	for _, c := range cards {
		b.WriteString(c.rules())
	}
	return b.Bytes()
}

func sheetVersion(css []byte) string { return fmt.Sprintf("%x", sha256.Sum256(css))[:16] }

// keepWrappedCSS keeps the cards' stylesheet and returns its URL.
func keepWrappedCSS(f wrappedFacts, cards []wrappedCard) string {
	css := wrappedRules(cards)
	version := sheetVersion(css)
	_, _ = wrappedSheets.Get(sheetKey(f.User, version), func() ([]byte, bool, error) { return css, true, nil })
	return fmt.Sprintf("/stats/%d/wrapped.css?v=%s", f.Year, version)
}

var errNotKept = errors.New("stylesheet not kept")

// wrappedCSS is /stats/{year}/wrapped.css: where the year's cards have
// their words and pictures, on the page that asks (?v=) while it's kept,
// else as the year is now. A page's own is the browser's to keep, so
// going back to the page doesn't ask again.
func (s *server) wrappedCSS(w http.ResponseWriter, r *http.Request) {
	version := r.URL.Query().Get("v")
	css, err := wrappedSheets.Get(sheetKey(userID(r), version), func() ([]byte, bool, error) { return nil, false, errNotKept })
	if err != nil {
		f, ok := s.wrappedYear(w, r)
		if !ok {
			return
		}
		f.Frame = screenFrame(r)
		css = wrappedRules(s.wrappedCards(reqCtx(r.Context()).printer, f, false, false))
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	if version == sheetVersion(css) {
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	_, _ = w.Write(css) // #nosec G705 -- lengths and ids made here, served as text/css
}

// screenCookie holds the screen's size and its safe areas at the top
// and the bottom, in CSS pixels ("390x844x47x34"), written by app.js.
const screenCookie = "screen"

// storyBar is how tall the story's marks are, under the safe area
// (app.css, .wrapped.playing .story-card.current's --top).
const storyBar = 56

// screenFrame is the frame the page's cards fill the screen in; none
// for no cookie, and the picture's for a screen no taller than a card
// (wrapbg's Frame.fit).
func screenFrame(r *http.Request) wrapbg.Frame {
	c, err := r.Cookie(screenCookie)
	if err != nil {
		return wrapbg.Frame{}
	}
	var w, h, top, foot int
	if n, _ := fmt.Sscanf(c.Value, "%dx%dx%dx%d", &w, &h, &top, &foot); n != 4 || w <= 0 || w > 4000 || h <= 0 || h > 8000 || top < 0 || top > 400 || foot < 0 || foot > 400 {
		return wrapbg.Frame{}
	}
	k := float64(storycard.Width) / float64(w)
	return wrapbg.Frame{H: math.Round(float64(h) * k), Top: math.Round(float64(top+storyBar) * k), Foot: math.Round(float64(foot) * k)}
}

// share is a length in the layout as one of the card's width.
func share(v float64) string { return strconv.FormatFloat(100*v/storycard.Width, 'f', 3, 64) + "cqi" }

// figtreeRise is how far under the top of a line as tall as its size
// Figtree's baseline is, as a share of that size.
const figtreeRise = 0.85

func (c wrappedCard) rules() string {
	var b strings.Builder
	for i, w := range c.allWords() {
		for j, t := range c.drawn().Words[i].Lines {
			fmt.Fprintf(&b, "#%s { top: %s; ", w.Lines[j].ID, share(t.Y-figtreeRise*t.Size))
			b.WriteString(textRules(t))
			b.WriteString("}\n")
		}
	}
	for i, p := range c.drawn().Pics {
		fmt.Fprintf(&b, "#%s-p%d { left: %s; top: %s; width: %s; height: %s; ", c.Key, i, share(p.X), share(p.Y), share(p.W), share(p.H))
		if p.Deg != 0 {
			fmt.Fprintf(&b, "transform: rotate(%.2fdeg); ", p.Deg)
		}
		if p.R > 0 {
			fmt.Fprintf(&b, "--r: %s; ", share(p.R))
		}
		if p.Round {
			fmt.Fprintf(&b, "font-size: %s; ", share(0.42*p.W))
		}
		b.WriteString("}\n")
	}
	for i, t := range c.drawn().Tags {
		fmt.Fprintf(&b, "#%s-t%d { left: %s; top: %s; width: %s; height: %s; border-radius: %s; font-size: %s; }\n",
			c.Key, i, share(t.X), share(t.Y), share(t.W), share(t.H), share(t.R), share(t.Text.Size))
	}
	return b.String()
}

// textRules are a line's side, size and weight.
func textRules(t storycard.Text) string {
	var b strings.Builder
	switch t.Align {
	case storycard.Left:
		fmt.Fprintf(&b, "left: %s; ", share(t.X))
	case storycard.Center:
		fmt.Fprintf(&b, "left: %s; transform: translateX(-50%%); ", share(t.X))
	case storycard.Right:
		fmt.Fprintf(&b, "right: %s; ", share(storycard.Width-t.X))
	}
	fmt.Fprintf(&b, "font-size: %s; font-weight: %d; ", share(t.Size), t.Weight)
	if t.Track != 0 {
		fmt.Fprintf(&b, "letter-spacing: %.3fem; ", t.Track)
	}
	return b.String()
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

// wrappedJPEGs keeps share images, which take a moment to draw, by all
// they show: tapping through Share, then Download, then all of them
// draws each once.
var wrappedJPEGs = wrapbg.NewCache(32 << 20)

// wrappedJPEG is a card's share image.
func (s *server) wrappedJPEG(f wrappedFacts, c wrappedCard) ([]byte, error) {
	var shown []string // what the picture has besides its drawing
	for _, cv := range c.Covers {
		shown = append(shown, cv.Type, cv.CoverPath)
	}
	for _, who := range c.People {
		shown = append(shown, strconv.FormatInt(who.ID, 10), who.Name, who.Photo)
	}
	return wrappedJPEGs.Get(wrapbg.Key(f.User, f.Year, c.paper, shown...), func() ([]byte, bool, error) {
		sc, whole := s.storyCard(c)
		data, err := storycard.JPEG(sc)
		return data, whole, err
	})
}
