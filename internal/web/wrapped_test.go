package web

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storycard"
	"github.com/mechie/butaca/internal/wrapbg"
)

// december is a day this year's Wrapped is offered.
var december = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// wrappedClient has a 2026 to tell, in December: three films in March,
// two with Alex Rivera and one with Sam, and a book with only the year.
func wrappedClient(t *testing.T) *client {
	t.Helper()
	return wrappedOn(t, dbtest.Migrated(t))
}

// wrappedOn is wrappedClient's year, on d.
func wrappedOn(t *testing.T, d *sql.DB) *client {
	t.Helper()
	c := newApp(t, d, at(december))
	for i, who := range []string{"Alex Rivera", "Alex Rivera, Sam", ""} {
		e := c.post("/add", form("type", "movie", "title", "Film "+string(rune('A'+i)), "then", "none"))
		c.post(e+"/log", form("status", "done", "finished_y", "2026", "finished_m", "3", "finished_d", fmt.Sprint(3+7*i),
			"score", fmt.Sprint(7+i), "companions", who))
	}
	b := c.post("/add", form("type", "book", "title", "Salt Roads", "then", "none"))
	c.post(b+"/log", form("status", "done", "finished_y", "2026", "score", "6"))
	return c
}

// The year as cards: each card's own section, people with their
// avatars, a share sheet per card and the whole set as a zip.
func TestWrapped(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	c := wrappedOn(t, d)
	page := c.get("/stats/2026/wrapped")
	for _, key := range []string{"year", "mix", "months", "streak", "people", "scores", "best", "bookends", "end"} {
		contains(t, key, page, `id="`+key+`"`, `action="/stats/2026/wrapped/`+key+`.jpg"`)
	}
	contains(t, "people", page, "Alex Rivera", `class="avatar story-avatar`, `data-i="A"`, "Sam")
	contains(t, "sharing", page, `data-hook="share-image"`, `action="/stats/2026/wrapped.zip"`, `name="names" value="hide" checked`,
		`/stats/2026/wrapped/people.jpg?names=hide`)
	contains(t, "the end", page, `href="/stats/2026"`)
	// Films added by hand have no runtime: no time card.
	lacks(t, "time", page, `id="time"`)
	// The year in review offers it from December, and before then it isn't
	// there.
	contains(t, "offer this year", c.get("/stats/2026"), `href="/stats/2026/wrapped"`)
	october := newApp(t, d)
	lacks(t, "offer this year in October", october.get("/stats/2026"), `href="/stats/2026/wrapped"`)
	for _, path := range []string{"/stats/2026/wrapped", "/stats/2026/wrapped/year.jpg", "/stats/2026/wrapped.zip"} {
		if w := october.req(http.MethodGet, path, nil); w.Code != http.StatusNotFound {
			t.Errorf("GET %s in October: %d", path, w.Code)
		}
	}
	e := c.post("/add", form("type", "movie", "title", "Old Film", "then", "none"))
	c.post(e+"/log", form("status", "done", "finished_y", "2025"))
	contains(t, "offer last year", c.get("/stats/2025"), `href="/stats/2025/wrapped"`, "Your 2025, wrapped")
	ca := *c
	ca.lang = "ca"
	contains(t, "Catalan", ca.get("/stats/2026/wrapped"), "Resum del 2026")

	// Nothing that year, or someone else's: no Wrapped.
	for _, path := range []string{"/stats/1999/wrapped", "/stats/1999/wrapped/year.jpg", "/stats/1999/wrapped.zip", "/stats/2026/wrapped/nope.jpg", "/stats/2026/wrapped/year"} {
		if w := c.req(http.MethodGet, path, nil); w.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}
	if w := c.as("robin@example.com").req(http.MethodGet, "/stats/2026/wrapped", nil); w.Code != http.StatusNotFound {
		t.Errorf("another user's year: %d", w.Code)
	} else if strings.Contains(w.Body.String(), `class="story`) {
		t.Error("an empty year's cards after its 404")
	}
	// A year shared with no one has no names to hide.
	lacks(t, "no names", c.get("/stats/2025/wrapped"), `name="names"`)
}

