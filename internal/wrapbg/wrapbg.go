// Package wrapbg draws the art of Wrapped's story cards: "cut paper",
// the card's own numbers drawn as paper shapes with hard shadows, on a
// ground of the card's colour under a fine grain (decision "Wrapped card
// backgrounds").
//
// A card has three bands, the same on the page and in the 1080×1920
// share image: its words above ArtTop, its art between ArtTop and
// ArtBottom, and below that the share image's footer. Draw builds one
// list of shapes and labels per user, year and card, all inside the art
// band; the same list is drawn as inline SVG for the page (no JavaScript,
// and only presentation attributes, which the CSP allows) and into the
// share image, so the two look the same. The ground keeps 5:1 against
// the card's text, and the art never runs under words.
package wrapbg

import (
	"hash/fnv"
	"image/color"
	"strconv"
)

// The share image's size, and the SVG's coordinate space.
const (
	W = 1080
	H = 1920
)

// The art band: words above it, the share image's footer below it.
const (
	ArtTop    = 960
	ArtBottom = 1716
)

// Kind is what a card shows, which decides what its art draws.
type Kind string

const (
	Opening  Kind = "opening"  // a glyph per title, by type, in a spiral
	Mix      Kind = "mix"      // a bar of tiles per type, a tile per title, labelled
	Time     Kind = "time"     // the hours as tally marks, five to a bundle
	Months   Kind = "months"   // a column per month, a tile per title, the busiest marked
	Streak   Kind = "streak"   // the year as a strip, a bar per week, the streak bracketed
	Scores   Kind = "scores"   // a column per score, 1 to 10, a tile per title
	People   Kind = "people"   // rings round each person's photo, one per time together
	Bookends Kind = "bookends" // the year as a line, the first and latest finishes on it
	Best     Kind = "best"     // a band per pick in its cover's tint, behind the covers
	Plain    Kind = "plain"    // anything else: the ground alone
)

// TypeCount is how many titles of one type (store types: "movie",
// "show", …) a card counts.
type TypeCount struct {
	Type string
	N    int
}

// Pick is one of the year's best: its cover's tint ("#rrggbb", as
// covers.Tint gives it; "" for none) and its score, 1 to 10.
type Pick struct {
	Tint  string
	Score int
}

// Box is where the card's words place a picture in the art band (a
// person's photo, a cover), in share-image pixels, for the art to meet.
type Box struct{ X, Y, W, H float64 }

// Card is the data a card's art draws from. Only the fields of its Kind
// are read; words in it come already translated.
type Card struct {
	Kind  Kind
	Key   string // the card's own name: seeds its shapes
	Place int    // the card's place in the story, from 0: picks its ground

	Types   []TypeCount     // Opening, Mix: the year's titles by type
	Names   []string        // Mix: each type's label ("8 movies"), as Types
	Months  [12][]TypeCount // Months: each month's finishes by type
	Busiest int             // Months: the month marked, 1 to 12; 0 for none
	Letters [12]string      // Months, Streak, Bookends: the months' initials
	Hours   int             // Time: hours spent
	Logged  []bool          // Streak: a flag per week of the year, Monday-led, 1 Jan's week first
	From    int             // Streak: the longest streak's first week, from 0
	Len     int             // Streak: its length in weeks; 0 for none
	Span    string          // Streak: the streak's dates ("14 Jul to 3 Aug")
	Starts  []int           // Streak: the week each month starts in, January first, for the months the strip reaches
	Scores  [10]int         // Scores: titles scored 1 to 10
	People  []int           // People: times together, as Boxes
	Boxes   []Box           // People, Bookends, Best: the pictures in the band
	Marks   []float64       // Bookends: where in the year each Box's title was finished, 0 to 1
	Picks   []Pick          // Best: best first
}

// Anchor is which end of a label its X is.
type Anchor string

const (
	Start  Anchor = "start"
	Middle Anchor = "middle"
	End    Anchor = "end"
)

// Label is a word the art draws, in the card's text colour, at its
// baseline: the page draws it as SVG text and the share image's own
// font draws it there (Background.Labels).
type Label struct {
	X, Y, Size float64
	Text       string
	Anchor     Anchor
	Bold       bool
}

