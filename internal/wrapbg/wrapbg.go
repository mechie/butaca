// Package wrapbg draws Wrapped's story cards: "cut paper", the card's
// own numbers as paper shapes with hard shadows over the whole card, on
// a ground of its colour under a fine grain, with its words laid out
// among them (decision "Wrapped cards").
//
// Draw lays a card out once, in the share image's 1080×1920: the shapes,
// every line of words, and where its covers and photos go, measured in
// the cards' own font so that words shrink or wrap to their room and the
// art keeps clear of them. The page shows that layout (the shapes as
// inline SVG, the words and pictures placed over it) and the share image
// is drawn from it, so the two match.
package wrapbg

import (
	"hash/fnv"
	"image/color"
	"math"
	"slices"
	"strconv"

	"github.com/mechie/butaca/internal/storycard"
)

// The card's size, and the SVG's coordinate space.
const (
	W = storycard.Width
	H = storycard.Height
)

// Kind is what a card shows, which decides its layout and its art.
type Kind string

const (
	Opening  Kind = "opening"  // the total, under a mark per title by type
	Mix      Kind = "mix"      // a row of tiles per type, a tile per title
	Time     Kind = "time"     // tally marks, one per hour
	Months   Kind = "months"   // a column per month, a tile per title
	Streak   Kind = "streak"   // a bar per week, the streak's the tallest
	Scores   Kind = "scores"   // a column per score, 1 to 10, a tile per title
	People   Kind = "people"   // rings per person, one per time together
	Bookends Kind = "bookends" // the year as a calendar, the first and last on it
	// Achievements is a mountain per game, a layer per unlock.
	Achievements Kind = "achievements"
	Perfect      Kind = "perfect"  // the games at 100%, as a hand of playing cards
	Played       Kind = "played"   // a paper snake, a stripe per hour, a colour per game
	Album        Kind = "album"    // a sticker album, the cover of each month's game in it
	Comeback     Kind = "comeback" // a calendar leaf per month without a game
	Best         Kind = "best"     // a band per pick in its cover's tint, behind the covers
	End          Kind = "end"      // the covers in a row, the year's numbers, its marks
)

// TypeCount is how many titles of one type (store types: "movie",
// "show", …) a card counts, and what to call them.
type TypeCount struct {
	Type string
	N    int
	Num  string // Mix: N written out
	Name string // Mix: "movies"
}

// Person is someone on the card and how often they were there.
type Person struct {
	Name  string // a first line of the card's for the first, with its comma
	Times string // "23 times"
	N     int
}

// Finish is one end of the year: when, as a kicker, day and month, what,
// and how far through the year it was, 0 to 1.
type Finish struct {
	When, Day, Month, Title string
	At                      float64
}

// Pick is one of the year's best: its cover's tint ("#rrggbb", as
// covers.Tint gives it; "" for none), its score, 1 to 10, or 0 for none,
// and its caption.
type Pick struct {
	Tint        string
	Score       int
	Type, Title string
}

// Fact is one of the recap's numbers.
type Fact struct{ Label, Value string }

// Card is the data a card is drawn from. Only the fields of its Kind are
// read; words in it come already translated.
type Card struct {
	Kind  Kind
	Key   string // the card's own name: seeds its shapes
	Place int    // the card's place in the story, from 0: picks its ground
	// Sky is the place, from 1, whose ground is sky, which the others
	// take their turns round; 0 for any.
	Sky int

	// Brand is the line over "butaca" in a picture's top right corner.
	// On the page, with none, that corner is left for the share button,
	// and the recap's foot for its links.
	Brand string
	// Frame is the page's card when it fills a screen of another shape;
	// none is the picture's 1080×1920.
	Frame Frame

	Kicker string
	Head   []string // Opening, Months, End: a headline's lines; Best: one
	Figure string   // the big figure
	Unit   string   // Months, Streak: the word beside or under it; Comeback: the game
	Line   string
	Notes  []string
	Badge  string // Opening

	Types   []TypeCount     // Opening, Mix, End: the year's titles by type
	Months  [12][]TypeCount // Months: each month's finishes by type
	Letters [12]string      // Months, Streak, Bookends: the months' initials
	Count   int             // Time: what the tally counts
	Logged  []bool          // Streak: a flag per week of the year so far, Monday-led, 1 Jan's week first
	From    int             // Streak: the longest streak's first week, from 0
	Len     int             // Streak: its length in weeks
	Scores  [10]int         // Scores: titles scored 1 to 10
	People  []Person        // People: most often first, up to three
	Ends    []Finish        // Bookends: one or two
	Picks   []Pick          // Best: best first, up to six
	Covers  int             // End: how many covers its row has, up to five
	Facts   []Fact          // End
	Peaks   []Peak          // Achievements: most unlocks first
	Rarest  Rarest          // Achievements: with no Kicker, none
	Hand    []int           // Perfect: how many achievements each game had, 0 for not known
	More    int             // Perfect: the games on the last card, face down
	Runs    []Run           // Played: the snake from its head, up to six
	Slots   []Slot          // Album: the twelve months
	Leaves  []Leaf          // Comeback: the months away, in order
}

