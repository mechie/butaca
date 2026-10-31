package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/provider"
)

// shareSource is the fake TMDB that also finds works by IMDb ID, and
// counts what it's asked.
type shareSource struct {
	fakeSource
	fetches, resolves int
}

func (s *shareSource) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	s.fetches++
	return s.fakeSource.Fetch(ctx, typ, id)
}

func (s *shareSource) Resolve(ctx context.Context, kind, ref string) (string, string, error) {
	s.resolves++
	if s.err != nil {
		return "", "", s.err
	}
	if kind == provider.RefIMDb && ref == "tt0000101" {
		return "movie", "101", nil
	}
	return "", "", provider.ErrNotFound
}

func newShareClient(t *testing.T, sources ...provider.Source) (*client, *sql.DB) {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	h := New(Config{
		DB: d, IDs: testIDs(t, d), AllowedLogins: []string{alex, "robin@example.com"}, Version: "test",
		Log:     slog.New(slog.NewJSONHandler(&logs, nil)),
		Now:     func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) },
		Sources: sources,
	})
	return &client{t: t, h: h, login: alex, ids: testIDs(t, d)}, d
}

func count(t *testing.T, d *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := d.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// shareGet opens /share and returns where it redirected, or "" and the page.
func shareGet(c *client, q url.Values) (string, string) {
	c.t.Helper()
	w := c.req(http.MethodGet, "/share?"+q.Encode(), nil)
	switch w.Code {
	case http.StatusOK:
		checkMessages(c.t, "/share", w.Body.String())
		return "", w.Body.String()
	case http.StatusSeeOther:
		return w.Header().Get("Location"), ""
	}
	c.t.Fatalf("GET /share?%s: %d\n%s", q.Encode(), w.Code, w.Body.String())
	return "", ""
}

func TestShareManifest(t *testing.T) {
	c := newClient(t)
	var m struct {
		ShareTarget struct {
			Action, Method string
			Params         map[string]string
		} `json:"share_target"`
	}
	if err := json.Unmarshal([]byte(c.get("/manifest.webmanifest")), &m); err != nil {
		t.Fatal(err)
	}
	st := m.ShareTarget
	if st.Action != "/share" || st.Method != "GET" || st.Params["url"] != "url" || st.Params["text"] != "text" || st.Params["title"] != "title" {
		t.Errorf("share_target %+v", st)
	}
}

func TestShareRecognized(t *testing.T) {
	src := &shareSource{}
	alexC, d := newShareClient(t, src)
	robin := alexC.as("robin@example.com")
	writes := func() int { return count(t, d, `SELECT count(*) FROM change_log`) }

	// A TMDB link carries its ID: the work is shown, nothing is written.
	alexC.get("/") // signs alex up
	before := writes()
	loc, page := shareGet(alexC, url.Values{"title": {"Northbound (2024) - TMDB"}, "url": {"https://www.themoviedb.org/movie/101-northbound"}})
	if loc != "" {
		t.Fatalf("redirected to %s", loc)
	}
	contains(t, "share page", page, "Northbound", "2024", `action="/share"`, `name="source" value="tmdb"`,
		`name="id" value="101"`, `name="type" value="movie"`, `name="people"`, `name="free_text"`, `value="backlog"`,
		`<datalist id="people">`, `href="/add?q=Northbound&amp;shared=https%3A%2F%2Fwww.themoviedb.org`)
	if writes() != before || src.fetches != 1 {
		t.Errorf("GET /share wrote %d changes, fetched %d times", writes()-before, src.fetches)
	}
	// In Catalan, the work's Catalan title, the canonical one under it.
	ca := *alexC
	ca.lang = "ca"
	_, page = shareGet(&ca, url.Values{"url": {"https://www.themoviedb.org/movie/101-northbound"}})
	contains(t, "Catalan share page", page, "<h1>Rumb al Nord</h1>", `<p class="muted">Northbound</p>`)

	// Saving adds it to the backlog with the recommendation, in one step.
	entry := alexC.post("/share", form("source", "tmdb", "type", "movie", "id", "101", "then", "backlog",
		"people", "Sam and Jo", "free_text", "", "note", "at dinner"))
	if !strings.HasPrefix(entry, "/entries/") {
		t.Fatalf("saved to %s", entry)
	}
	contains(t, "item", alexC.get(entry), "Northbound", "Sam", "Jo", "at dinner", `class="badge">Backlog`)
	if n := count(t, d, `SELECT count(*) FROM library_entries WHERE in_backlog = 1`); n != 1 {
		t.Errorf("%d entries in the backlog", n)
	}

	// The same work shared again as an IMDb link, inside the text: it's
	// already in the library, so the page says so and offers only the
	// recommendation, without asking the provider for the work.
	fetches := src.fetches
	loc, page = shareGet(alexC, url.Values{"text": {"You have to see this https://www.imdb.com/title/tt0000101/?ref_=x"}})
	if loc != "" {
		t.Fatalf("redirected to %s", loc)
	}
	contains(t, "already", page, "Already in your library", `href="`+entry+`"`, `action="`+entry+`/recommendations"`, `name="people"`)
	lacks(t, "already", page, `action="/share"`, `action="`+entry+`/backlog"`)
	if src.resolves != 1 || src.fetches != fetches {
		t.Errorf("%d resolves, %d new fetches", src.resolves, src.fetches-fetches)
	}
	if loc := alexC.post(entry+"/recommendations", form("free_text", "a podcast")); loc != entry {
		t.Errorf("recommendation went to %s", loc)
	}

	// Other users: robin's share isn't in robin's library; robin's save
	// makes robin's own entry and recommendation; alex's entry is out of
	// robin's reach.
	_, page = shareGet(robin, url.Values{"url": {"https://www.themoviedb.org/movie/101"}})
	lacks(t, "robin's share", page, "Already in your library")
	theirs := robin.post("/share", form("source", "tmdb", "type", "movie", "id", "101", "people", "Sam"))
	if theirs == entry {
		t.Fatal("robin got alex's entry")
	}
	if w := robin.req(http.MethodPost, entry+"/recommendations", form("people", "Sam")); w.Code != http.StatusNotFound {
		t.Errorf("robin recommended on alex's entry: %d", w.Code)
	}
	if n := count(t, d, `SELECT count(*) FROM people`); n != 3 {
		t.Errorf("%d people, want alex's Sam and Jo and robin's Sam", n)
	}
	if n := count(t, d, `SELECT count(*) FROM recommendations r JOIN library_entries e ON e.id = r.entry_id JOIN users u ON u.id = e.user_id
		WHERE u.auth_subject = ?`, alex); n != 3 {
		t.Errorf("alex has %d recommendations, want 3", n)
	}

	// Bad saves are refused.
	for _, f := range [][]string{
		{"source", "nope", "type", "movie", "id", "101"},
		{"source", "tmdb", "type", "book", "id", "101"},
		{"source", "tmdb", "type", "movie", "id", ""},
	} {
		if w := alexC.req(http.MethodPost, "/share", form(f...)); w.Code != http.StatusNotFound {
			t.Errorf("%v: %d", f, w.Code)
		}
	}
	if w := alexC.req(http.MethodPost, "/share", form("source", "tmdb", "type", "movie", "id", "999")); w.Code != http.StatusBadGateway {
		t.Errorf("missing work: %d", w.Code)
	}
}

func TestShareUnrecognized(t *testing.T) {
	src := &shareSource{}
	c, d := newShareClient(t, src)

	// No provider: the add page, prefilled, with the type the site makes
	// obvious and the title without the site's name.
	bgg := "https://boardgamegeek.com/boardgame/12345/harbor-masters"
	loc, _ := shareGet(c, url.Values{"title": {"Harbor Masters | Board Game | BoardGameGeek"}, "text": {bgg}})
	want := "/add?" + url.Values{"q": {"Harbor Masters"}, "shared": {bgg}, "type": {"board_game"}}.Encode()
	if loc != want {
		t.Fatalf("went to %s, want %s", loc, want)
	}
	page := c.get(loc)
	contains(t, "add page", page, `value="board_game" required checked`, `name="title" value="Harbor Masters"`,
		`name="shared" value="`+bgg+`"`, `name="people"`, `href="`+bgg+`"`)
	// Added by hand, with the recommendation and the BGG ID kept.
	entry := c.post("/add", form("type", "board_game", "title", "Harbor Masters", "shared", bgg, "people", "Robin", "then", "backlog"))
	contains(t, "item", c.get(entry), "Harbor Masters", "Robin")
	if n := count(t, d, `SELECT count(*) FROM works WHERE external_ids ->> '$.bgg' = 12345 AND is_custom = 1`); n != 1 {
		t.Errorf("%d works with the BGG ID", n)
	}

	// A site that only gives the type: the add page searches, and its
	// results lead back to the share page for that work.
	lb := "https://letterboxd.com/film/northbound-2024/"
	loc, _ = shareGet(c, url.Values{"text": {"Northbound (2024) • Letterboxd " + lb}})
	page = c.get(loc)
	contains(t, "search", page, "Northbound", `href="/share?source=tmdb&amp;type=movie&amp;id=101&amp;url=`+strings.ToLower(url.QueryEscape(lb))+`"`)
	lacks(t, "search", page, `action="/add/catalog"`)
	_, page = shareGet(c, url.Values{"source": {"tmdb"}, "type": {"movie"}, "id": {"101"}, "url": {lb}})
	contains(t, "picked", page, `action="/share"`, `name="id" value="101"`)

	// Links whose provider isn't configured, or can't be looked up, or
	// whose provider fails, also go to the add page.
	for _, q := range []url.Values{
		{"url": {"https://anilist.co/manga/9001/Glass-Harbor"}},
		{"url": {"https://www.imdb.com/title/tt0000999/"}, "title": {"Gone - IMDb"}},
		{"url": {"https://www.themoviedb.org/movie/999"}},
		{"text": {"Just a title"}},
	} {
		if loc, _ := shareGet(c, q); !strings.HasPrefix(loc, "/add?") {
			t.Errorf("%v went to %q", q, loc)
		}
	}
	src.err = provider.ErrUnavailable
	if loc, _ := shareGet(c, url.Values{"url": {"https://www.imdb.com/title/tt0000101/"}}); !strings.HasPrefix(loc, "/add?") {
		t.Errorf("provider down: %q", loc)
	}
	// Plain text and odd links never reach the page as links.
	contains(t, "plain add", c.get("/add?q=x&shared=javascript:alert(1)"), `name="title" value="x"`)
	lacks(t, "plain add", c.get("/add?q=x&shared=javascript:alert(1)"), "javascript:", `name="people"`)
}

// bggSource is a fake BoardGameGeek with one game.
type bggSource struct{ fetches int }

func (b *bggSource) ID() string      { return "bgg" }
func (b *bggSource) Types() []string { return []string{"board_game"} }

var harborMasters = provider.Work{Candidate: provider.Candidate{Source: "bgg", ID: "12345", Type: "board_game",
	Title: "Harbor Masters", ReleaseDate: "2019", Hint: "Mara Quill"},
	ExternalIDs: map[string]any{"bgg": int64(12345)}, Raw: []byte(`{"id":12345}`)}

func (b *bggSource) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	return []provider.Candidate{harborMasters.Candidate}, nil
}

