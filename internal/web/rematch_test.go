package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mechie/butaca/internal/antennapod"
	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

func TestRematch(t *testing.T) {
	t.Parallel()
	src := &fakeSource{}
	alex, robin, d := newCatalogClient(t, src)
	entry := alex.post("/add/catalog", form("source", "tmdb", "id", "101", "type", "movie", "then", "none"))
	alex.post(entry+"/log", form("status", "done", "finished_y", "2024", "score", "7"))
	contains(t, "menu", alex.get(entry), `href="`+entry+`/match"`)
	// Only the notes of a provider's work are the user's to edit: its
	// title shows, read-only, and its release date doesn't.
	contains(t, "edit", alex.get(entry+"/edit"), `name="title" value="Northbound"`, "readonly", `name="notes"`)
	lacks(t, "edit", alex.get(entry+"/edit"), `name="release_y"`)

	page := alex.get(entry + "/match?q=northbound&src=tmdb")
	contains(t, "search", page, "Matched now", "Northbound Ferry", `name="work" value="102"`, `name="link"`,
		"with no cover yet", `name="work" value="101"`, "Get its cover")
	if _, err := d.ExecContext(t.Context(), `UPDATE works SET cover_path = 'cover.jpg' WHERE external_ids ->> 'tmdb' = 101`); err != nil {
		t.Fatal(err)
	}
	page = alex.get(entry + "/match?q=northbound&src=tmdb")
	contains(t, "with a cover", page, "Current match")
	lacks(t, "with a cover", page, `name="work" value="101"`, "Get its cover")

	w := alex.req(http.MethodPost, entry+"/match", form("source", "tmdb", "work", "102"))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != entry {
		t.Fatalf("rematch: %d %s", w.Code, w.Header().Get("Location"))
	}
	if v := toastValues(t, w); v.Get("m") != "toast.rematched" || v.Get("e") == "" {
		t.Errorf("rematch toast %v, want one with Undo", v)
	}
	contains(t, "rematched", alex.get(entry), "Northbound Ferry", "2019", `href="https://www.themoviedb.org/movie/102"`, ">7<")

	for _, f := range []url.Values{form("source", "tmdb", "work", ""), form("source", "nope", "work", "102"), form("work", "102")} {
		if w := alex.req(http.MethodPost, entry+"/match", f); w.Code != http.StatusNotFound {
			t.Errorf("pick %v: %d", f, w.Code)
		}
	}

	// A work the provider sends without a title is refused as its
	// failure, the entry left where it is.
	src.works = map[string]provider.Work{"109": {Candidate: provider.Candidate{Source: "tmdb", ID: "109", Type: "movie", Title: " \t"},
		ExternalIDs: map[string]any{"tmdb": 109}}}
	if w := alex.req(http.MethodPost, entry+"/match", form("source", "tmdb", "work", "109")); w.Code != http.StatusBadGateway {
		t.Errorf("untitled work: %d", w.Code)
	}
	src.works = nil
	contains(t, "after untitled", alex.get(entry), "Northbound Ferry")

	// A pasted link does the same.
	if loc := alex.post(entry+"/match", form("link", "https://www.themoviedb.org/movie/101")); loc != entry {
		t.Errorf("by link went to %s", loc)
	}
	contains(t, "back by link", alex.get(entry), `href="https://www.themoviedb.org/movie/101"`)
	for _, link := range []string{"https://example.com/film", "https://www.themoviedb.org/tv/201"} {
		if w := alex.req(http.MethodPost, entry+"/match", form("link", link)); w.Code != http.StatusUnprocessableEntity ||
			!strings.Contains(w.Body.String(), "lead to a work of this type") {
			t.Errorf("link %s: %d", link, w.Code)
		}
	}

	// Onto a work already in the library: the entries merge, on a page of
	// its own, whose toast says what moved.
	other := alex.post("/add/catalog", form("source", "tmdb", "id", "102", "type", "movie", "then", "none"))
	merge := alex.post(entry+"/match", form("source", "tmdb", "work", "102"))
	w = alex.req(http.MethodPost, other+"/merge", pageForm(alex.get(merge)))
	if loc := w.Header().Get("Location"); loc != other {
		t.Errorf("merging went to %s, want %s", loc, other)
	}
	if v := toastValues(t, w); v.Get("m") != "toast.merged_twice" || v.Get("t") != "Northbound Ferry" || v.Get("s") != "1 pass moved over" {
		t.Errorf("merging toast %v", v)
	}

	if w := robin.req(http.MethodPost, entry+"/match", form("source", "tmdb", "work", "102")); w.Code != http.StatusNotFound {
		t.Errorf("another user's entry: %d", w.Code)
	}

	// A title entered by hand becomes the work picked, here one already
	// in the catalog (no one's entry now): no Undo, it's gone into it.
	own := alex.post("/add", form("type", "movie", "title", "northbound", "then", "none"))
	contains(t, "custom work's menu", alex.get(own), `href="`+own+`/match"`)
	contains(t, "custom work's match", alex.get(own+"/match?q=northbound&src=tmdb"), "Takes the title, date and details", `name="work" value="101"`)
	w = alex.req(http.MethodPost, own+"/match", form("source", "tmdb", "work", "101"))
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || loc != own {
		t.Fatalf("custom rematch: %d %s", w.Code, loc)
	}
	if v := toastValues(t, w); v.Get("m") != "toast.rematched" || v.Get("e") != "" {
		t.Errorf("custom rematch toast %v", v)
	}
	contains(t, "custom rematched", alex.get(own), `href="https://www.themoviedb.org/movie/101"`, "Northbound")

	// One no source can look up has nothing to match to.
	event := alex.post("/add", form("type", "other", "title", "A Picnic", "then", "none"))
	lacks(t, "unmatchable custom work's menu", alex.get(event), event+"/match")
	if w := alex.req(http.MethodGet, event+"/match", nil); w.Code != http.StatusNotFound {
		t.Errorf("unmatchable custom work: %d", w.Code)
	}
	if w := alex.req(http.MethodPost, event+"/match", form("source", "tmdb", "work", "101")); w.Code != http.StatusNotFound {
		t.Errorf("unmatchable custom work, posted: %d", w.Code)
	}
}

