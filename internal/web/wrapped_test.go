package web

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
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
	contains(t, "people", page, "Alex Rivera", `class="avatar story-avatar`, `data-i="A"`, "Sam", `<p class="story-person1"><a href="/people/`)
	contains(t, "sharing", page, `data-hook="share-image"`, `formaction="/stats/2026/wrapped.zip"`, `name="names" value="hide" checked`,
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
	for _, key := range []string{"year", "mix", "time", "months", "streak", "people", "scores", "achievements", "perfect", "played", "album", "comeback", "best", "bookends", "end"} {
		contains(t, key, page, `id="`+key+`"`)
	}
	contains(t, "a game played before", page, ` <span class="sr">Played before</span></a></p>`)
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

// The page shows each card as its picture is drawn: the art inline, its
// ground and ink as classes, and its words and pictures placed over it,
// every one of them, by the year's stylesheet.
func TestWrappedPage(t *testing.T) {
	t.Parallel()
	c := wrappedClient(t)
	page := c.get("/stats/2026/wrapped")
	cards := strings.Count(page, `<section class="story-card`)
	if n := strings.Count(page, `<svg class="wrapbg" viewBox="0 0 1080 1920"`); n != cards || cards == 0 {
		t.Errorf("%d drawings for %d cards", n, cards)
	}
	lacks(t, "the brand, on the page", page, ">butaca</text>")
	grounds := map[string]string{}
	prev := ""
	for _, m := range regexp.MustCompile(`<section class="story-card card-(\w+) ink-(dark|light) ground-(\w+)"`).FindAllStringSubmatch(page, -1) {
		key, ink, ground := m[1], m[2], m[3]
		grounds[key] = ground
		if want := map[bool]string{true: "light", false: "dark"}[ground == "night"]; ink != want {
			t.Errorf("%s: ink-%s on %s", key, ink, ground)
		}
		if ground == prev {
			t.Errorf("%s: the card before it has the same ground, %s", key, ground)
		}
		prev = ground
	}
	if len(grounds) != cards {
		t.Errorf("read the grounds of %d cards, of %d", len(grounds), cards)
	}

	sheet := regexp.MustCompile(`<link rel="stylesheet" href="(/stats/2026/wrapped\.css\?v=\w+)">`).FindStringSubmatch(page)
	if sheet == nil {
		t.Fatal("the page has no stylesheet of its own")
	}
	w := c.req(http.MethodGet, sheet[1], nil)
	if ct := w.Header().Get("Content-Type"); w.Code != http.StatusOK || ct != "text/css; charset=utf-8" {
		t.Fatalf("wrapped.css: %d, %q", w.Code, ct)
	}
	var placed, shown []string
	for _, m := range regexp.MustCompile(`(?m)^#(\S+) \{ .*; \}$`).FindAllStringSubmatch(w.Body.String(), -1) {
		placed = append(placed, m[1])
	}
	for _, m := range regexp.MustCompile(`id="(\w+-(?:w\d+-\d+|p\d+|t\d+))"`).FindAllStringSubmatch(page, -1) {
		shown = append(shown, m[1])
	}
	slices.Sort(placed)
	slices.Sort(shown)
	if !slices.Equal(placed, shown) || len(shown) < 40 {
		t.Errorf("the page shows %q\nand the stylesheet places %q", shown, placed)
	}
	if w := c.req(http.MethodGet, "/stats/1999/wrapped.css", nil); w.Code != http.StatusNotFound {
		t.Errorf("an empty year's stylesheet: %d", w.Code)
	}
	if w := c.as("robin@example.com").req(http.MethodGet, sheet[1], nil); w.Code != http.StatusNotFound {
		t.Errorf("another user's stylesheet: %d", w.Code)
	}
	// a page's own is the browser's to keep, another page's isn't
	if cc := w.Header().Get("Cache-Control"); cc != "private, max-age=31536000, immutable" {
		t.Errorf("the page's stylesheet: Cache-Control %q", cc)
	}
	if cc := c.req(http.MethodGet, "/stats/2026/wrapped.css?v=gone", nil).Header().Get("Cache-Control"); cc != "private, no-cache" {
		t.Errorf("a stylesheet no longer kept: Cache-Control %q", cc)
	}
	if now := c.req(http.MethodGet, "/stats/2026/wrapped.css?v=gone", nil); now.Body.String() != w.Body.String() {
		t.Error("a stylesheet no longer kept isn't made again")
	}

	// what the drawings count is read out
	for key, want := range map[string]string{"mix": `<ul class="sr"><li>`, "months": `<ul class="sr"><li>January: `, "scores": `<ul class="sr"><li>1: `, "streak": `<ul class="sr"><li>`} {
		card := page[strings.Index(page, `id="`+key+`"`):]
		contains(t, key+" in words", card[:strings.Index(card, "</section>")], want)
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
		for _, k := range []wrapbg.Kind{wrapbg.Opening, wrapbg.Mix} {
			b := wrapbg.Draw(1, 2026, wrapbg.Card{Kind: k, Place: place})
			name := map[bool]string{true: "light", false: "dark"}[b.Ink.R > 0x80]
			hexes[b.Name] = fmt.Sprintf("%02x%02x%02x", b.Ground.R, b.Ground.G, b.Ground.B)
			for _, want := range []string{
				fmt.Sprintf(".story-card.ink-%s { --ink: #%02x%02x%02x; }", name, b.Ink.R, b.Ink.G, b.Ink.B),
				fmt.Sprintf(".story-card.ground-%s { --ground: #%s; }", b.Name, hexes[b.Name]),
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
}

// Where a line, a cover, a photo and a tag go, in the stylesheet.
func TestWrappedRules(t *testing.T) {
	t.Parallel()
	c := wrappedCard{Key: "k", drawn: drawing(wrapbg.Drawing{
		Words: []wrapbg.Block{{Role: "title", Lines: []storycard.Text{{X: 108, Y: 193, Size: 100, S: "A", Weight: storycard.ExtraBold, Track: -0.03}}},
			{Role: "line", Lines: []storycard.Text{{X: 540, Y: 85, Size: 100, S: "B", Weight: storycard.Bold, Align: storycard.Center}, {X: 972, Y: 85, Size: 54, S: "C", Align: storycard.Right, Weight: storycard.Regular}}}},
		Pics: []wrapbg.Box{{X: 108, Y: 216, W: 324, H: 432, Deg: -7}, {X: 0, Y: 0, W: 108, H: 108, Round: true}},
		Tags: []storycard.Tag{{X: 108, Y: 216, W: 54, H: 54, R: 27, Text: storycard.Text{Size: 54, S: "9"}}},
	})}
	want := `#k-w0-0 { top: 10.000cqi; left: 10.000cqi; font-size: 9.259cqi; font-weight: 800; letter-spacing: -0.030em; }
#k-w1-0 { top: 0.000cqi; left: 50.000cqi; transform: translateX(-50%); font-size: 9.259cqi; font-weight: 700; }
#k-w1-1 { top: 3.620cqi; right: 10.000cqi; font-size: 5.000cqi; font-weight: 400; }
#k-p0 { left: 10.000cqi; top: 20.000cqi; width: 30.000cqi; height: 40.000cqi; transform: rotate(-7.00deg); }
#k-p1 { left: 0.000cqi; top: 0.000cqi; width: 10.000cqi; height: 10.000cqi; font-size: 4.200cqi; }
#k-t0 { left: 10.000cqi; top: 20.000cqi; width: 5.000cqi; height: 5.000cqi; border-radius: 2.500cqi; font-size: 5.000cqi; }
`
	if got := c.rules(); got != want {
		t.Errorf("rules:\n%s\nwant:\n%s", got, want)
	}
	if got := wrappedRules(nil); len(got) != 0 {
		t.Errorf("no cards' rules: %q", got)
	}
	if h := c.Heading(); len(h.Lines) != 1 || h.Lines[0] != (wrappedText{"k-w0-0", "A"}) {
		t.Errorf("heading %+v", h)
	}
	if w := c.Words(); len(w) != 1 || w[0].ID != "k-w1" || w[0].Role != "line" {
		t.Errorf("words %+v", w)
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

func drawing(d wrapbg.Drawing) func() wrapbg.Drawing { return func() wrapbg.Drawing { return d } }

// A page's stylesheet is the one it was laid out with, though the
// library changes before the browser asks for it.
func TestWrappedPageKeepsItsStylesheet(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	c := wrappedOn(t, d)
	link := regexp.MustCompile(`href="(/stats/2026/wrapped\.css\?v=\w+)"`)
	url := link.FindStringSubmatch(c.get("/stats/2026/wrapped"))[1]
	before := c.get(url)
	if _, err := d.Exec(`UPDATE passes SET deleted_at = '2026-12-01T00:00:00Z' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if now := link.FindStringSubmatch(c.get("/stats/2026/wrapped"))[1]; now == url {
		t.Fatal("the change left the cards as they were: the test checks nothing")
	}
	if c.get(url) != before {
		t.Error("the open page's stylesheet changed with the library")
	}
}

// The quiet month is said when it's alone, of the months there have been.
func TestMonthNotesQuiet(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		totals [12]int
		weeks  int // logged so far
		want   []string
	}{
		{[12]int{9, 4, 3, 2, 5, 5, 5, 5, 5, 5, 5, 5}, 53, []string{"April was the quiet one: 2"}},
		{[12]int{9, 4, 3, 2, 2, 5, 5, 5, 5, 5, 5, 5}, 53, nil},
		{[12]int{9, 4, 3, 2, 5, 5, 5, 5, 5, 5, 5, 2}, 53, nil},
		{[12]int{9, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 5}, 53, nil},
		{[12]int{9, 4, 0, 2, 0, 5, 5, 5, 5, 5, 5, 5}, 53, []string{"2 months had nothing"}},
		{[12]int{9, 4, 7}, 10, []string{"February was the quiet one: 4"}},
		{[12]int{9}, 3, nil},
		{[12]int{9, 4, 7}, 0, []string{"9 months had nothing"}},
	} {
		var f wrappedFacts
		f.Year, f.Busiest, f.MonthCounts.Totals = 2025, 1, c.totals
		f.streak.Logged = make([]bool, c.weeks)
		if got := monthNotes(i18n.For(i18n.Default), f); !slices.Equal(got, c.want) {
			t.Errorf("%v, %d weeks in: %q, want %q", c.totals, c.weeks, got, c.want)
		}
	}
}

// On a phone taller than a card, the page's cards are laid out as tall
// as its screen (the screen cookie), the picture still 1080×1920.
func TestWrappedFillsTheScreen(t *testing.T) {
	t.Parallel()
	c := wrappedClient(t)
	c.screen = "390x844x47x34" // 2337 tall, 285 of it under the marks, 94 under the bar
	page := c.get("/stats/2026/wrapped")
	contains(t, "a tall phone", page, `<div class="wrapped fill" data-story`, `<svg class="wrapbg" viewBox="0 0 1080 2337"`)
	lacks(t, "a tall phone", page, `viewBox="0 0 1080 1920"`)
	sheet := regexp.MustCompile(`href="(/stats/2026/wrapped\.css\?v=\w+)"`).FindStringSubmatch(page)
	if sheet == nil {
		t.Fatal("the page has no stylesheet of its own")
	}
	const rule = ".wrapped.fill { --card-h: 2.1639; --share-top: 14.591%; --foot: 8.704cqi; }\n"
	css := c.req(http.MethodGet, sheet[1], nil).Body.String()
	if !strings.HasPrefix(css, rule) {
		t.Errorf("the stylesheet starts %.120q, want %q", css, rule)
	}
	if again := c.req(http.MethodGet, "/stats/2026/wrapped.css?v=gone", nil).Body.String(); again != css {
		t.Error("a stylesheet no longer kept isn't made again for the same screen")
	}
	img, err := jpeg.DecodeConfig(bytes.NewReader(c.req(http.MethodGet, "/stats/2026/wrapped/year.jpg", nil).Body.Bytes()))
	if err != nil || img.Width != 1080 || img.Height != 1920 {
		t.Errorf("the picture on a tall phone: %+v, %v", img, err)
	}
	// a phone no taller than a card, a desktop and cookies that make no
	// sense lay the cards out as the picture
	for _, s := range []string{"375x667x20x0", "1280x800x0x0", "0x844x0x0", "390x844", "390x844x-1x0", "abc"} {
		c.screen = s
		page := c.get("/stats/2026/wrapped")
		contains(t, s, page, `<div class="wrapped" data-story`, `viewBox="0 0 1080 1920"`)
		if css := c.req(http.MethodGet, "/stats/2026/wrapped.css?v=gone", nil).Body.String(); strings.Contains(css, ".wrapped.fill") {
			t.Errorf("%s: the stylesheet fills the screen", s)
		}
	}
}

func TestScreenFrame(t *testing.T) {
	for cookie, want := range map[string]wrapbg.Frame{
		"":                  {},
		"390x844x47x34":     {H: 2337, Top: 285, Foot: 94},
		"1080x2400x0x0":     {H: 2400, Top: 56},
		"4000x8000x400x400": {H: 2160, Top: 123, Foot: 108},
		"4001x8000x0x0":     {},
		"390x8000x0x0":      {H: 22154, Top: 155},
		"390x8001x0x0":      {},
		"390x844x401x0":     {},
		"390x844x0x401":     {},
		"390x844x0x-1":      {},
		"-390x844x0x0":      {},
		"390x0x0x0":         {},
		"0x844x0x0":         {},
		"390x844x0":         {},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: screenCookie, Value: cookie})
		}
		if got := screenFrame(r); got != want {
			t.Errorf("%q: %+v, want %+v", cookie, got, want)
		}
	}
}
