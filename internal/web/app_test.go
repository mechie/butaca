package web

import (
	"database/sql"
	"html/template"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/i18n/i18ntest"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// client drives the app as one signed-in browser.
type client struct {
	t      *testing.T
	h      http.Handler
	login  string
	lang   string
	tz     string     // the tz cookie app.js would set
	screen string     // and the screen cookie
	ids    *pid.Codec // the app's, for IDs a test knows by number
	mode   string     // the Sec-Fetch-Mode it sends: "cors" as app.js fetching
}

const robin = "robin@example.com"

// testNow is where the app's clock stands in tests.
func testNow() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) }

// newApp serves the app on d to alex and robin at testNow, as alex; opts
// change the rest of its Config.
func newApp(t *testing.T, d *sql.DB, opts ...func(*Config)) *client {
	t.Helper()
	cfg := Config{DB: d, Changes: dbtest.Changes(t, d), IDs: testIDs(t, d), AllowedLogins: []string{alex, robin}, Version: "test", Now: testNow,
		Log: slog.New(slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	for _, o := range opts {
		o(&cfg)
	}
	return &client{t: t, h: New(cfg), login: alex, ids: cfg.IDs}
}

func newClient(t *testing.T) *client {
	return newApp(t, dbtest.Migrated(t))
}

func withSources(sources ...provider.Source) func(*Config) {
	return func(c *Config) { c.Sources = sources }
}

// at sets the app's clock to now.
func at(now time.Time) func(*Config) {
	return func(c *Config) { c.Now = func() time.Time { return now } }
}

func withCovers(dir string) func(*Config) {
	return func(c *Config) { c.Covers = covers.New(dir, "", slog.New(slog.DiscardHandler)) }
}

const idRE = `[a-z2-7]{13}`

func (c *client) id(n int64) string { return c.ids.Encode(n) }

func (c *client) as(login string) *client {
	cp := *c
	cp.login = login
	return &cp
}

func (c *client) req(method, path string, form url.Values) *httptest.ResponseRecorder {
	c.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, "https://butaca.example.ts.net"+path, body)
	r.Header.Set(loginHeader, c.login)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if c.lang != "" {
		r.Header.Set("Accept-Language", c.lang)
	}
	if c.mode != "" {
		r.Header.Set("Sec-Fetch-Mode", c.mode)
	}
	if c.tz != "" {
		r.AddCookie(&http.Cookie{Name: tzCookie, Value: url.QueryEscape(c.tz)})
	}
	if c.screen != "" {
		r.AddCookie(&http.Cookie{Name: screenCookie, Value: c.screen})
	}
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

func (c *client) get(path string) string {
	c.t.Helper()
	w := c.req(http.MethodGet, path, nil)
	if w.Code != http.StatusOK {
		c.t.Fatalf("GET %s: %d\n%s", path, w.Code, w.Body.String())
	}
	b := w.Body.String()
	checkMessages(c.t, path, b)
	checkNesting(c.t, path, w)
	if c.lang == "" {
		c.checkCatalan(path)
	}
	return b
}

// checkCatalan fetches the page again in Catalan and checks it has no
// missing messages and no English text from the catalog.
func (c *client) checkCatalan(path string) {
	c.t.Helper()
	ca := *c
	ca.lang = "ca"
	w := ca.req(http.MethodGet, path, nil)
	if w.Code != http.StatusOK {
		c.t.Fatalf("GET %s in Catalan: %d", path, w.Code)
	}
	b := w.Body.String()
	checkMessages(c.t, path+" (ca)", b)
	if !strings.Contains(b, `lang="ca"`) {
		return // not a page (JSON, JavaScript)
	}
	for _, m := range englishOnly() {
		if strings.Contains(b, m) {
			c.t.Errorf("%s (ca): English text %q", path, m)
		}
	}
}

// englishOnly is the English catalog text that can't be mistaken for
// test data and that Catalan translates differently, HTML-escaped.
var englishOnly = sync.OnceValue(func() []string {
	en, ca := i18n.For("en"), i18n.For("ca")
	ids, err := i18ntest.IDs()
	if err != nil {
		panic(err)
	}
	var out []string
	for _, id := range ids {
		m := en.T(id)
		if strings.Contains(m, "%") || len(m) < 12 || !strings.Contains(m, " ") || m == ca.T(id) {
			continue
		}
		out = append(out, template.HTMLEscapeString(m))
	}
	return out
})

var missingMessage = regexp.MustCompile(`\[[a-z_]+\.[a-z0-9_.%]*\]`)

func checkMessages(t *testing.T, path, body string) {
	t.Helper()
	if !utf8.ValidString(body) {
		return // a picture or a zip, whose bytes can look like one
	}
	if m := missingMessage.FindString(body); m != "" {
		t.Errorf("%s: missing message %s", path, m)
	}
}

// checkNesting fails on a block, such as a form or a <details>, inside
// an element that only takes text and what goes along a line of it.
// Browsers cope, but it isn't HTML.
func checkNesting(t *testing.T, path string, w *httptest.ResponseRecorder) {
	t.Helper()
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		return // a script's text or a picture's bytes can look like tags
	}
	if l := misnested(w.Body.String()); len(l) > 0 {
		t.Errorf("%s: not valid HTML: %v", path, l)
	}
}

var (
	tagRE = regexp.MustCompile(`<(/?)([a-z][a-z0-9]*)[^>]*>`)
	// What holds text that can look like tags.
	rawText = regexp.MustCompile(`(?s)<!--.*?-->|<script\b.*?</script>|<style\b.*?</style>|<textarea\b.*?</textarea>|<title\b.*?</title>`)
	heading = regexp.MustCompile(`^h[1-6]$`)
	// What takes no blocks, and the blocks.
	inlineOnly = regexp.MustCompile(`^(span|p|h[1-6]|button|label|summary|legend|strong|em|small|b|i|abbr|time)$`)
	blocks     = regexp.MustCompile(`^(address|article|aside|blockquote|details|dialog|div|dl|fieldset|figure|footer|form|h[1-6]|header|hgroup|hr|main|menu|nav|ol|p|pre|search|section|table|ul)$`)
)

// misnested returns each kind of block found inside an element that takes
// none, as "form in span". A <summary> and a <legend> may hold a heading.
func misnested(body string) []string {
	var open, out []string // open: what is, that takes no blocks
	for _, m := range tagRE.FindAllStringSubmatch(rawText.ReplaceAllString(body, ""), -1) {
		tag := m[2]
		if m[1] != "" {
			if n := len(open); n > 0 && open[n-1] == tag {
				open = open[:n-1]
			}
			continue
		}
		if len(open) > 0 && blocks.MatchString(tag) {
			in := open[len(open)-1]
			titled := heading.MatchString(tag) && (in == "summary" || in == "legend")
			if s := tag + " in " + in; !titled && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		if inlineOnly.MatchString(tag) {
			open = append(open, tag)
		}
	}
	return out
}

func TestMisnested(t *testing.T) {
	for body, want := range map[string][]string{
		`<div><span><b>1</b></span><form><p>a</p></form></div>`:                                                                            nil,
		`<span>a <form></form></span><p>b</p>`:                                                                                             {"form in span"},
		`<p>a</p><span class="x"><a><details></details><form></form></a></span><hr>`:                                                       {"details in span", "form in span"},
		`<button><i></i><div></div></button>`:                                                                                              {"div in button"},
		`<span><h2>a</h2></span><summary><b><h3>c</h3></b></summary>`:                                                                      {"h2 in span", "h3 in b"},
		`<summary><h2>a</h2></summary><legend><h3>b</h3></legend>`:                                                                         nil,
		"<script>const a = `<span>`;\n</script><!-- <b> --><textarea><i></textarea><style>/* <p> */</style><title><em></title><pre></pre>": nil,
	} {
		if got := misnested(body); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", body, got, want)
		}
	}
}

// post submits a form and returns where it redirected to.
func (c *client) post(path string, form url.Values) string {
	c.t.Helper()
	w := c.req(http.MethodPost, path, form)
	if w.Code != http.StatusSeeOther {
		c.t.Fatalf("POST %s: %d\n%s", path, w.Code, w.Body.String())
	}
	return w.Header().Get("Location")
}

func form(kv ...string) url.Values {
	v := url.Values{}
	for i := 0; i < len(kv); i += 2 {
		v.Add(kv[i], kv[i+1])
	}
	return v
}

func contains(t *testing.T, what, body string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("%s lacks %q", what, w)
		}
	}
}

