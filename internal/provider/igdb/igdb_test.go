package igdb

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/provider"
)

type fakeIGDB struct {
	tokens  atomic.Int32
	valid   atomic.Value // the token the API accepts
	queries []string
}

func fake(t *testing.T) (*Source, *fakeIGDB) {
	t.Helper()
	f := &fakeIGDB{}
	f.valid.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			q := r.URL.Query()
			if r.Method != http.MethodPost || q.Get("client_secret") != "shh" || q.Get("grant_type") != "client_credentials" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			tok := "tok" + string(rune('0'+f.tokens.Add(1)))
			f.valid.Store(tok)
			w.Write([]byte(`{"access_token":"` + tok + `","expires_in":5587808,"token_type":"bearer"}`))
		case "/v4/games":
			if r.Header.Get("Authorization") != "Bearer "+f.valid.Load().(string) || r.Header.Get("Client-ID") != "cid" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			b, _ := io.ReadAll(r.Body)
			q := string(b)
			f.queries = append(f.queries, q)
			file := "search.json"
			if strings.Contains(q, "where id = 7001;") {
				file = "game_7001.json"
			} else if strings.Contains(q, "where id") {
				w.Write([]byte("[]"))
				return
			}
			data, _ := os.ReadFile("testdata/" + file)
			w.Write(data)
		default:
			http.NotFound(w, r)
		}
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
	log := slog.New(slog.DiscardHandler)
	s := New(provider.NewClient("igdb", "Butaca/test", provider.Limits{}, nil, log),
		provider.NewClient("twitch", "Butaca/test", provider.Limits{}, nil, log),
		&provider.State{DB: d}, "cid", "shh")
	s.Base, s.TokenURL = srv.URL+"/v4", srv.URL+"/token"
	return s, f
}

func TestSearchAndToken(t *testing.T) {
	s, f := fake(t)
	got, err := s.Search(t.Context(), "game", `Tide "breaker"`)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d results", len(got))
	}
	if g := got[0]; g.ID != "7001" || g.ReleaseDate != "2020-09-17" || g.Hint != "PC, Switch" || g.CoverURL != imageBase+"co1abc.jpg" {
		t.Errorf("first %+v", g)
	}
	if g := got[1]; g.Hint != "DOS" || g.CoverURL != "" {
		t.Errorf("second %+v", g)
	}
	if !strings.HasPrefix(f.queries[0], `search "Tide \"breaker\""; fields`) {
		t.Errorf("query %q", f.queries[0])
	}
	// The token is kept and reused.
	s.Search(t.Context(), "game", "other")
	if f.tokens.Load() != 1 {
		t.Errorf("%d token requests", f.tokens.Load())
	}
	// A token IGDB no longer accepts is renewed, and the query retried.
	f.valid.Store("revoked")
	if _, err := s.Search(t.Context(), "game", "third"); err != nil {
		t.Errorf("after renewal: %v", err)
	}
	if f.tokens.Load() != 2 {
		t.Errorf("%d token requests, want 2", f.tokens.Load())
	}
}

func TestFetch(t *testing.T) {
	s, _ := fake(t)
	w, err := s.Fetch(t.Context(), "game", "7001")
	if err != nil {
		t.Fatal(err)
	}
	if w.ExternalIDs["steam"] != "999001" || w.ExternalIDs["igdb"] != int64(7001) || w.ExternalIDs["igdb_collection"] != int64(300) {
		t.Errorf("ids %v", w.ExternalIDs)
	}
	if _, err := s.Fetch(t.Context(), "game", "1"); err != provider.ErrNotFound {
		t.Errorf("missing: %v", err)
	}
	if _, err := s.Fetch(t.Context(), "game", "1; fields *"); err == nil {
		t.Error("injection in id accepted")
	}
}
