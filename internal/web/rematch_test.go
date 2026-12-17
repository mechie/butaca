package web

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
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

	// Onto a work already in the library: the entries merge, and the
	// toast says into which and what moved.
	other := alex.post("/add/catalog", form("source", "tmdb", "id", "102", "type", "movie", "then", "none"))
	w = alex.req(http.MethodPost, entry+"/match", form("source", "tmdb", "work", "102"))
	if loc := w.Header().Get("Location"); loc != other {
		t.Errorf("merging rematch went to %s, want %s", loc, other)
	}
	if v := toastValues(t, w); v.Get("m") != "toast.merged_entry" || v.Get("t") != "Northbound Ferry" || v.Get("s") != "1 pass moved over" {
		t.Errorf("merging rematch toast %v", v)
	}

	if w := robin.req(http.MethodPost, entry+"/match", form("source", "tmdb", "work", "102")); w.Code != http.StatusNotFound {
		t.Errorf("another user's entry: %d", w.Code)
	}

	// A title entered by hand becomes the work picked, here one already
	// in the catalog (no one's entry now): no Undo, it's gone into it.
	own := alex.post("/add", form("type", "movie", "title", "northbound", "then", "none"))
	contains(t, "custom work's menu", alex.get(own), `href="`+own+`/match"`)
	contains(t, "custom work's match", alex.get(own+"/match?q=northbound&src=tmdb"), "Entered by hand?", `name="work" value="101"`)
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