// Fix match on a title entered by hand drops the cover uploaded for it,
// file and all: the shared work gets its source's cover, not the upload.
func TestRematchDropsUpload(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := dbtest.Migrated(t)
	var log bytes.Buffer
	alex := newApp(t, d, withSources(&fakeSource{}), withCovers(dir), func(c *Config) { c.Log = slog.New(slog.NewTextHandler(&log, nil)) })
	// Without an upload there's nothing to delete.
	bare := alex.post("/add", form("type", "movie", "title", "lighthouse", "then", "none"))
	alex.post(bare+"/match", form("source", "tmdb", "work", "102"))
	own := alex.post("/add", form("type", "movie", "title", "northbound", "then", "none"))
	upload := strings.Repeat("b", 26) + ".jpg"
	for _, f := range []string{upload, covers.Thumb(upload)} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("\xff\xd8\xff"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.ExecContext(t.Context(), `UPDATE works SET cover_path = ? WHERE is_custom = 1`, upload); err != nil {
		t.Fatal(err)
	}
	if loc := alex.post(own+"/match", form("source", "tmdb", "work", "101")); loc != own {
		t.Fatalf("rematch went to %s", loc)
	}
	for _, f := range []string{upload, covers.Thumb(upload)} {
		if _, err := os.Stat(filepath.Join(dir, f)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still there: %v", f, err)
		}
	}
	lacks(t, "rematched", alex.get(own), upload)
	if strings.Contains(log.String(), "removing") {
		t.Errorf("logged: %s", log.String())
	}
}

// Fix match opens with its title searched, at the source the match came
// from and once, however long that takes: the page doesn't wait for a slow
// one. A link that isn't one keeps the results; a search asked for blank,
// or a pick that couldn't be fetched, searches nothing.
func TestRematchSearchesAsItOpens(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		main := &listSource{id: "tmdb", types: []string{"movie"}, err: provider.ErrUnavailable}
		slow := &slowSource{release: make(chan struct{}), listSource: listSource{id: "anilist", types: []string{"movie"}, cands: []provider.Candidate{
			{Source: "anilist", ID: "9001", Type: "movie", Title: "Northbound: The Movie"}}}}
		d := dbtest.Migrated(t)
		c := newApp(t, d, withSources(main, slow))
		c.lang = "en"
		u, err := (&store.Shared{DB: d}).EnsureUser(t.Context(), alex, "")
		if err != nil {
			t.Fatal(err)
		}
		added, err := (&store.Store{DB: d}).AddFromCatalog(t.Context(), u.ID, store.CatalogWork{Type: "movie", Title: "Northbound",
			Source: "anilist", ExternalIDs: map[string]any{"anilist": 9000}}, false)
		if err != nil {
			t.Fatal(err)
		}
		match := "/entries/" + c.id(added.EntryID) + "/match"

		began := time.Now()
		body := c.get(match)
		if took := time.Since(began); took != searchOpenWait {
			t.Errorf("opening it took %s, want %s", took, searchOpenWait)
		}
		contains(t, "while it searches", body, `value="Northbound"`, `value="anilist" checked`, "AniList is still searching", `href="`+match+`?"`)
		refused := func(when string) string {
			t.Helper()
			w := c.req(http.MethodPost, match, form("link", "https://example.com/film"))
			if w.Code != http.StatusUnprocessableEntity {
				t.Errorf("a link that isn't one, %s: %d", when, w.Code)
			}
			return w.Body.String()
		}
		// app.js would fetch the page's address, a typed search's maybe.
		lacks(t, "a link that isn't one, while it searches", refused("while it searches"), `data-poll="search-status search-results"`)
		close(slow.release)
		synctest.Wait()
		contains(t, "once answered", c.get(match), "Northbound: The Movie", `value="anilist" checked`)
		contains(t, "a link that isn't one, once answered", refused("once answered"), "Northbound: The Movie")
		if slow.searches != 1 || main.searches != 0 {
			t.Errorf("searched the match's source %d times and the other %d, want once and never", slow.searches, main.searches)
		}

		time.Sleep(searchKept)
		synctest.Wait()
		lacks(t, "a blank search", c.get(match+"?q="), "The Movie")
		if w := c.req(http.MethodPost, match, form("source", "anilist", "work", "9001")); w.Code == http.StatusSeeOther {
			t.Errorf("a work that can't be fetched: %d", w.Code)
		}
		if slow.searches != 1 {
			t.Errorf("searched %d times after a blank search and a failed fetch, want no more", slow.searches)
		}
		contains(t, "another source", c.get(match+"?src=tmdb"), `value="tmdb" checked`, "isn&#39;t answering")
		if main.searches != 1 {
			t.Errorf("searched the source asked for %d times, want once", main.searches)
		}

		// With no source set up there's nothing to search: only a link.
		bare := newApp(t, d)
		bare.lang = "en"
		page := bare.get(match)
		contains(t, "no source", page, `name="link"`)
		lacks(t, "no source", page, `name="q"`)
	})
}

