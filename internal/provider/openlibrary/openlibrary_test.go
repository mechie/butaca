package openlibrary

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/mechie/butaca/internal/provider"
)

func fake(t *testing.T) *Source {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/works/OL1001W.json" {
			b, err := os.ReadFile("testdata/work.json")
			if err != nil {
				t.Error(err)
			}
			w.Write(b)
			return
		}
		if r.URL.Path != "/search.json" || r.URL.Query().Get("fields") == "" {
			http.NotFound(w, r)
			return
		}
		file := "search.json"
		switch q := r.URL.Query().Get("q"); {
		case len(q) < 3, q == "rejected":
			w.WriteHeader(http.StatusUnprocessableEntity)
			file = "too_short.json"
		case q == "key:/works/OL1001W":
			file = "key.json"
		case q == "key:/works/OL404W":
			file = "none.json"
		}
		b, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	s := New(provider.NewClient("openlibrary", "Butaca/test", provider.Limits{}, nil, slog.New(slog.DiscardHandler)))
	s.Base = srv.URL
	return s
}

func TestSearchShortQuery(t *testing.T) {
	s := fake(t)
	for _, q := range []string{"We", " V ", "東京"} {
		if got, err := s.Search(t.Context(), "book", q); err != nil || got != nil {
			t.Errorf("%q: %v, %v", q, got, err)
		}
	}
	if _, err := s.Search(t.Context(), "book", "rejected"); !provider.Rejected(err) {
		t.Errorf("a 422: %v", err)
	}
}

func TestSearch(t *testing.T) {
	got, err := fake(t).Search(t.Context(), "book", "long orbit")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d results (editions should be dropped)", len(got))
	}
	if b := got[0]; b.ID != "OL1001W" || b.ReleaseDate != "2019" || b.Hint != "Ada Quill" || b.CoverURL != "https://covers.openlibrary.org/b/id/555-L.jpg" {
		t.Errorf("first %+v", b)
	}
	if b := got[1]; b.ReleaseDate != "" || b.CoverURL != "" || b.Hint != "Ada Quill, Ben Okafor" {
		t.Errorf("second %+v", b)
	}
}

// The record's description is a string or a {type, value} object; a
// snapshot from before Fetch kept the record has none.
func TestDescribe(t *testing.T) {
	for raw, want := range map[string]string{
		`{"search":{},"work":{"description":"Plain."}}`:                                 "Plain.",
		`{"search":{},"work":{"description":{"type":"/type/text","value":" Typed. "}}}`: "Typed.",
		`{"search":{},"work":{}}`:                                                       "",
		`{"numFound":1,"docs":[{"key":"/works/OL1W"}]}`:                                 "",
		`{"Media":{"description":"Another provider's."}}`:                               "",
	} {
		if got := Describe(json.RawMessage(raw)); got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
}

func TestFetch(t *testing.T) {
	s := fake(t)
	w, err := s.Fetch(t.Context(), "book", "OL1001W")
	if err != nil || w.Title != "The Long Orbit" || w.ExternalIDs["openlibrary"] != "OL1001W" {
		t.Fatalf("%+v %v", w, err)
	}
	const about = "A courier ship drifts past its last port.\n\nTwo pilots argue about going home."
	if w.Overview != about || Describe(w.Raw) != about {
		t.Errorf("description %q, from the snapshot %q", w.Overview, Describe(w.Raw))
	}
	if _, err := s.Fetch(t.Context(), "book", "OL404W"); err != provider.ErrNotFound {
		t.Errorf("missing: %v", err)
	}
	for _, bad := range []string{"/works/OL1W", "OL1M", "x"} {
		if _, err := s.Fetch(t.Context(), "book", bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