func lacks(t *testing.T, what, body string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if strings.Contains(body, w) {
			t.Errorf("%s contains %q", what, w)
		}
	}
}

func TestCoreLoop(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	contains(t, "empty home", c.get("/"), "Nothing in progress.")

	// Add a book and start it: the log sheet defaults to this month.
	loc := c.post("/add", form("type", "book", "title", "The Long Orbit", "then", "start"))
	if !strings.HasSuffix(loc, "/start") {
		t.Fatalf("after add: %s", loc)
	}
	entry := strings.TrimSuffix(loc, "/start")
	sheet := c.get(loc)
	contains(t, "log sheet", sheet, `name="started_y" value="2026"`, `<option value="10" selected>Oct</option>`, "Format", `value="print"`)
	lacks(t, "book log sheet", sheet, `name="platform"`)

	c.post(entry+"/log", form("status", "in_progress", "started_y", "2026", "started_m", "10",
		"companions", "Sam, Jordan", "recommender", "Riley", "format", "audio"))
	home := c.get("/")
	contains(t, "home", home, "The Long Orbit", "In progress", "/finish")

	// Done + score from home: two taps.
	passURL := regexp.MustCompile(`/passes/(` + idRE + `)/finish`).FindString(home)
	finish := c.get(passURL)
	contains(t, "finish page", finish, "How was it?", `name="score" value="9"`, `name="notes"`)
	if loc := c.post(passURL, form("score", "9", "notes", "Loved the ending")); loc != "/" {
		t.Errorf("after finish: %s", loc)
	}
	home = c.get("/")
	contains(t, "home after finishing", home, "Recently finished", "The Long Orbit, Score 9")
	lacks(t, "home after finishing", home, "/finish")

	item := c.get(entry)
	contains(t, "item page", item, "The Long Orbit", "Done", ">9<", "Sam", "Jordan", "Riley", "Audio", "Read Oct 2026", "Loved the ending")

	// The second user sees none of it.
	robin := c.as("robin@example.com")
	if w := robin.req(http.MethodGet, entry, nil); w.Code != http.StatusNotFound {
		t.Errorf("other user's entry: %d", w.Code)
	}
	lacks(t, "other user's library", robin.get("/library"), "The Long Orbit")
	if w := robin.req(http.MethodPost, entry+"/delete", form()); w.Code != http.StatusNotFound {
		t.Errorf("other user deleted entry: %d", w.Code)
	}

	// Library, year view and people.
	contains(t, "library", c.get("/library?type=book&finished_from=2026"), "The Long Orbit", "1 title")
	lacks(t, "library filtered", c.get("/library?type=game"), "The Long Orbit")
	contains(t, "year", c.get("/library?year_from=2026&year_to=2026&sort=type"), "The Long Orbit", "Books")
	people := c.get("/people")
	contains(t, "people", people, "Sam", "Jordan", "Riley")
	samURL := regexp.MustCompile(`/people/`+idRE).FindAllString(people, -1)
	if len(samURL) != 3 {
		t.Fatalf("people links %v", samURL)
	}
	contains(t, "history", c.get(entry+"/history"), "Added to your library", "Started it", "Changed a pass", "Status: In progress → Done", "Score: 9")
}

func TestEditType(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	entry := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	contains(t, "custom work's edit form", c.get(entry+"/edit"), `name="type" value="show"`)

	c.post(entry+"/edit", form("title", "Northbound", "type", "show"))
	contains(t, "after the change", c.get(entry), "Show")

	c.post(entry+"/log", form("status", "done", "finished_y", "2024", "progress", "E3"))
	w := c.req(http.MethodPost, entry+"/edit", form("title", "Northbound", "type", "movie"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("a type that hides the pass's progress: %d", w.Code)
	}
	contains(t, "refused, with the pick kept", w.Body.String(), `value="movie" checked`, "doesn&#39;t keep")
	contains(t, "unchanged", c.get(entry), "Show")
}

func TestEditAndTrash(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	entry := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	c.post(entry+"/log", form("status", "done", "finished_y", "2024", "score", "6"))

	// Each pass has its own edit link; deleting is in the item's menu.
	item := c.get(entry)
	contains(t, "item page", item, "/passes/"+c.id(1)+"/edit", entry+"/delete")

	// Edit the pass; a finish before the start is refused with a message.
	w := c.req(http.MethodPost, "/passes/"+c.id(1)+"/edit", form("status", "done", "started_y", "2025", "finished_y", "2024"))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "finish before it started") {
		t.Errorf("bad dates: %d", w.Code)
	}
	w = c.req(http.MethodPost, "/passes/"+c.id(1)+"/edit", form("status", "done", "finished_y", "2024", "finished_m", "2", "finished_d", "30"))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "doesn&#39;t exist") {
		t.Errorf("bad date: %d", w.Code)
	}
	c.post("/passes/"+c.id(1)+"/edit", form("status", "done", "finished_y", "2024", "finished_m", "6", "score", "7"))
	contains(t, "after edit", c.get(entry), ">7<", "Jun 2024")

	// Deleting asks first, then goes to the Trash.
	contains(t, "confirm", c.get(entry+"/delete"), "Are you sure?", "Northbound")
	c.post(entry+"/delete", form())
	if w := c.req(http.MethodGet, entry, nil); w.Code != http.StatusNotFound {
		t.Errorf("trashed entry: %d", w.Code)
	}
	trash := c.get("/trash")
	contains(t, "trash", trash, "Northbound", "Title")
	id := strings.TrimPrefix(entry, "/entries/")
	c.post("/trash/restore", form("kind", "entry", "id", id))
	contains(t, "restored", c.get(entry), "Northbound", ">7<")

	// A trashed pass shows its dates as other pages do, one day once.
	c.post("/passes/"+c.id(1)+"/edit", form("status", "done", "started_y", "2024", "started_m", "6", "started_d", "27", "finished_y", "2024", "finished_m", "6", "finished_d", "27"))
	c.post("/passes/"+c.id(1)+"/delete", form("back", entry))
	trash = c.get("/trash")
	contains(t, "trashed pass", trash, "Pass · 27 Jun 2024<")
	lacks(t, "trashed pass", trash, "2024-06-27")
}