// Background is a card's drawing: a ground, the text colour the ground
// keeps 5:1 against, the shapes back to front, and the labels.
type Background struct {
	Ground color.NRGBA
	Text   color.NRGBA
	Name   string // the ground's name, for the page's class: night, pink, sky, yellow, mint
	shapes []shape
	labels []Label
}

// Labels are the art's words, for the share image to draw.
func (b Background) Labels() []Label { return b.labels }

var (
	ink   = color.NRGBA{0x1d, 0x1a, 0x17, 255}
	cream = color.NRGBA{0xf6, 0xf1, 0xe9, 255}
)

type palette struct {
	name   string
	ground color.NRGBA
	text   color.NRGBA
}

var (
	pink   = palette{"pink", hex("#f498a7"), ink}
	yellow = palette{"yellow", hex("#f6c945"), ink}
	sky    = palette{"sky", hex("#8ec5ff"), ink}
	mint   = palette{"mint", hex("#7fd6a8"), ink}
	night  = palette{"night", hex("#191c38"), cream}
)

// TypeColor is the type's chart colour (app.css, --c-*, dark values),
// before it's toned to keep contrast with a card's text.
func TypeColor(t string) color.NRGBA {
	switch t {
	case "movie":
		return hex("#3987e5")
	case "show":
		return hex("#d95926")
	case "book":
		return hex("#199e70")
	case "comic":
		return hex("#c98500")
	case "game":
		return hex("#d55181")
	case "podcast":
		return hex("#2aa52a")
	case "live_event":
		return hex("#9085e9")
	case "board_game":
		return hex("#e66767")
	}
	return hex("#8f877f")
}

// typeIndex orders types for glyphs: each type keeps its own mark.
func typeIndex(t string) int {
	for i, s := range []string{"movie", "show", "book", "game", "comic", "podcast", "board_game", "live_event"} {
		if s == t {
			return i
		}
	}
	return 8
}

// grounds is the order cards take their grounds in, a step per card, so
// two cards in a row never share one. The opening card and Best of, the
// story's first card and its payoff, are on night instead.
var grounds = []palette{pink, sky, yellow, mint}

// Draw builds a card's art for one user and year. The same arguments
// always give the same drawing; another user or year moves the seeded
// choices (where the turns of grounds start, order, turns), and another
// card key moves the card's own.
func Draw(user int64, year int, c Card) Background {
	u, y := strconv.FormatInt(user, 10), strconv.Itoa(year)
	start := newRNG(u, y, "grounds").intn(len(grounds))
	p := grounds[(start+max(c.Place, 0))%len(grounds)]
	if c.Kind == Opening || c.Kind == Best {
		p = night
	}
	r := newRNG(u, y, string(c.Kind), c.Key)
	var a art
	switch c.Kind {
	case Opening:
		a = opening(r, c.Types)
	case Mix:
		a = mix(r, c.Types, c.Names)
	case Time:
		a = tally(r, c.Hours)
	case Months:
		a = months(r, c)
	case Streak:
		a = streak(c, p)
	case Scores:
		a = scores(c.Scores)
	case People:
		a = people(c.People, c.Boxes, p)
	case Bookends:
		a = bookends(c)
	case Best:
		a = best(c.Picks)
	}
	return Background{Ground: p.ground, Text: p.text, Name: p.name, shapes: cutPaper(a.shapes, p), labels: a.labels}
}

// rng is splitmix64 seeded by an FNV-1a hash of its parts: small, and the
// same on every platform and Go release (math/rand's streams are not
// promised to stay).
type rng struct{ s uint64 }

func newRNG(parts ...string) *rng {
	h := fnv.New64a()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return &rng{h.Sum64()}
}

func (r *rng) next() uint64 {
	r.s += 0x9e3779b97f4a7c15
	z := r.s
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *rng) float() float64               { return float64(r.next()>>11) / (1 << 53) }
func (r *rng) between(a, b float64) float64 { return a + (b-a)*r.float() }
func (r *rng) intn(n int) int               { return int(r.next() % uint64(n)) } // #nosec G115 -- n is a small positive count
