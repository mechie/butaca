package web

import (
	"net/http"
	"strings"
	"testing"
)

func TestRematch(t *testing.T) {
	t.Parallel()
	alex, robin, d := newCatalogClient(t, &fakeSource{})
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
	if !strings.Contains(w.Header().Get("Set-Cookie"), toastCookie+"=") {
		t.Error("no toast")
	}
	contains(t, "rematched", alex.get(entry), "Northbound Ferry", "2019", `href="https://www.themoviedb.org/movie/102"`, ">7<")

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
	own := alex.post("/add", form("type", "movie", "title", "Home Movies", "then", "none"))
	lacks(t, "custom work's menu", alex.get(own), own+"/match")
	if w := alex.req(http.MethodGet, own+"/match", nil); w.Code != http.StatusNotFound {
		t.Errorf("custom work: %d", w.Code)
	}
}