// Each card is a 1080×1920 picture, to download under a name in story
// order; hiding names changes the people card's picture alone.
func TestWrappedImages(t *testing.T) {
	t.Parallel()
	c := wrappedClient(t)
	get := func(path string) *bytes.Buffer {
		t.Helper()
		w := c.req(http.MethodGet, path, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", path, w.Code)
		}
		return w.Body
	}
	w := c.req(http.MethodGet, "/stats/2026/wrapped/people.jpg", nil)
	if ct, cd := w.Header().Get("Content-Type"), w.Header().Get("Content-Disposition"); ct != "image/jpeg" || !regexp.MustCompile(`^attachment; filename="butaca-2026-0\d-people\.jpg"$`).MatchString(cd) {
		t.Errorf("headers %q, %q", ct, cd)
	}
	img, err := jpeg.Decode(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 1080 || b.Dy() != 1920 {
		t.Errorf("size %v", b)
	}
	if bytes.Equal(w.Body.Bytes(), get("/stats/2026/wrapped/people.jpg?names=hide").Bytes()) {
		t.Error("hiding names left the people card as it was")
	}
	if !bytes.Equal(get("/stats/2026/wrapped/year.jpg").Bytes(), get("/stats/2026/wrapped/year.jpg?names=hide").Bytes()) {
		t.Error("hiding names changed a card with no names")
	}

	body := get("/stats/2026/wrapped.zip?names=hide")
	z, err := zip.NewReader(bytes.NewReader(body.Bytes()), int64(body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	var want []string
	for i, key := range []string{"year", "mix", "months", "streak", "scores", "people", "bookends", "best", "end"} {
		want = append(want, fmt.Sprintf("butaca-2026-%02d-%s.jpg", i+1, key))
	}
	if !slices.Equal(names, want) {
		t.Fatalf("zip holds %v, want %v", names, want)
	}
	r, err := z.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := jpeg.Decode(r); err != nil {
		t.Errorf("first file: %v", err)
	}
	// The zip's people card is the one picture, names shown or not.
	for _, q := range []string{"", "?names=hide"} {
		body := get("/stats/2026/wrapped.zip" + q)
		z, err := zip.NewReader(bytes.NewReader(body.Bytes()), int64(body.Len()))
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(z.File, func(f *zip.File) bool { return strings.HasSuffix(f.Name, "-people.jpg") })
		if i < 0 {
			t.Fatalf("zip%s has no people card", q)
		}
		r, err := z.File[i].Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b, get("/stats/2026/wrapped/people.jpg"+q).Bytes()) {
			t.Errorf("zip%s: the people card differs from its picture", q)
		}
	}
}

func TestOffersWrapped(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		year  int
		now   time.Time
		offer bool
	}{
		{2025, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), true},
		{2026, time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC), false},
		{2026, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), true},
		{2027, time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), false},
	} {
		if got := offersWrapped(tc.year, tc.now); got != tc.offer {
			t.Errorf("offersWrapped(%d, %s) = %v", tc.year, tc.now.Format(time.DateOnly), got)
		}
	}
}

func TestWrappedWords(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{"Alex Rivera": "A. R.", "sam": "S.", "Jo Ann de la Cruz": "J. A.", "  ": "?", "(Robin) Lee": "L.", "Élodie": "É.", "山田 Taro": "T.", "山田 太郎": "?", "ƒ Example": "E."} {
		if got := initials(name); got != want {
			t.Errorf("initials(%q) = %q, want %q", name, got, want)
		}
	}
	for s, want := range map[string]string{"març": "Març", "": "", "écran": "Écran"} {
		if got := capitalize(s); got != want {
			t.Errorf("capitalize(%q) = %q", s, got)
		}
	}
	for _, tc := range []struct{ title, season, want string }{
		{"Starlight Courier", "Starlight Courier Season 2", "Starlight Courier · Season 2"},
		{"Paper Moons", "Season 1", "Paper Moons · Season 1"},
		{"Paper Moons", "Paper Moons", "Paper Moons"},
		{"Paper Moons", "Paper Moons: Part 2", "Paper Moons · Part 2"},
		{"It", "Itchy Days", "It · Itchy Days"},
		{"Northbound", "", "Northbound"},
	} {
		if got := passTitle(store.RecentPass{Title: tc.title, SeasonTitle: tc.season}); got != tc.want {
			t.Errorf("passTitle(%q, %q) = %q, want %q", tc.title, tc.season, got, tc.want)
		}
	}
	for s, want := range map[string]string{"Pel·lícules": "pel·lícules", "": "", "Écran": "écran"} {
		if got := lower(s); got != want {
			t.Errorf("lower(%q) = %q", s, got)
		}
	}
	if firstLetter("élan") != "É" || firstLetter("") != "?" {
		t.Error("firstLetter")
	}
}

