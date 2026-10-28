package anilist

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/provider"
)

// searcher is a synthetic AniList answering anime searches, single or
// aliased: an entry matches when its romaji title contains the text.
func searcher(t *testing.T) (*Source, *atomic.Int32, *[]int) {
	t.Helper()
	catalog := []map[string]any{}
	for i, title := range []string{"Kaze no Toshokan", "Kaze no Toshokan 2", "Hoshi no Umi", "Hoshi no Umi Movie", "Tsuki Kaido"} {
		format, eps := "TV", any(12)
		if strings.HasSuffix(title, "Movie") {
			format, eps = "MOVIE", 1
		}
		catalog = append(catalog, map[string]any{
			"id": 8000 + i, "idMal": nil, "type": "ANIME", "format": format, "status": "FINISHED", "episodes": eps,
			"title":     map[string]any{"romaji": title, "english": nil, "native": nil},
			"startDate": map[string]any{"year": 2020 + i, "month": 1, "day": 1}, "description": "",
			"coverImage": map[string]any{"large": ""}, "studios": map[string]any{"nodes": []any{}},
		})
	}
	find := func(text string) []any {
		out := []any{}
		for _, m := range catalog {
			if strings.Contains(strings.ToLower(m["title"].(map[string]any)["romaji"].(string)), strings.ToLower(text)) {
				out = append(out, m)
			}
		}
		return out
	}
	alias := regexp.MustCompile(`a(\d+): Page\(perPage: 15\) \{ media\(search: \$s(\d+), type: ANIME, format_in: \[`)
	var requests atomic.Int32
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req struct {
			Query     string            `json:"query"`
			Variables map[string]string `json:"variables"`
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &req); err != nil {
			t.Errorf("request %s: %v", b, err)
		}
		data := map[string]any{}
		if ms := alias.FindAllStringSubmatch(req.Query, -1); ms != nil {
			sizes = append(sizes, len(ms))
			for _, m := range ms {
				data["a"+m[1]] = map[string]any{"media": find(req.Variables["s"+m[2]])}
			}
		} else {
			sizes = append(sizes, 1)
			data["Page"] = map[string]any{"media": find(req.Variables["s"])}
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	c := provider.NewClient("anilist", "Butaca/test", provider.Limits{}, &provider.Cache{DB: d}, slog.New(slog.DiscardHandler))
	s := New(c)
	s.Endpoint = srv.URL
	return s, &requests, &sizes
}

func TestSearchBatch(t *testing.T) {
	s, requests, sizes := searcher(t)
	ctx := t.Context()
	var qs []Query
	for i := range 10 {
		qs = append(qs, Query{Type: "show", Text: fmt.Sprintf("nothing %d", i)})
	}
	qs[0] = Query{Type: "show", Text: "kaze"}
	qs[1] = Query{Type: "movie", Text: "hoshi"}
	qs[2] = Query{Type: "show", Text: "hoshi"}
	got, err := s.SearchBatch(ctx, qs)
	if err != nil {
		t.Fatal(err)
	}
	if n := requests.Load(); n != 1 || (*sizes)[0] != 10 {
		t.Fatalf("%d requests of %v searches, want one of 10", n, *sizes)
	}
	if len(got) != 10 || len(got[0]) != 2 || got[0][0].ID != "8000" || got[0][1].ID != "8001" || got[0][0].Type != "show" {
		t.Errorf("kaze shows %+v", got[0])
	}
	if len(got[1]) != 1 || got[1][0].ID != "8003" || got[1][0].Type != "movie" {
		t.Errorf("hoshi films %+v", got[1])
	}
	if len(got[2]) != 1 || got[2][0].ID != "8002" {
		t.Errorf("hoshi shows %+v", got[2])
	}
	if len(got[9]) != 0 {
		t.Errorf("nothing found %+v", got[9])
	}

	// Each answer is cached as its own search: a single search hits it.
	single, err := s.Search(ctx, "show", "kaze")
	if err != nil || len(single) != 2 || single[0].ID != "8000" {
		t.Fatalf("single search %+v, %v", single, err)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("the single search asked AniList again (%d requests)", n)
	}

	// A later batch asks only for what isn't cached, 10 per request, and
	// each text once.
	qs = []Query{{"show", "kaze"}, {"show", "tsuki"}, {"show", "tsuki"}}
	for i := range 11 {
		qs = append(qs, Query{Type: "movie", Text: fmt.Sprintf("other %d", i)})
	}
	got, err = s.SearchBatch(ctx, qs)
	if err != nil {
		t.Fatal(err)
	}
	if n := requests.Load(); n != 3 || (*sizes)[1] != 10 || (*sizes)[2] != 2 {
		t.Errorf("%d requests of %v searches", n, *sizes)
	}
	if len(got[0]) != 2 || len(got[1]) != 1 || got[1][0].ID != "8004" || len(got[2]) != 1 {
		t.Errorf("second batch %+v", got[:3])
	}

	if _, err := s.SearchBatch(ctx, []Query{{"comic", "x"}}); err == nil {
		t.Error("batched a manga search")
	}
}