func TestSimilarInLibrary(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	tide := c.post("/add", form("type", "game", "title", "Tidebreaker", "then", "backlog"))
	// Adding it by hand shows what's like it, and doesn't stand in the way.
	contains(t, "add page", c.get("/add?type=game&q=tidebreaker"), `data-hook="similar"`, `href="`+tide+`">Tidebreaker</a>`)
	contains(t, "as it's typed", c.get("/add/local?type=game&q=tide"), "In your library", `href="`+tide+`">Tidebreaker</a>`)
	lacks(t, "another type", c.get("/add/local?type=book&q=tide"), "Tidebreaker")
	c.post("/add", form("type", "game", "title", "tidebreaker", "then", "backlog"))
	contains(t, "backlog", c.get("/backlog?type=game"), "Tidebreaker", "tidebreaker")
}

func TestBacklogPage(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	a := c.post("/add", form("type", "game", "title", "Quiet Valley", "then", "backlog"))
	c.post("/add", form("type", "game", "title", "Starfall Tactics", "then", "backlog"))
	b := c.post("/add", form("type", "game", "title", "Hollow Lanterns", "then", "backlog"))
	order := func() []string {
		page := c.get("/backlog?type=game")
		return regexp.MustCompile(`(Quiet Valley|Starfall Tactics|Hollow Lanterns)</a>`).FindAllString(page, -1)
	}
	if loc := c.post(b+"/move", form("move", "top", "back", "/backlog?type=game")); loc != "/backlog?type=game" {
		t.Errorf("back to %s", loc)
	}
	c.post(a+"/move", form("move", "down"))
	got := strings.Join(order(), ",")
	if got != "Hollow Lanterns</a>,Starfall Tactics</a>,Quiet Valley</a>" {
		t.Errorf("order %s", got)
	}
	contains(t, "home up next", c.get("/"), "Up next", "Hollow Lanterns")
	// An off-site back is ignored.
	for _, back := range []string{"//evil.example", `/\evil.example`, "/\t/evil.example", "https://evil.example/"} {
		if loc := c.post(a+"/move", form("move", "up", "back", back)); loc != "/backlog" {
			t.Errorf("back %q: redirected to %q", back, loc)
		}
	}
	// A drag and drop from app.js: above another row.
	w := c.req(http.MethodPost, a+"/move", form("before", strings.TrimPrefix(b, "/entries/")))
	if w.Code != http.StatusSeeOther {
		t.Errorf("drop: %d", w.Code)
	}
	got = strings.Join(order(), ",")
	if got != "Quiet Valley</a>,Hollow Lanterns</a>,Starfall Tactics</a>" {
		t.Errorf("after drop %s", got)
	}
	// A before that isn't an entry is a 404, not a move to the bottom.
	if w := c.req(http.MethodPost, a+"/move", form("before", "nonsense")); w.Code != http.StatusNotFound {
		t.Errorf("drop above nonsense: %d", w.Code)
	}
	if again := strings.Join(order(), ","); again != got {
		t.Errorf("drop above nonsense moved: %s", again)
	}
	contains(t, "drag markup", c.get("/backlog?type=game"), "data-reorder", `data-id="`)

	// The type strip: only types with something waiting, with counts,
	// plus the one being shown even when it's empty.
	book := c.post("/add", form("type", "book", "title", "Paper Harbor", "then", "backlog"))
	all := c.get("/backlog")
	contains(t, "type strip", all, `aria-current="page" href="/backlog">All <span class="n">4</span>`,
		`href="/backlog?type=book">Books <span class="n">1</span>`, `href="/backlog?type=game">Games <span class="n">3</span>`)
	lacks(t, "type strip", all, `href="/backlog?type=movie"`)
	contains(t, "empty type", c.get("/backlog?type=movie"), `aria-current="page" href="/backlog?type=movie">Movies <span class="n">0</span>`)

	// All types reorder too: up and down step over every row.
	contains(t, "reorder all types", all, "data-reorder", book+`/move"`)
	if loc := c.post(book+"/move", form("move", "up", "back", "/")); loc != "/" {
		t.Errorf("back to %s", loc)
	}
	everything := regexp.MustCompile(`(Quiet Valley|Starfall Tactics|Hollow Lanterns|Paper Harbor)</a>`).FindAllString(c.get("/backlog"), -1)
	if got := strings.Join(everything, ","); got != "Quiet Valley</a>,Hollow Lanterns</a>,Paper Harbor</a>,Starfall Tactics</a>" {
		t.Errorf("book up in all types: %s", got)
	}
}

func TestShowSeasons(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	entry := c.post("/add", form("type", "show", "title", "Paper Moons", "seasons", "2", "then", "none"))
	item := c.get(entry)
	contains(t, "show", item, "Paper Moons S1", "Paper Moons S2", "Not started")
	sheet := c.get(entry + "/log?status=done")
	contains(t, "season picker", sheet, "Paper Moons S1</option>")
	s1 := regexp.MustCompile(`<option value="(` + idRE + `)" selected>Paper Moons S1`).FindStringSubmatch(sheet)
	if s1 == nil {
		t.Fatal("first unwatched season not preselected")
	}
	c.post(entry+"/log", form("season", s1[1], "status", "done", "finished_y", "2024"))
	contains(t, "after S1", c.get("/library?open_seasons=1"), "0 titles")
	c.post(entry+"/seasons", form())
	contains(t, "added season", c.get(entry), "Paper Moons S3", "1 of 3 done")
	contains(t, "whole show", c.get(entry+"/log?status=done"), `<option value="">Whole show</option>`)

	// A show of one season logs that season, even after a whole-show pass.
	single := c.post("/add", form("type", "show", "title", "Glass Orchard", "seasons", "1", "then", "none"))
	c.post(single+"/log", form("status", "done", "finished_y", "2023"))
	sheet = c.get(single + "/log?status=done")
	if !regexp.MustCompile(`<option value="` + idRE + `" selected>Glass Orchard S1`).MatchString(sheet) {
		t.Error("one season not preselected")
	}
	lacks(t, "one season", sheet, "Whole show")
}