func (b *bggSource) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	b.fetches++
	if typ != "board_game" || id != "12345" {
		return nil, provider.ErrNotFound
	}
	w := harborMasters
	return &w, nil
}

// With BGG configured, a BoardGameGeek link is a known work. A custom
// work that kept the same BGG ID (added by hand) stays its owner's.
func TestShareBGG(t *testing.T) {
	src := &bggSource{}
	alexC, d := newShareClient(t, src)
	robin := alexC.as("robin@example.com")
	bgg := "https://boardgamegeek.com/boardgame/12345/harbor-masters"
	robin.post("/add", form("type", "board_game", "title", "Harbour Masters (mine)", "shared", bgg, "then", "backlog"))

	_, page := shareGet(alexC, url.Values{"title": {"Harbor Masters | Board Game | BoardGameGeek"}, "text": {bgg}})
	contains(t, "share page", page, "Harbor Masters", `name="source" value="bgg"`, `name="id" value="12345"`, `name="type" value="board_game"`)
	entry := alexC.post("/share", form("source", "bgg", "type", "board_game", "id", "12345", "then", "backlog", "people", "Sam"))
	item := alexC.get(entry)
	contains(t, "item", item, "Harbor Masters", `href="https://boardgamegeek.com/boardgame/12345"`, "BoardGameGeek")
	lacks(t, "item", item, "(mine)")
	if n := count(t, d, `SELECT count(*) FROM works WHERE external_ids ->> '$.bgg' = 12345 AND is_custom = 0`); n != 1 {
		t.Errorf("%d provider works", n)
	}
	if n := count(t, d, `SELECT count(*) FROM works WHERE external_ids ->> '$.bgg' = 12345 AND is_custom = 1 AND title = 'Harbour Masters (mine)'`); n != 1 {
		t.Errorf("robin's custom work changed: %d", n)
	}
	// robin's own copy counts as in the library: no fetch.
	fetches := src.fetches
	_, page = shareGet(robin, url.Values{"url": {bgg}})
	contains(t, "robin's share", page, "Already in your library")
	if src.fetches != fetches {
		t.Error("fetched a work robin already has")
	}
}