// The pictures' colours are app.css's dark ones: the types' and the
// avatars'.
func TestWrappedColors(t *testing.T) {
	t.Parallel()
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	hex := func(c color.RGBA) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }
	for typ, c := range typeColors {
		re := regexp.MustCompile(`--c-` + typ + `: light-dark\(#[0-9a-f]{6}, (#[0-9a-f]{6})\)`)
		m := re.FindSubmatch(css)
		if m == nil || string(m[1]) != hex(c) {
			t.Errorf("%s: app.css has %q, the pictures %s", typ, m, hex(c))
		}
	}
	if !bytes.Contains(css, []byte(".avatar {")) || !bytes.Contains(css, []byte("background: "+hex(avatarColors[0])+"; }")) {
		t.Errorf("avatar colour 0 %s isn't .avatar's", hex(avatarColors[0]))
	}
	for i, c := range avatarColors[1:] {
		if want := fmt.Sprintf(".av-%d { background: %s; }", i+1, hex(c)); !bytes.Contains(css, []byte(want)) {
			t.Errorf("app.css lacks %q", want)
		}
	}
}

// The demo library tells this year with every card.
func TestWrappedDemo(t *testing.T) {
	t.Parallel()
	d, dir := dbtest.Migrated(t), t.TempDir()
	c := newApp(t, d, withCovers(dir), at(december))
	c.get("/")
	if err := demo.Seed(t.Context(), &store.Store{DB: d}, 1, testNow(), dir); err != nil {
		t.Fatal(err)
	}
	page := c.get("/stats/2026/wrapped")
	for _, key := range []string{"year", "mix", "time", "months", "streak", "people", "scores", "best", "bookends", "end"} {
		contains(t, key, page, `id="`+key+`"`)
	}
	// The people card's picture shows their photos.
	people := c.get("/stats/2026/wrapped/people.jpg")
	if _, err := d.ExecContext(t.Context(), `UPDATE people SET photo_path = NULL`); err != nil {
		t.Fatal(err)
	}
	if people == c.get("/stats/2026/wrapped/people.jpg") {
		t.Error("the people card is the same without photos")
	}
}

// A request that has gone takes no turn to draw, even when one is free.
func TestRenderingCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	for range 20 {
		if rendering(r) {
			rendered()
			t.Fatal("a cancelled request took a turn")
		}
	}
	if n := len(renders); n != 0 {
		t.Fatalf("%d turns held", n)
	}
}