// Deleting an entry's activity or recommendation without a back link
// goes back to the entry, as deleting a play does.
func TestChildDeleteGoesToEntry(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	c.post(e+"/activity", form("date_y", "2024", "note", "Again"))
	c.post(e+"/recommendations", form("free_text", "a podcast episode"))
	page := c.get(e)
	for _, kind := range []string{"activity", "recommendations"} {
		del := regexp.MustCompile(`/` + kind + `/` + idRE + `/delete`).FindString(page)
		if del == "" {
			t.Fatalf("no %s to delete", kind)
		}
		if to := c.post(del, form()); to != e {
			t.Errorf("deleting %s went to %q", kind, to)
		}
	}
}

func TestPeoplePages(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	c.post(e+"/log", form("status", "done", "finished_y", "2024", "score", "8", "companions", "Sam"))
	c.post(e+"/recommendations", form("people", "Sam"))
	c.post(e+"/recommendations", form("free_text", "a podcast episode"))
	// The same again adds nothing, and says so; the log sheet lists them.
	w := c.req(http.MethodPost, e+"/recommendations", form("people", "sam", "free_text", "A podcast episode"))
	if v := toastValues(t, w); v.Get("m") != "toast.recommended_already" || v.Get("t") != "Sam and a podcast episode" {
		t.Errorf("recommending again: toast %v", v)
	}
	contains(t, "log sheet", c.get(e+"/log"), "(already: Sam and a podcast episode)")
	p := c.post("/people", form("name", "Samm"))
	c.post(p+"/edit", form("name", "Samm", "aliases", "S, crew"))
	people := c.get("/people")
	samLink := regexp.MustCompile(`/people/(` + idRE + `)">Sam<`).FindStringSubmatch(people)
	if samLink == nil {
		t.Fatal("no Sam")
	}
	sam := "/people/" + samLink[1]
	page := c.get(sam)
	contains(t, "person", page, "Northbound", "Average score 8 over 1 scored")
	// Merge the typo into Sam: the edit page's form asks first, saying
	// what moves, then the toast says what did.
	from := strings.TrimPrefix(p, "/people/")
	editing := c.get(sam + "?edit=1")
	contains(t, "edit page", editing, `<form method="get" action="`+sam+`/merge"`,
		`<a class="back" href="`+sam+`">`, `<h1>Edit</h1>`, `href="`+sam+`" data-leave>Cancel</a>`)
	lacks(t, "edit page", editing, "note-card", "Recommended")
	e2 := c.post("/add", form("type", "movie", "title", "Southbound", "then", "none"))
	c.post(e2+"/log", form("status", "done", "finished_y", "2024", "companions", "Samm"))
	c.post(p+"/edit", form("name", "Samm", "aliases", "S, crew", "notes", "From the *ferry*."))
	contains(t, "merge confirm", c.get(sam+"/merge?from="+from), "Merge Samm into Sam?", "1 pass together moves over",
		"2 aliases move over", "&#34;Samm&#34; becomes an alias", "Their notes go after Sam&#39;s:", "<em>ferry</em>",
		`name="from" value="`+from+`"`, `href="`+sam+`" data-leave`)
	w = c.req(http.MethodPost, sam+"/merge", form("from", from))
	if v := toastValues(t, w); v.Get("m") != "toast.merged_person" || v.Get("t") != "Samm" || v.Get("s") != "1 pass" {
		t.Errorf("merge toast %v", v)
	}
	contains(t, "after merge", c.get(sam), "Samm", "crew", "Southbound", "<em>ferry</em>")
	lacks(t, "people after merge", c.get("/people"), ">Samm<")
	contains(t, "item recommendations", c.get(e), "a podcast episode")
}

// Hours that aren't a number of hours are the field's error, on the log
// sheet and on the done sheet, which comes back with what was typed.
func TestBadHours(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "game", "title", "Dune Drift", "then", "done")), "/finish")
	for _, h := range []string{"lots", "nan", "inf", "-1", "1e7"} {
		w := c.req(http.MethodPost, e+"/log", form("status", "done", "hours", h))
		if w.Code != http.StatusUnprocessableEntity {
			t.Errorf("log %q hours: %d", h, w.Code)
		}
		contains(t, "log sheet", w.Body.String(), "Hours must be a number.")
	}
	c.post(e+"/log", form("status", "in_progress", "hours", "3"))
	finish := regexp.MustCompile(`/passes/(` + idRE + `)/finish`).FindString(c.get("/"))
	contains(t, "done sheet", c.get(finish), `name="hours" inputmode="decimal" pattern=`, `value="3"`)
	for _, f := range []url.Values{
		form("hours", "nan", "score", "8"),
		form("finished", "2026-02-30", "score", "8"),
		form("score", "11"),
	} {
		w := c.req(http.MethodPost, finish, f)
		if w.Code != http.StatusUnprocessableEntity {
			t.Errorf("finish %v: %d", f, w.Code)
		}
		contains(t, "done sheet again", w.Body.String(), `role="alert"`, `action="`+finish+`"`)
	}
	w := c.req(http.MethodPost, finish, form("hours", "nan", "notes", "Kept"))
	contains(t, "what was typed", w.Body.String(), `value="nan"`, ">Kept</textarea>", `class="field-chip invalid"`)
	if loc := c.post(finish, form("hours", "4,5", "score", "8")); loc != "/" {
		t.Errorf("after finish: %s", loc)
	}
	contains(t, "hours saved", c.get(e), "4h\u00a030min")
}

// The done sheet shows the pass as it is, and saves what it shows as it
// shows it.
func TestDoneSheet(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "game", "title", "Dune Drift", "then", "start")), "/start")
	c.post(e+"/log", form("status", "in_progress", "started_y", "2026", "started_m", "10", "started_d", "20",
		"companions", "Sam", "score", "7", "hours", "3", "completion", "beaten", "platform", "PC"))
	finish := regexp.MustCompile(`/passes/(` + idRE + `)/finish`).FindString(c.get("/"))
	edit := strings.TrimSuffix(finish, "/finish") + "/edit"
	contains(t, "log sheet while it's under way", c.get(e+"/log?status=done"), `<a class="notice" href="`+finish+`?back=`+e+`">`,
		"You&#39;re on this now — finish it")
	contains(t, "done sheet", c.get(finish+"?back=/"), `data-people="with" value="Sam"`, `value="7" aria-pressed="true"`,
		`placeholder="Hours" value="3"`, `name="completion" value="beaten" checked`, `name="completion" value=""`,
		`href="`+edit+`?back=%2F&amp;status=done"`)

	w := c.req(http.MethodPost, finish, form("finished", "2026-10-19", "score", "8"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("finish before the start: %d", w.Code)
	}
	contains(t, "finish before the start", w.Body.String(), "It can&#39;t finish before it started.", `class="field-chip invalid"`)

	// Its toast says who with and the score.
	w = c.req(http.MethodPost, finish, form("finished", "2026-10-24", "with", "Sam, Jordan", "score", "7"))
	if v := toastValues(t, w); v.Get("m") != "toast.done" || v.Get("s") != "with Sam and Jordan · 7" {
		t.Errorf("done toast %v", v)
	}
	// Sam taken off, hours and completion cleared; the score tapped again.
	c.post(finish, form("finished", "2026-10-24", "with", "", "hours", "", "completion", "", "notes", "", "score", "7"))
	item := c.get(e)
	contains(t, "after the done sheet", item, ">7<", "PC", "20 Oct 2026 – 24 Oct 2026")
	lacks(t, "after the done sheet", item, ">Sam<", ">3h<", "Beaten")
}