// Frame is a card as tall as a screen, in the card's units (1080 wide):
// H in all, Top of it under the story's marks at the top and Foot under
// the phone's own bar at the bottom, which only the art goes under. The
// layout is the picture's, with the room left over between its words at
// the top and at the foot.
type Frame struct{ H, Top, Foot float64 }

// fit is the frame a card is laid out in: f, or the picture's when f has
// no room for it.
func (f Frame) fit() Frame {
	if f.Top < 0 || f.Foot < 0 || f.H-f.Top-f.Foot < H || f.H > 2*H { //nomutant:conditionals-boundary exactly the picture's room lays out as it does
		return Frame{H: H}
	}
	return f
}

// Block is some of the card's words that belong together, a line or
// more, and what they are: "title", "figure", "line", "notes", "badge",
// "person0"…, "end0"…, "run0"….
type Block struct {
	Role  string
	Lines []storycard.Text
	Said  string // what a mark beside them stands for, for screen readers
}

// Box is where a cover or a photo goes, turned Deg degrees; R is its
// corners' radius, 0 for a cover's.
type Box struct {
	X, Y, W, H, Deg float64
	R               float64
	Round           bool
}

// Drawing is a card laid out: a ground, the ink its words are in, the
// shapes back to front, the words, and where its pictures go.
type Drawing struct {
	Ground color.NRGBA
	Ink    color.NRGBA
	Name   string // the ground's name, for the page's class: night, pink, sky, yellow, mint
	Words  []Block
	Pics   []Box
	Tags   []storycard.Tag // the scores on Best's covers
	H      int             // how tall: the picture's H, or its frame's
	Top    float64         // how much of its top is under the story's marks
	Foot   float64         // and of its bottom under the phone's bar

	key    string
	groups []group
	labels []storycard.Text // the art's own words: a month's initial, a count
}

// Texts are all the card's words, for the share image to write.
func (d Drawing) Texts() []storycard.Text {
	out := append([]storycard.Text(nil), d.labels...)
	for _, b := range d.Words {
		out = append(out, b.Lines...)
	}
	return out
}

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

// TypeColor is the type's chart colour (app.css, --c-*, dark values).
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

// grounds is the order cards take their grounds in, a step per card, so
// two cards in a row never share one. The opening card and Best of, the
// story's first card and its payoff, are on night instead.
var grounds = []palette{pink, sky, yellow, mint}

// Draw lays out and draws a card for one user and year. The same
// arguments always give the same drawing; another user or year moves the
// seeded choices (where the turns of grounds start, order, turns), and
// another card key moves the card's own.
func Draw(user int64, year int, c Card) Drawing {
	u, y := strconv.FormatInt(user, 10), strconv.Itoa(year)
	start := newRNG(u, y, "grounds").intn(len(grounds))
	if n := len(grounds); c.Sky > 0 {
		start = (slices.Index(grounds, sky) + n - (c.Sky-1)%n) % n
	}
	p := grounds[(start+max(c.Place, 0))%len(grounds)]
	if c.Kind == Opening || c.Kind == Best {
		p = night
	}
	f := c.Frame.fit()
	a := &art{p: p, r: newRNG(u, y, string(c.Kind), c.Key), page: c.Brand == "",
		h: f.H, lead: f.Top, foot: f.Foot, e: f.H - f.Top - f.Foot - H}
	switch c.Kind {
	case Opening:
		a.opening(c)
	case Mix:
		a.mix(c)
	case Time:
		a.time(c)
	case Months:
		a.months(c)
	case Streak:
		a.streak(c)
	case Scores:
		a.scores(c)
	case People:
		a.people(c)
	case Bookends:
		a.bookends(c)
	case Achievements:
		a.achievements(c)
	case Perfect:
		a.perfect(c)
	case Played:
		a.played(c)
	case Album:
		a.album(c)
	case Comeback:
		a.comeback(c)
	case Best:
		a.best(c)
	case End:
		a.end(c)
	}
	a.corner(c)
	return Drawing{Ground: p.ground, Ink: p.text, Name: p.name, Words: a.words, Pics: a.pics, Tags: a.tags, H: int(math.Round(f.H)), Top: f.Top, Foot: f.Foot,
		key: c.Key, groups: a.groups, labels: a.labels}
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

// typeIndex orders types for glyphs: each type keeps its own mark.
func typeIndex(t string) int {
	for i, s := range typeOrder {
		if s == t {
			return i
		}
	}
	return len(typeOrder) - 1
}