// Every card has its cut-paper art, inline in its band, its ground as
// its class, and its words in the colour its ground keeps contrast
// with; art that draws the card's chart takes its place, and its share
// image is the same drawing.
func TestWrappedBackgrounds(t *testing.T) {
	t.Parallel()
	c := wrappedClient(t)
	page := c.get("/stats/2026/wrapped")
	cards := strings.Count(page, `<section class="story-card`)
	if n := strings.Count(page, `<div class="story-bg" aria-hidden="true"><svg class="wrapbg" viewBox="0 960 1080 756"`); n != cards || cards == 0 {
		t.Errorf("%d backgrounds for %d cards", n, cards)
	}
	// Each card's words take the ink its ground calls for; two cards in a
	// row never share a ground, and no two cards share their shapes.
	grounds := map[string]string{}
	prev := ""
	shapes := map[string]string{}
	for _, m := range regexp.MustCompile(`<section class="story-card card-(\w+) ink-(dark|light) ground-(\w+)"[^>]*>\s*<div class="story-bg" aria-hidden="true"><svg class="wrapbg"[^>]*>(.*?)</svg>`).FindAllStringSubmatch(page, -1) {
		key, ink, ground := m[1], m[2], m[3]
		grounds[key] = ground
		if want := map[bool]string{true: "light", false: "dark"}[ground == "night"]; ink != want {
			t.Errorf("%s: ink-%s on %s", key, ink, ground)
		}
		if ground == prev {
			t.Errorf("%s: the card before it has the same ground, %s", key, ground)
		}
		if other, ok := shapes[m[4]]; ok && m[4] != "" {
			t.Errorf("%s draws the same shapes as %s", key, other)
		}
		prev, shapes[m[4]] = ground, key
	}
	if len(grounds) != cards {
		t.Errorf("read the grounds of %d cards, of %d", len(grounds), cards)
	}
	if grounds["year"] != "night" || grounds["best"] != "night" {
		t.Errorf("the year and the best of are on %s and %s, not night", grounds["year"], grounds["best"])
	}
	// the charts the backgrounds draw are read out in words instead
	for key, want := range map[string]string{"mix": `<ul class="sr"><li>`, "months": `<ul class="sr"><li>January: `,
		"scores": `<ul class="sr"><li>1: `, "streak": `<p class="sr">`} {
		card := page[strings.Index(page, `id="`+key+`"`):]
		card = card[:strings.Index(card, "</section>")]
		contains(t, key+" in words", card, want)
		lacks(t, key+" chart", card, `<svg class="columns`, "story-chips")
	}
	if w := c.req(http.MethodGet, "/static/wrapped-grain.png", nil); w.Code != http.StatusOK {
		t.Errorf("grain: %d", w.Code)
	}

	// The inks and grounds are the drawing's colours, in app.css.
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	hexes := map[string]string{}
	for place := range 4 {
		for _, k := range []wrapbg.Kind{wrapbg.Opening, wrapbg.Plain} {
			b := wrapbg.Draw(1, 2026, wrapbg.Card{Kind: k, Place: place})
			ink, g := b.Text, b.Ground
			name := map[bool]string{true: "light", false: "dark"}[ink.R > 0x80]
			hexes[b.Name] = fmt.Sprintf("%02x%02x%02x", g.R, g.G, g.B)
			for _, want := range []string{
				fmt.Sprintf(".story-card.ink-%s { color: #%02x%02x%02x; }", name, ink.R, ink.G, ink.B),
				fmt.Sprintf(".story-card.ground-%s { --story-bg: #%s; }", b.Name, hexes[b.Name]),
			} {
				if !strings.Contains(string(css), want) {
					t.Errorf("app.css lacks %q", want)
				}
			}
		}
	}
	if len(hexes) != 5 {
		t.Errorf("%d grounds: %v", len(hexes), hexes)
	}
	contains(t, "grain", string(css), "url(/static/wrapped-grain.png)")
	for typ, col := range typeColors {
		if got := wrapbg.TypeColor(typ); got.R != col.R || got.G != col.G || got.B != col.B {
			t.Errorf("%s: wrapbg draws %v, the cards %v", typ, got, col)
		}
	}

	// The share image is drawn once, then kept.
	first := c.req(http.MethodGet, "/stats/2026/wrapped/months.jpg", nil).Body.Bytes()
	again := c.req(http.MethodGet, "/stats/2026/wrapped/months.jpg", nil).Body.Bytes()
	if len(first) == 0 || !bytes.Equal(first, again) {
		t.Error("the share image changed between two downloads")
	}
	img, err := jpeg.Decode(bytes.NewReader(first))
	if err != nil {
		t.Fatal(err)
	}
	// the months card's ground, under its grain
	var want [3]uint32
	if _, err := fmt.Sscanf(hexes[grounds["months"]], "%02x%02x%02x", &want[0], &want[1], &want[2]); err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(40, 200).RGBA()
	for k, got := range []uint32{r >> 8, g >> 8, b >> 8} {
		if d := int(got) - int(want[k]); d < -24 || d > 24 {
			t.Errorf("share image at 40,200: %d %d %d, want the background's %s", r>>8, g>>8, b>>8, grounds["months"])
			break
		}
	}
	bg := paperBackground{draw: wrapbg.Draw(1, 2026, wrapbg.Card{Kind: wrapbg.Plain})}
	if bg.Image(10, 10) != nil || bg.Image(wrapbg.W, 10) != nil || bg.Image(10, wrapbg.H) != nil || bg.Image(storycard.Width, storycard.Height) == nil {
		t.Error("a background is drawn at its own size only")
	}
}