// Notes show their Markdown, escape everything else, and are capped by
// characters, not bytes.
func TestNotes(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "movie", "title", "Dune Drift", "then", "none")), "/log?status=done")
	c.post(e+"/log", form("status", "done", "notes", "**Loved** it, ||the ending||.\n- see https://example.com/review\n<script>alert(1)</script> [x](javascript:alert(1))"))
	contains(t, "entry page", c.get(e), `<div class="notes"><p><strong>Loved</strong> it, <span class="spoiler" tabindex="0">the ending</span>.</p>`,
		`<li>see <a href="https://example.com/review" target="_blank" rel="noreferrer">`, "&lt;script&gt;alert(1)&lt;/script&gt; [x](javascript:alert(1))")
	w := c.req(http.MethodPost, e+"/log", form("status", "done", "notes", strings.Repeat("a", store.MaxNotes+1)))
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("notes past the cap: %d", w.Code)
	}
	contains(t, "log sheet", w.Body.String(), "Notes can be up to 10,000 characters.")
	if w := c.req(http.MethodPost, e+"/log", form("status", "done", "notes", strings.Repeat("é", store.MaxNotes))); w.Code != http.StatusSeeOther {
		t.Errorf("notes at the cap in two-byte characters: %d", w.Code)
	}
	contains(t, "edit page", c.get(e+"/edit"), `<textarea name="notes" maxlength="10000"`)
}

func TestLocale(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	c.lang = "ca-ES,ca;q=0.9"
	page := c.get("/")
	contains(t, "Catalan home", page, `<html lang="ca"`, "No tens res en curs.", `<span>Pendents</span>`)
	e := strings.TrimSuffix(c.post("/add", form("type", "game", "title", "Dune Drift", "then", "done")), "/finish")
	c.post(e+"/log", form("status", "done", "finished_y", "2026", "finished_m", "10", "finished_d", "12", "hours", "12,5"))
	contains(t, "Catalan item", c.get(e), "Jugat: 12 d&#39;oct. 2026", "13h", "Acabat")
	settings := c.get("/settings")
	contains(t, "Catalan settings", settings, `value="" checked><span>Automàtic</span>`, `value="ca"><span>Català</span>`, `name="theme" value="" checked`)
	lacks(t, "Catalan settings", settings, `<html lang="ca" data-theme`)
	c.post("/settings", form("locale", "en"))
	contains(t, "after choosing English", c.get("/"), `<html lang="en"`)
	contains(t, "English settings", c.get("/settings"), `value="en" checked><span>English</span>`)
	c.post("/settings", form("locale", "en", "theme", "dark"))
	contains(t, "dark theme", c.get("/settings"), `<html lang="en" data-theme="dark"`, `name="theme" value="dark" checked`)
	c.post("/settings", form("locale", "en"))
	contains(t, "a form without a theme keeps it", c.get("/"), `data-theme="dark"`)
	c.post("/settings", form("locale", "en", "theme", "sepia"))
	lacks(t, "unknown theme follows the device", c.get("/"), `data-theme`)
	c.post("/settings", form("locale", ""))
	contains(t, "back to the browser's", c.get("/"), `<html lang="ca"`)
	c.post("/settings", form("locale", "en"))
	c.post("/settings", form("locale", "xx"))
	contains(t, "unknown locale resets", c.get("/"), `<html lang="ca"`)
}

func TestNotFound(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	for _, p := range []string{"/nope", "/entries/" + c.id(999), "/entries/abc", "/passes/" + c.id(1) + "/edit", "/people/" + c.id(5), "/year/12"} {
		if w := c.req(http.MethodGet, p, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
}

// The illustrated empty states: Home with nothing under way (on All
// only), an empty backlog, and a Library search that matches nothing.
func TestEmptyStateArt(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	contains(t, "home", c.get("/"), `<svg class="art"`, "Nothing in progress.")
	lacks(t, "home, one type", c.get("/?type=movie"), `<svg class="art"`)
	contains(t, "backlog", c.get("/backlog"), `<svg class="art"`)
	contains(t, "library search", c.get("/library?q=zzzz"), `<svg class="art"`)
	contains(t, "404", c.req(http.MethodGet, "/nope", nil).Body.String(), `<svg class="art"`, "Error 404", `<a class="button primary" href="/">Home</a>`)
}

func TestPWA(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	contains(t, "manifest", c.get("/manifest.webmanifest"), `"display":"standalone"`, "icon-512.png",
		`"purpose":"monochrome"`, `"src":"/static/icon-mono-512.png"`)
	// The manifest takes the page's background, as the layout's theme-color does.
	for _, tt := range []struct{ theme, colour string }{{"", "#f6f1e9"}, {"light", "#f6f1e9"}, {"dark", "#33302c"}} {
		c.post("/settings", url.Values{"theme": {tt.theme}})
		contains(t, "manifest, theme "+tt.theme, c.get("/manifest.webmanifest"), `"theme_color":"`+tt.colour+`"`)
		contains(t, "page, theme "+tt.theme, c.get("/"), `<meta name="theme-color" content="`+tt.colour+`"`)
	}
	contains(t, "service worker", c.get("/sw.js"), `const CACHE = "butaca-`+assetVersion+`-test"`, `"/static/favicon.svg"`)
	contains(t, "offline page", c.get("/offline"), "Offline", `class="art"`, `<a class="button primary" href="" data-retry>Try again</a>`)
	contains(t, "icon links", c.get("/"), `<link rel="icon" href="/static/favicon.svg" type="image/svg+xml">`, `<link rel="apple-touch-icon" href="/static/apple-touch-icon.png">`)
	for _, icon := range []string{"/static/icon-192.png", "/static/icon-512.png", "/static/icon-maskable-512.png", "/static/icon-mono-512.png",
		"/static/apple-touch-icon.png", "/static/favicon.svg", "/static/app.js"} {
		if w := c.req(http.MethodGet, icon, nil); w.Code != http.StatusOK {
			t.Errorf("%s: %d", icon, w.Code)
		}
	}
	// A missing one may come with an update: its 404 isn't kept.
	if w := c.req(http.MethodGet, "/static/none.png", nil); w.Code != http.StatusNotFound || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("a missing file: %d, %v", w.Code, w.Header())
	}
}

// Every message ID a template names exists in the English catalog, as do
// the IDs built from stored values.
func TestTemplateMessages(t *testing.T) {
	t.Parallel()
	p := i18n.For(i18n.Default)
	re := regexp.MustCompile(`\b(t|tn) "([a-z_.0-9]+)"`)
	files, _ := fs.Glob(templateFS, "templates/*.html")
	for _, f := range files {
		b, _ := fs.ReadFile(templateFS, f)
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			id := m[2]
			if m[1] == "tn" {
				id += ".other"
			}
			if !p.Has(id) {
				t.Errorf("%s: no message %s", f, id)
			}
		}
	}
	var dynamic []string
	for _, v := range store.WorkTypes {
		dynamic = append(dynamic, "type."+v)
	}
	for _, v := range store.Statuses {
		dynamic = append(dynamic, "status."+v)
	}
	for _, v := range store.Completions {
		dynamic = append(dynamic, "completion."+v)
	}
	for _, v := range store.Sorts {
		dynamic = append(dynamic, "sort."+v)
	}
	for _, v := range i18n.Locales() {
		dynamic = append(dynamic, "locale."+v)
	}
	for _, v := range store.Outcomes {
		dynamic = append(dynamic, "outcome."+v)
	}
	for _, v := range []string{"entry", "pass", "activity", "recommendation", "play", "person", "tag"} {
		dynamic = append(dynamic, "trash.kind."+v)
	}
	for _, v := range animeFormats {
		dynamic = append(dynamic, "anime.format."+v)
	}
	for _, id := range dynamic {
		if !p.Has(id) {
			t.Errorf("no message %s", id)
		}
	}
}

