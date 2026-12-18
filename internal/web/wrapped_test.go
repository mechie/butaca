package web

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"html/template"
	"image"
	"image/color"
	"image/jpeg"
	"io"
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
	"github.com/mechie/butaca/internal/store"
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

// stubBackground is a background that draws a card's chart.
type stubBackground struct{}

func (stubBackground) SVG() template.HTML { return `<svg class="stub-bg"></svg>` }
func (stubBackground) Image(w, h int) image.Image {
	return image.NewUniform(color.RGBA{0x10, 0x80, 0x40, 0xff})
}
func (stubBackground) ShowsChart() bool { return true }

// A card's background goes behind it on the page and under its picture,
// and takes the place of the chart it draws. Not parallel: it swaps the
// package's hook for the length of the test.
func TestWrappedBackground(t *testing.T) { //nolint:paralleltest // swaps wrappedBackground
	c := wrappedClient(t)
	plain := c.req(http.MethodGet, "/stats/2026/wrapped/months.jpg", nil).Body.Bytes()
	wrappedBackground = func(_ wrappedFacts, card wrappedCard) cardBackground {
		if strings.Contains("mix months streak scores", card.Key) {
			return stubBackground{}
		}
		return nil
	}
	t.Cleanup(func() { wrappedBackground = func(wrappedFacts, wrappedCard) cardBackground { return nil } })
	page := c.get("/stats/2026/wrapped")
	months := page[strings.Index(page, `id="months"`):]
	months = months[:strings.Index(months, "</section>")]
	contains(t, "background", months, `<div class="story-bg" aria-hidden="true"><svg class="stub-bg"></svg></div>`)
	lacks(t, "chart", months, `class="columns months"`)
	contains(t, "other cards' charts", page, `class="covers story-covers`)
	// Hidden under the background, each chart is read out in words.
	for key, want := range map[string]string{"mix": `<ul class="sr"><li>`, "months": `<ul class="sr"><li>January: `,
		"scores": `<ul class="sr"><li>1: `, "streak": `<p class="sr">`} {
		card := page[strings.Index(page, `id="`+key+`"`):]
		card = card[:strings.Index(card, "</section>")]
		contains(t, key+" in words", card, want)
		lacks(t, key+" chart", card, `<svg class="columns`)
	}
	img, err := jpeg.Decode(bytes.NewReader(c.req(http.MethodGet, "/stats/2026/wrapped/months.jpg", nil).Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if r, g, b, _ := img.At(5, 5).RGBA(); r>>8 > 0x20 || g>>8 < 0x70 || b>>8 < 0x30 {
		t.Errorf("corner %d %d %d, want the background's green", r>>8, g>>8, b>>8)
	}
	if before, err := jpeg.Decode(bytes.NewReader(plain)); err != nil || before.At(5, 5) == img.At(5, 5) {
		t.Errorf("the plain card's corner is the background's too (%v)", err)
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