// What each card's art draws from the year's facts, in the reader's
// words.
func TestPaperCard(t *testing.T) {
	t.Parallel()
	s := &server{}
	var f wrappedFacts
	f.Year = 2026
	f.ByType = []store.TypeCount{{Type: "movie", Count: 5}, {Type: "book", Count: 2}}
	f.Months = []monthColumn{
		{Month: 1, Segments: []monthSegment{{Type: "movie", Count: 2}}},
		{Month: 12, Segments: []monthSegment{{Type: "book", Count: 1}, {Type: "movie", Count: 3}}},
		{Month: 13, Segments: []monthSegment{{Type: "book", Count: 1}}},
	}
	f.Busiest = 12
	f.Streak = streakView{Weeks: 3, FromM: 1, FromD: 5, ToM: 1, ToD: 25}
	f.Watched.Movies, f.Watched.Shows = 100, 51
	f.scores.Spread = [10]int{2: 1, 8: 4}
	f.Companions = []store.Companion{{Times: 9}, {Times: 4}, {Times: 2}, {Times: 1}}
	f.Top = []topItems{{Type: "movie", Rows: []store.Row{{Score: 8.6}}}, {Type: "book"}}
	f.Bookends.First.ID, f.Bookends.First.Finished = 1, "2026-01-01"
	f.Bookends.Last.ID, f.Bookends.Last.Finished = 2, "2026-07"
	letters := `"Letters":["G","F","M","A","M","J","J","A","S","O","N","D"]`
	cards := map[string]wrappedCard{
		"mix": {Key: "mix", Chips: []wrappedChip{{"movie", "5 pel·lícules"}, {"book", "2 llibres"}}},
		"streak": {Key: "streak", Strip: &wrappedStrip{From: 1, To: 3, Label: "Del 5 al 25 de gener",
			Weeks:  []stripWeek{{Class: "empty"}, {Class: "run"}, {Class: "run"}, {Class: "run"}, {Class: "logged"}, {Class: "empty"}},
			Months: []stripMonth{{Week: 0, Month: 1}, {Week: 5, Month: 2}}}},
	}
	for key, want := range map[string]string{
		"year":     `{"Kind":"opening","Types":[{"Type":"movie","N":5},{"Type":"book","N":2}]}`,
		"mix":      `{"Kind":"mix","Types":[{"Type":"movie","N":5},{"Type":"book","N":2}],"Names":["5 pel·lícules","2 llibres"]}`,
		"time":     `{"Kind":"time","Hours":3}`,
		"months":   `{"Kind":"months","Months":[[{"Type":"movie","N":2}],null,null,null,null,null,null,null,null,null,null,[{"Type":"book","N":1},{"Type":"movie","N":3}]],"Busiest":12,` + letters + `}`,
		"streak":   `{"Kind":"streak",` + letters + `,"Logged":[false,true,true,true,true,false],"From":1,"Len":3,"Span":"Del 5 al 25 de gener","Starts":[0,5]}`,
		"scores":   `{"Kind":"scores","Scores":[0,0,1,0,0,0,0,0,4,0]}`,
		"people":   `{"Kind":"people","People":[9,4,2]}`,
		"bookends": `{"Kind":"bookends",` + letters + `,"Marks":[0,0.5357142857142857]}`,
		"best":     `{"Kind":"best","Picks":[{"Score":9}]}`,
		"end":      `{"Kind":"plain"}`,
	} {
		c, ok := cards[key]
		if !ok {
			c = wrappedCard{Key: key}
		}
		pc, chart := s.paperCard(i18n.For("ca"), f, c)
		b, err := json.Marshal(pc)
		if err != nil {
			t.Fatal(err)
		}
		got := regexp.MustCompile(`,"\w+":(?:null|0|""|\[null(?:,null)*\]|\[""(?:,"")*\]|\[0(?:,0)*\])|"\w+":(?:null|0|""|\[null(?:,null)*\]|\[""(?:,"")*\]|\[0(?:,0)*\]),?`).ReplaceAllString(string(b), "")
		if got != want {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
		if chart != (key == "mix" || key == "months" || key == "streak" || key == "scores") {
			t.Errorf("%s: draws the chart: %v", key, chart)
		}
	}
	// rings and stems meet the photos and covers where the share image
	// puts them
	for _, c := range []wrappedCard{
		{Key: "people", Title: "Amb qui", People: []wrappedPerson{{ID: 1, Name: "Alex"}, {ID: 2, Name: "Sam"}}},
		{Key: "bookends", Title: "El primer", Covers: []wrappedCover{{Type: "movie", Caption: "Un"}, {Type: "book", Caption: "Dos"}}},
	} {
		pc, _ := s.paperCard(i18n.For("ca"), f, c)
		slots := storycard.ImageSlots(storyLayout(i18n.For("ca"), f.Year, c))
		if len(pc.Boxes) != 2 || len(slots) != 2 {
			t.Fatalf("%s: boxes %v, slots %v", c.Key, pc.Boxes, slots)
		}
		for i, r := range slots {
			if b := pc.Boxes[i]; b != (wrapbg.Box{X: float64(r.Min.X), Y: float64(r.Min.Y), W: float64(r.Dx()), H: float64(r.Dy())}) {
				t.Errorf("%s: box %d %v, slot %v", c.Key, i, b, r)
			}
		}
	}
	// the best of picks as many as the card's covers, six
	top := f.Top
	f.Top = nil
	for range 7 {
		f.Top = append(f.Top, topItems{Rows: []store.Row{{Score: 7}}})
	}
	if pc, _ := s.paperCard(i18n.For("en"), f, wrappedCard{Key: "best"}); len(pc.Picks) != 6 {
		t.Errorf("best of seven types: %d picks", len(pc.Picks))
	}
	f.Top = top
	// a streak card with no strip draws no weeks
	if pc, _ := s.paperCard(i18n.For("en"), f, wrappedCard{Key: "streak"}); pc.Span != "" || pc.Len != 0 || pc.Logged != nil {
		t.Errorf("streak with no strip: %+v", pc)
	}
	// the latest the same as the first is one cover, one mark
	f.Bookends.Last = f.Bookends.First
	if pc, _ := s.paperCard(i18n.For("en"), f, wrappedCard{Key: "bookends"}); len(pc.Marks) != 1 || pc.Letters[0] != "J" {
		t.Errorf("one finish: %v, %v", pc.Marks, pc.Letters)
	}
}

func TestYearPart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		date fuzzy.Date
		want float64
	}{
		{"2026-01-01", 0}, {"2026-12-31", 1}, {"2026-07-02", 182.0 / 364}, {"2026-02", 45.0 / 364},
		{"2026", 0.5}, {"2025-12-31", 0.5}, {"", 0.5},
	} {
		if got := yearPart(2026, c.date); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("yearPart(%q) = %v, want %v", c.date, got, c.want)
		}
	}
	if got := yearPart(2024, "2024-12-31"); got != 1 {
		t.Errorf("a leap year's last day: %v", got)
	}
}