// Provider names that read differently per language are shown in the
// viewer's.
func TestProviderNamesTranslated(t *testing.T) {
	t.Parallel()
	ca := funcsFor(i18n.For("ca"), nil, nil, nil)
	format := ca["animeFormat"].(func(string) string)
	season := ca["seasonTitle"].(func(string) string)
	for in, want := range map[string]string{"TV": "Sèrie de TV", "MOVIE": "Pel·lícula", "OVA": "OVA", "NEW_KIND": "NEW KIND"} {
		if got := format(in); got != want {
			t.Errorf("format %s: %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"Season 4": "Temporada 4", "Season 4: Kaze": "Season 4: Kaze", "The Holiday Season": "The Holiday Season"} {
		if got := season(in); got != want {
			t.Errorf("season %q: %q, want %q", in, got, want)
		}
	}
}

// "Today" is the user's date where their phone is, not the server's.
func TestTimeZone(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	// Noon UTC on New Year's Eve: already 2027 in Kiribati (UTC+14).
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	h := New(Config{DB: d, IDs: testIDs(t, d), AllowedLogins: []string{alex}, Log: slog.New(slog.DiscardHandler), Version: "test",
		Now: func() time.Time { return now }})
	c := &client{t: t, h: h, login: alex, ids: testIDs(t, d)}

	entry := strings.TrimSuffix(c.post("/add", form("type", "book", "title", "The Long Orbit", "then", "start")), "/start")
	server := c.get(entry + "/start")
	contains(t, "server zone", server, `name="started_y" value="2026"`, `<option value="12" selected>`, `data-tz="UTC"`)

	c.tz = "Pacific/Kiritimati"
	phone := c.get(entry + "/start")
	contains(t, "phone zone", phone, `name="started_y" value="2027"`, `<option value="1" selected>`, `data-tz="Pacific/Kiritimati"`)
	c.post(entry+"/log", form("status", "in_progress", "started_y", "2026", "started_m", "12"))
	pass := regexp.MustCompile(`/passes/` + idRE + `/finish`).FindString(c.get("/"))
	c.post(pass, form("score", "8"))
	contains(t, "finished in the phone's month", c.get(entry), "Dec 2026 – Jan 2027")
	if loc := c.req(http.MethodGet, "/stats", nil); !strings.Contains(loc.Body.String(), `<a href="/stats/2027" aria-current="page">`) {
		t.Error("year view defaults to the server's year")
	}

	// Samoa is still on the 31st when UTC is on the 1st.
	now = time.Date(2027, 1, 1, 5, 0, 0, 0, time.UTC)
	c.tz = "Pacific/Pago_Pago"
	contains(t, "behind UTC", c.get(entry+"/log?status=done"), `name="finished_y" value="2026"`, `<option value="12" selected>`)

	// Nonsense falls back to the server's zone.
	for _, bad := range []string{"Not/AZone", "../../etc/passwd", "/etc/localtime", strings.Repeat("A", 80)} {
		c.tz = bad
		contains(t, "bad zone "+bad, c.get(entry+"/log?status=done"), `name="finished_y" value="2027"`, `data-tz="UTC"`)
	}
	// POST responses don't carry data-tz, so app.js never reloads them.
	c.tz = ""
	w := c.req(http.MethodPost, entry+"/log", form("status", "nope"))
	if strings.Contains(w.Body.String(), "data-tz") {
		t.Error("POST response has data-tz")
	}
}

func TestBoardGamePlays(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := c.post("/add", form("type", "board_game", "title", "Harbor Lights", "then", "none"))
	item := c.get(e)
	contains(t, "board game page", item, "Log a play", `name="date" value="2026-10-24"`)
	lacks(t, "board game page", item, "Log as finished", `name="player"`)
	c.post(e+"/plays", form("date", "2026-10-01", "outcome", "competitive", "played", "1", "won", "1", "my_score", "82", "players", "Sam"))
	c.post(e+"/plays", form("date", "2026-10-02", "outcome", "competitive", "played", "1", "players", "Sam, Jordan", "others_won", "1"))
	c.post(e+"/score", form("score", "7"))
	item = c.get(e)
	contains(t, "plays", item, "1 Oct 2026", "Competitive", "Won", "Me", `<span class="muted">82</span>`, `Jordan</span><svg class="icon icon-trophy"`, ">7<")
	// Who it was played with become rows, most played first; the latest
	// play's players start included. A row's Won marks that player alone.
	contains(t, "player rows", item, `name="player" value="Sam" checked`, `name="player" value="Jordan" checked`, `name="winner" value="Sam"`)
	if strings.Index(item, `name="player" value="Sam"`) > strings.Index(item, `name="player" value="Jordan"`) {
		t.Error("Jordan's row comes before Sam's, who played more")
	}
	c.post(e+"/plays", form("date", "2026-10-20", "outcome", "competitive", "played", "1", "player", "Sam", "winner", "Sam", "players", "Robin"))
	item = c.get(e)
	contains(t, "rows' play", item, `Sam</span><svg class="icon icon-trophy"`, `name="player" value="Robin" checked`, `name="player" value="Jordan">`)
	lacks(t, "rows' play", item, `Robin</span><svg class="icon icon-trophy"`)
	if w := c.req(http.MethodPost, e+"/plays", form("date", "2026-13-01", "outcome", "competitive")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad date: %d", w.Code)
	}
	contains(t, "year", c.get("/stats/2026"), "Harbor Lights", "3 plays", "won 33%")
	if w := c.req(http.MethodPost, e+"/plays", form("outcome", "draw")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad outcome: %d", w.Code)
	}
	if w := c.req(http.MethodPost, e+"/plays", form("outcome", "competitive", "my_score", "lots")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("points that aren't a number: %d", w.Code)
	}
	movie := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	if w := c.req(http.MethodPost, movie+"/plays", form("outcome", "competitive")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("play of a movie: %d", w.Code)
	}
	// Deleting a play asks first and goes to the Trash.
	edit := regexp.MustCompile(`/plays/` + idRE + `/edit`).FindString(c.get(e))
	del := regexp.MustCompile(`/plays/` + idRE + `/delete`).FindString(c.get(edit))
	contains(t, "confirm", c.get(del), "Delete this play?")
	c.post(del, form("back", e))
	contains(t, "trash", c.get("/trash"), "Harbor Lights", "Play")
	contains(t, "year after delete", c.get("/stats/2026"), "2 plays<")
}

// Starting asks only what's known at the start. A date's Today switch
// fills its picker, and what the picker sends is what's saved.
func TestStartSheet(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "game", "title", "Copper Kite", "then", "start")), "/start")
	sheet := c.get(e + "/start")
	contains(t, "start sheet", sheet, `action="`+e+`/start"`, `name="started_today" value="1" data-today="2026-10-24" checked`,
		`name="started_d" value="24"`, `name="platform"`, `name="is_repeat"`, `name="recommender"`)
	lacks(t, "start sheet", sheet, `name="finished_today"`, `name="score"`, `name="completion"`, `name="hours"`,
		`name="progress"`, `name="ongoing"`, `type="radio" name="status"`)

	// A sheet left open overnight still saves the day it shows.
	c.post(e+"/start", form("status", "done", "started_today", "1", "started_y", "2026", "started_m", "10", "started_d", "23"))
	edit := c.get("/passes/" + c.id(1) + "/edit")
	contains(t, "started as shown", edit, `value="in_progress" required checked`, `name="started_y" value="2026"`, `name="started_d" value="23"`,
		`name="finished_today" value="1" data-today="2026-10-24">`)
	lacks(t, "started as shown", edit, `name="started_today" value="1" data-today="2026-10-24" checked`)

	// Logging one finished: the finish is today, the start is asked.
	done := c.get(e + "/log?status=done")
	contains(t, "log sheet", done, `name="finished_today" value="1" data-today="2026-10-24" checked`, `name="score"`, `name="completion"`)
	lacks(t, "log sheet", done, `name="started_today" value="1" data-today="2026-10-24" checked`)
}