// A result's row says what tells it from one of the same name, and where
// it's from only when that differs from row to row.
func TestRematchRows(t *testing.T) {
	t.Parallel()
	comics := func(id string, cands ...provider.Candidate) *listSource {
		for i := range cands {
			cands[i].Source, cands[i].Type = id, "comic"
		}
		return &listSource{id: id, types: []string{"comic"}, cands: cands}
	}
	c := newApp(t, dbtest.Migrated(t), withSources(
		comics("comicvine", provider.Candidate{ID: "1", Title: "Iron Garden", Hint: "Harbor Press", Overview: "A walled garden rusts."}),
		comics("anilist", provider.Candidate{ID: "2", Title: "Iron Garden", Format: "MANGA", Episodes: 12, Hint: "A. Writer"})))
	c.lang = "en"
	match := c.post("/add", form("type", "comic", "title", "Iron Garden", "then", "none")) + "/match"
	rows := func(query string) string {
		t.Helper()
		var out []string
		for _, m := range regexp.MustCompile(`(?s)<summary class="row">.*?</summary>`).FindAllString(c.get(match+query), -1) {
			_, main, _ := strings.Cut(m, `<span class="row-main">`)
			out = append(out, strings.Join(strings.Fields(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(main, " ")), " "))
		}
		return strings.Join(out, "|")
	}
	for query, want := range map[string]string{
		"":                                  "Iron Garden Harbor Press A walled garden rusts.",
		"?q=iron&src=anilist":               "Iron Garden MANGA · 12 episodes · A. Writer",
		"?q=iron&src=comicvine&src=anilist": "Iron Garden Harbor Press · ComicVine A walled garden rusts.|Iron Garden MANGA · 12 episodes · A. Writer · AniList",
	} {
		if got := rows(query); got != want {
			t.Errorf("rows of %q say %q, want %q", query, got, want)
		}
	}
}