// The art's labels go to the share image as they are, each anchored at
// its own end.
func TestPaperLabels(t *testing.T) {
	t.Parallel()
	bg := paperBackground{draw: wrapbg.Draw(1, 2026, wrapbg.Card{Kind: wrapbg.Scores, Scores: [10]int{9: 1}})}
	ls := bg.Labels()
	if len(ls) != 10 || ls[9].Text != "10" || ls[9].Align != storycard.Center || !ls[9].Bold || ls[9].Size != 41 || ls[9].Y != 1686 {
		t.Errorf("labels %+v", ls)
	}
	want := bg.draw.Labels()
	for i, l := range ls {
		if l.X != want[i].X || l.Y != want[i].Y {
			t.Errorf("label %d at %v,%v, drawn at %v,%v", i, l.X, l.Y, want[i].X, want[i].Y)
		}
	}
	mix := paperBackground{draw: wrapbg.Draw(1, 2026, wrapbg.Card{Kind: wrapbg.Mix, Types: []wrapbg.TypeCount{{Type: "movie", N: 2}}, Names: []string{"2 movies"}})}
	if ls := mix.Labels(); len(ls) != 1 || ls[0].Align != storycard.Left {
		t.Errorf("mix labels %+v", ls)
	}
	if g := bg.Ground(); g != bg.draw.Name || g == "" {
		t.Errorf("ground %q", g)
	}
}