func TestLiveEvent(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "live_event", "title", "The Glass Opera", "then", "done")), "/finish")
	// Never started: logged on one date, with no status to pick.
	sheet := c.get(e + "/start")
	contains(t, "log sheet", sheet, `name="venue"`, `name="city"`, `name="performers"`, `action="`+e+`/log"`,
		`<input type="hidden" name="status" value="done">`, `name="finished_today" value="1"`, "Date")
	lacks(t, "log sheet", sheet, `name="started_today"`, `type="radio" name="status"`, `name="recommender"`, `name="is_repeat"`)
	contains(t, "item", c.get(e), `href="`+e+`/log?status=done"`)
	lacks(t, "item", c.get(e), `href="`+e+`/start"`)
	c.post(e+"/log", form("status", "done", "finished_y", "2025", "finished_m", "5", "finished_d", "3", "venue", "Teatro Azul", "city", "Lisbon"))
	contains(t, "item", c.get(e), "Teatro Azul", "Lisbon")
	contains(t, "library by city", c.get("/library?city=Lisbon"), "The Glass Opera", "1 title")
	contains(t, "other city", c.get("/library?city=Chicago"), "0 titles")
}

func TestSavedViews(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	c.post("/add", form("type", "game", "title", "Quiet Valley", "then", "backlog"))
	c.post("/add", form("type", "book", "title", "The Long Orbit", "then", "backlog"))
	// The filter form sends every field; the view keeps only what's set.
	loc := c.post("/views", form("name", "  Game  backlog ", "query", "type=game&status=backlog&q=&sort=score&dir=desc&junk=1"))
	if loc != "/library?status=backlog&type=game" {
		t.Fatalf("saved to %s", loc)
	}
	page := c.get(loc)
	contains(t, "current view", page, `aria-current="page" href="/library?status=backlog&amp;type=game"><svg`, "Game backlog</a>", "Quiet Valley")
	if strings.Contains(page, "The Long Orbit") {
		t.Error("the view isn't filtered")
	}
	// The same filters in another order are the same view.
	contains(t, "same view", c.get("/library?type=game&status=backlog&dir=desc"), `aria-current="page"`)
	contains(t, "other page", c.get("/library"), `href="/library?status=backlog&amp;type=game"><svg`)
	// Saving under the same name replaces the query.
	// A–Z is title's default order, so dir=asc isn't kept.
	c.post("/views", form("name", "game backlog", "query", "type=book&sort=title&dir=asc"))
	contains(t, "replaced", c.get("/library"), `href="/library?sort=title&amp;type=book"><svg`)
	page = c.get("/library?type=book&sort=title")
	m := regexp.MustCompile(`href="(/views/` + idRE + `/delete)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no delete link in %s", page)
	}
	contains(t, "confirm", c.get(m[1]), "Delete the saved view", "Game backlog")
	c.post(m[1], form())
	if strings.Contains(c.get("/library"), "Game backlog") {
		t.Error("deleted view still listed")
	}
	contains(t, "trash", c.get("/trash"), "Saved view", "Game backlog")
	if w := c.req(http.MethodPost, "/views", form("name", " ", "query", "type=game")); w.Code < 400 {
		t.Errorf("empty name: %d", w.Code)
	}
	// The current order can be flipped from the sort menu.
	contains(t, "flip length", c.get("/library?sort=length"), `href="/library?dir=desc&amp;sort=length"`)
	contains(t, "flip score", c.get("/library"), `href="/library?dir=asc&amp;sort=score"`)
	// Longest first isn't length's default order, so it's kept.
	if loc := c.post("/views", form("name", "Long ones", "query", "sort=length&dir=desc")); loc != "/library?dir=desc&sort=length" {
		t.Errorf("longest first saved to %s", loc)
	}
}

func TestUndo(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	entry := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	c.post(entry+"/log", form("status", "done", "finished_y", "2024", "score", "6"))
	c.post("/passes/"+c.id(1)+"/edit", form("status", "done", "finished_y", "2024", "score", "8"))
	links := regexp.MustCompile(`href="(`+entry+`/history/(`+idRE+`)/undo)"`).FindAllStringSubmatch(c.get(entry+"/history"), -1)
	if len(links) < 2 {
		t.Fatalf("undo links %v", links)
	}
	// Newest first: the edit. Undo asks first.
	edit := links[0][1]
	contains(t, "confirm", c.get(edit), "Undo this change:", "Changed a pass", ">Undo</button>")
	if loc := c.post(edit, form()); loc != entry+"/history" {
		t.Errorf("redirected to %s", loc)
	}
	contains(t, "score back", c.get(entry), ">6<")
	// Its Undo would be refused now, so the history no longer offers it;
	// the undo itself is offered, newest.
	page := c.get(entry + "/history")
	if strings.Contains(page, `href="`+edit+`"`) {
		t.Error("the history still offers Undo on the undone edit")
	}
	if l := regexp.MustCompile(`href="(` + entry + `/history/` + idRE + `/undo)"`).FindStringSubmatch(page); l == nil || l[1] == edit {
		t.Errorf("the undo itself isn't offered first: %v", l)
	}
	// Undoing it again is refused with a message: the score moved on.
	w := c.req(http.MethodPost, edit, form())
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "changed again since") {
		t.Errorf("second undo: %d", w.Code)
	}
	// So is a toast's Undo over it.
	w = c.req(http.MethodPost, entry+"/undo", form("from", links[0][2], "to", links[0][2]))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "changed again since") {
		t.Errorf("toast undo: %d", w.Code)
	}
	robin := c.as("robin@example.com")
	if w := robin.req(http.MethodPost, edit, form()); w.Code != http.StatusNotFound {
		t.Errorf("other user: %d", w.Code)
	}
	if w := c.req(http.MethodGet, entry+"/history/"+c.id(99999)+"/undo", nil); w.Code != http.StatusNotFound {
		t.Errorf("unknown change: %d", w.Code)
	}
}

func TestCollectionsPages(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	one := c.post("/add", form("type", "book", "title", "The Long Orbit", "then", "none"))
	two := c.post("/add", form("type", "book", "title", "Orbit's End", "then", "none"))
	c.post(one+"/log", form("status", "done", "finished_y", "2024"))
	// From an item page, by name: created as a series.
	if loc := c.post(one+"/collections", form("name", "Orbit books")); loc != one {
		t.Errorf("redirected to %s", loc)
	}
	c.post(two+"/collections", form("name", "orbit books"))
	contains(t, "item page", c.get(two), "Collections", "Orbit books", "1 of 2 done")
	list := c.get("/collections")
	contains(t, "list", list, "Orbit books", "Series · 1 of 2 done")
	contains(t, "only own collections", list, `<div id="collections-filter" hidden>`, `data-live="collections-filter collections-list"`)
	linked := c.get("/collections?show=linked")
	contains(t, "a pick with none in it", linked, `data-hook="collections-filter">`,
		`<a aria-current="page" href="/collections?show=linked">Linked <span class="n">0</span>`, `name="show" value="linked"`)
	lacks(t, "a pick with none in it", linked, "Orbit books")
	coll := regexp.MustCompile(`href="(/collections/` + idRE + `)"`).FindStringSubmatch(list)[1]
	page := c.get(coll)
	contains(t, "page", page, "<h1>Orbit books</h1>", "The Long Orbit", "Orbit&#39;s End")
	lacks(t, "plain page", page, "/move")
	edit := c.get(coll + "?edit=1")
	contains(t, "edit page", edit, `<a class="back" href="`+coll+`">`, `<h1>Edit</h1>`)
	m := regexp.MustCompile(`action="(`+coll+`/works/`+idRE+`)/move"`).FindAllStringSubmatch(edit, -1)
	if len(m) != 2 {
		t.Fatalf("move forms %v", m)
	}
	c.post(m[1][1]+"/move", form("move", "up"))
	if p := c.get(coll); strings.Index(p, "Orbit&#39;s End") > strings.Index(p, "The Long Orbit") {
		t.Error("move up didn't reorder")
	}
	// A drag from reorder.js: above another row.
	contains(t, "drag markup", edit, "data-reorder", `data-id="`+m[0][1][strings.LastIndex(m[0][1], "/")+1:]+`" data-move="`+m[0][1]+`/move"`)
	lacks(t, "plain page", page, "data-reorder")
	if loc := c.post(m[0][1]+"/move", form("before", m[1][1][strings.LastIndex(m[1][1], "/")+1:])); loc != coll+"?edit=1" {
		t.Errorf("after a drop: %s", loc)
	}
	if p := c.get(coll); strings.Index(p, "Orbit&#39;s End") < strings.Index(p, "The Long Orbit") {
		t.Error("a drop didn't reorder")
	}
	if w := c.req(http.MethodPost, m[0][1]+"/move", form("before", "nope")); w.Code != http.StatusNotFound {
		t.Errorf("dropped above nothing: %d", w.Code)
	}
	contains(t, "new collection", c.get("/collections/new"), `<option value="custom" selected>`)
	c.post(coll+"/edit", form("name", "Orbit novels", "kind", "custom", "notes", ""))
	contains(t, "renamed", c.get(coll), "<h1>Orbit novels</h1>", "Collection · 1 of 2 done")
	contains(t, "confirm", c.get(coll+"/delete"), "Delete the collection")
	c.post(coll+"/delete", form())
	contains(t, "trash", c.get("/trash"), "Orbit novels")
	if w := c.as("robin@example.com").req(http.MethodGet, coll, nil); w.Code != http.StatusNotFound {
		t.Errorf("other user: %d", w.Code)
	}
}

func TestLibraryGroupsAndCounts(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	c.post("/add", form("type", "game", "title", "Copper Kite", "then", "backlog"))
	c.post("/add", form("type", "book", "title", "Ash Garden", "then", "backlog"))
	e := strings.TrimSuffix(c.post("/add", form("type", "book", "title", "Brine Tower", "then", "start")), "/start")
	c.post(e+"/log", form("status", "in_progress"))

	// Sort by type: a heading per type, in the types' order, with a count.
	byType := c.get("/library?sort=type")
	contains(t, "grouped", byType, `<h2 class="group" data-hook="group" data-key="book">Books <span class="muted">· 2</span></h2>`, `<h2 class="group" data-hook="group" data-key="game">Games <span class="muted">· 1</span></h2>`)
	if strings.Index(byType, "Books") > strings.Index(byType, "Games") {
		t.Error("books should come before games")
	}
	// Statuses: any of the ones picked, each a chip that removes it.
	both := c.get("/library?status=backlog&status=in_progress&type=book")
	contains(t, "two statuses", both, "Ash Garden", "Brine Tower", `href="/library?status=in_progress&amp;type=book"`)
	lacks(t, "two statuses", both, "Copper Kite")
	// The sheet's button counts as the filters change.
	if got := c.get("/library?status=backlog&count=1"); got != "Show 2 titles" {
		t.Errorf("count: %q", got)
	}
}