// What never goes to a provider isn't in the search Fix match opens with,
// nor in its box, where one press would send it: an email or web address
// in the title, and a podcast's feed's host.
func TestRematchLeavesOutPrivate(t *testing.T) {
	t.Parallel()
	src := &queriedSource{listSource: listSource{id: "podcastindex", types: []string{"podcast"}}}
	d := dbtest.Migrated(t)
	c := newApp(t, d, withSources(src))
	c.lang = "en"
	u, err := (&store.Shared{DB: d}).EnsureUser(t.Context(), alex, "")
	if err != nil {
		t.Fatal(err)
	}
	st := &store.Store{DB: d}
	// The one feed with no title of its own is named for its host.
	listened := time.Date(2025, 3, 4, 5, 0, 0, 0, time.UTC)
	plan := antennapod.Assemble([]antennapod.Feed{{URL: "https://private.example.com/rss?auth=1", State: antennapod.Subscribed,
		Episodes: 2, Played: 1, Listens: []time.Time{listened}, Newest: listened}}, time.UTC)
	if rep, err := st.ImportAntennaPod(t.Context(), u.ID, plan, false); err != nil || rep.NewEntries != 1 {
		t.Fatalf("import: %+v, %v", rep, err)
	}
	var feed int64
	if err := d.QueryRowContext(t.Context(), `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE w.title = 'private.example.com'`).Scan(&feed); err != nil {
		t.Fatal(err)
	}
	byHand := func(title string) string {
		return c.post("/add", form("type", "podcast", "title", title, "then", "none"))
	}
	for _, tc := range []struct{ entry, search string }{
		{"/entries/" + c.id(feed), ""},
		{byHand("Harbor Talk (private feed for someone@example.com)"), "Harbor Talk"},
		{byHand("Low Tide https://example.com/rss/a-token"), "Low Tide"},
		{byHand("https://example.com/rss/another-token"), ""},
	} {
		var want []string
		if tc.search != "" {
			want = []string{tc.search}
		}
		src.queries = nil
		page := c.get(tc.entry + "/match")
		if !slices.Equal(src.queries, want) {
			t.Errorf("opening %s searched %q, want %q", tc.entry, src.queries, want)
		}
		contains(t, "its search box", page, `name="q" value="`+tc.search+`"`)
		src.queries = nil
		if w := c.req(http.MethodPost, tc.entry+"/match", form("link", "https://example.com/show")); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("a link that isn't one: %d", w.Code)
		}
		if !slices.Equal(src.queries, want) {
			t.Errorf("a refused link at %s searched %q, want %q", tc.entry, src.queries, want)
		}
	}
}

// queriedSource keeps what it was asked for.
type queriedSource struct {
	listSource
	queries []string
}

func (q *queriedSource) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	q.queries = append(q.queries, query)
	return q.listSource.Search(ctx, typ, query)
}

// Matching a title entered by hand can't be undone, which the page says
// by each button that does it; one from a provider can.
func TestRematchSaysNoUndo(t *testing.T) {
	t.Parallel()
	c := newApp(t, dbtest.Migrated(t), withSources(&fakeSource{}))
	c.lang = "en"
	own := c.post("/add", form("type", "movie", "title", "northbound", "then", "none")) + "/match"
	page := c.get(own)
	buttons := strings.Count(page, `name="work"`) + 1 // the results' and the link's
	if got := strings.Count(page, "be undone."); buttons < 2 || got != buttons {
		t.Errorf("the page says %d times that it can't be undone, want it by each of %d buttons", got, buttons)
	}
	c.post(own, form("source", "tmdb", "work", "101"))
	lacks(t, "a provider's", c.get(own), "be undone.")

	// One in the library already opens the page that merges the two, which
	// says so itself: of the results, only the other film's button does it.
	r, _, _ := newMatchRig(t)
	for typ, want := range map[string]struct {
		id    int
		title string
		said  int
	}{"show": {201, "Paper Moons", 1}, "movie": {101, "Northbound", 2}} {
		r.from("tmdb", want.id, typ, want.title)
		page := r.get("/entries/" + r.id(r.hand(typ, want.title)) + "/match")
		contains(t, typ, page, "In library")
		if got := strings.Count(page, "be undone."); got != want.said {
			t.Errorf("a %s in the library: said %d times, want %d", typ, got, want.said)
		}
	}
}
