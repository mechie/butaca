package igdb

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	_ "github.com/mechie/butaca/internal/provider/providertest" // a test's server closing breaks no other's request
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
			if strings.Contains(q, "where id =") && !strings.Contains(q, "genres.name,themes.name") {
				t.Errorf("a fetch without genres and themes: %s", q)
			}
			if strings.Contains(q, "where id = 7001;") {
				file = "game_7001.json"
			} else if strings.Contains(q, "where id") {
				w.Write([]byte("[]"))
				return
			}
			data, err := os.ReadFile("testdata/" + file)
			if err != nil {
				t.Error(err)
			}
			w.Write(data)
		case "/v4/external_games":
			if r.Header.Get("Authorization") != "Bearer "+f.valid.Load().(string) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			b, _ := io.ReadAll(r.Body)
			f.queries = append(f.queries, string(b))
			data, err := os.ReadFile("testdata/external_games.json")
			if err != nil {
				t.Error(err)
			}
			w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	d := dbtest.Migrated(t)
	log := slog.New(slog.DiscardHandler)
	s := New(provider.NewClient("igdb", "Butaca/test", provider.Limits{}, nil, log),
		provider.NewClient("twitch", "Butaca/test", provider.Limits{}, nil, log),
		&provider.State{DB: d}, "cid", "shh")
	s.Base, s.TokenURL = srv.URL+"/v4", srv.URL+"/token"
	return s, f
}

func TestSearchAndToken(t *testing.T) {
	t.Parallel()
	s, f := fake(t)
	got, err := s.Search(t.Context(), "game", `Tide "breaker"`)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d results", len(got))
	}
	if g := got[0]; g.ID != "7001" || g.ReleaseDate != "2020-09-17" || g.Hint != "PC, Switch" || g.CoverURL != imageBase+"co1abc.jpg" ||
		g.URL != "https://www.igdb.com/games/tidebreaker" {
		t.Errorf("first %+v", g)
	}
	if g := got[1]; g.Hint != "DOS" || g.CoverURL != "" || g.URL != "" {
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
	t.Parallel()
	s, _ := fake(t)
	w, err := s.Fetch(t.Context(), "game", "7001")
	if err != nil {
		t.Fatal(err)
	}
	if w.ExternalIDs["steam"] != "999001" || w.ExternalIDs["igdb"] != int64(7001) || w.ExternalIDs["igdb_collection"] != int64(300) || w.ExternalIDs["igdb_url"] == nil {
		t.Errorf("ids %v", w.ExternalIDs)
	}
	if got := Describe(w.Raw); got == "" || got != w.Overview {
		t.Errorf("Describe: %q, want %q", got, w.Overview)
	}
	if _, err := s.Fetch(t.Context(), "game", "1"); err != provider.ErrNotFound {
		t.Errorf("missing: %v", err)
	}
	if _, err := s.Fetch(t.Context(), "game", "1; fields *"); err == nil {
		t.Error("injection in id accepted")
	}
}

func TestSteamGames(t *testing.T) {
	t.Parallel()
	s, f := fake(t)
	apps := make([]int64, 0, 501)
	for i := range int64(501) {
		apps = append(apps, 999001+i)
	}
	got, err := s.SteamGames(t.Context(), apps)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[999001] != (SteamGame{ID: 7001, Name: "Clockwork Kelp", Release: "2027", Quarter: 2, CoverURL: imageBase + "co1abc.jpg"}) || got[999004].ID != 7001 || got[999002] != (SteamGame{ID: 7002}) {
		t.Errorf("mapped %v", got)
	}
	// 501 apps take two requests of at most 500, Steam's uids quoted.
	if len(f.queries) != 2 {
		t.Fatalf("%d queries", len(f.queries))
	}
	if q := f.queries[0]; !strings.HasPrefix(q, `fields uid,game.id,game.name,game.first_release_date,game.release_dates.date,game.release_dates.date_format,game.release_dates.platform,game.release_dates.status,game.cover.image_id; where external_game_source = 1 & uid = ("999001","999002",`) ||
		strings.Count(q, `,"`) != 499 || !strings.HasSuffix(q, "); sort id asc; limit 500;") {
		t.Errorf("first query %.120q…", q)
	}
	if q := f.queries[1]; !strings.Contains(q, `uid = ("999501")`) {
		t.Errorf("second query %q", q)
	}
}

func TestReleaseDate(t *testing.T) {
	t.Parallel()
	// 1814313600 is 2027-06-30 and 1830211200 is 2027-12-31.
	for _, c := range []struct {
		name, json string
		want       fuzzy.Date
	}{
		{"none", `{}`, ""},
		{"no formats sent", `{"first_release_date":1830211200}`, "2027-12-31"},
		{"a day", `{"first_release_date":1830211200,"release_dates":[{"date":1830211200,"date_format":0}]}`, "2027-12-31"},
		{"a month", `{"first_release_date":1814313600,"release_dates":[{"date":1814313600,"date_format":1}]}`, "2027-06"},
		{"a year", `{"first_release_date":1830211200,"release_dates":[{"date":1830211200,"date_format":2}]}`, "2027"},
		{"the first quarter", `{"first_release_date":1814313600,"release_dates":[{"date":1814313600,"date_format":3}]}`, "2027"},
		{"the last quarter", `{"first_release_date":1830211200,"release_dates":[{"date":1830211200,"date_format":6}]}`, "2027"},
		{"to be decided", `{"first_release_date":1830211200,"release_dates":[{"date":1830211200,"date_format":7}]}`, ""},
		{"a quarter and a year", `{"first_release_date":1830211200,"release_dates":[{"date":1830211200,"date_format":2},{"date":1830211200,"date_format":6}]}`, "2027"},
		{"the most precise platform", `{"first_release_date":1830211200,"release_dates":[{"date":1830211200,"date_format":2},{"date":1830211200,"date_format":0},{"date":1830211200,"date_format":6}]}`, "2027-12-31"},
		{"another platform later", `{"first_release_date":1814313600,"release_dates":[{"date":1830211200,"date_format":0},{"date_format":7},{"date":1814313600,"date_format":4}]}`, "2027"},
	} {
		var g game
		if err := json.Unmarshal([]byte(c.json), &g); err != nil {
			t.Fatal(err)
		}
		if got := g.candidate().ReleaseDate; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A Steam game is out when it's out on PC (platform 6).
func TestPCReleaseDate(t *testing.T) {
	t.Parallel()
	// 1600000000 is 2020-09-13, 1700000000 2023-11-14, 1814313600 2027-06-30 and 1830211200 2027-12-31.
	for _, c := range []struct {
		name, json string
		want       fuzzy.Date
		quarter    int
	}{
		{"a console first", `{"first_release_date":1600000000,"release_dates":[{"date":1600000000,"date_format":0,"platform":130},{"date":1814313600,"date_format":4,"platform":6,"status":6}]}`, "2027", 2},
		{"no date on PC", `{"first_release_date":1600000000,"release_dates":[{"date":1600000000,"platform":130},{"date_format":7,"platform":6}]}`, "", 0},
		{"one region undated", `{"release_dates":[{"date":1700000000,"platform":6},{"date_format":7,"platform":6}]}`, "2023-11-14", 0},
		{"no releases", `{"first_release_date":1600000000}`, "", 0},
		{"early access, then in full", `{"first_release_date":1700000000,"release_dates":[{"date":1600000000,"platform":6,"status":3},{"date":1700000000,"platform":6,"status":6}]}`, "2023-11-14", 0},
		{"early access, after a console", `{"first_release_date":1600000000,"release_dates":[{"date":1814313600,"platform":6,"status":6},{"date":1700000000,"platform":6,"status":3},{"date":1600000000,"platform":130}]}`, "2023-11-14", 0},
		{"tests and cancelled ones don't count", `{"first_release_date":1500000000,"release_dates":[{"date":1500000000,"platform":6,"status":2},{"date":1600000000,"platform":6,"status":1},{"date":1600000000,"platform":6,"status":4},{"date":1600000000,"platform":6,"status":5},{"date":1700000000,"platform":6}]}`, "2023-11-14", 0},
		{"another platform's precision", `{"first_release_date":1830211200,"release_dates":[{"date":1830211200,"date_format":0,"platform":130},{"date":1830211200,"date_format":2,"platform":6},{"date":1830211200,"date_format":6,"platform":6}]}`, "2027", 4},
	} {
		var g game
		if err := json.Unmarshal([]byte(c.json), &g); err != nil {
			t.Fatal(err)
		}
		if got, quarter := g.pcReleaseDate(); got != c.want || quarter != c.quarter {
			t.Errorf("%s: %q, quarter %d; want %q, %d", c.name, got, quarter, c.want, c.quarter)
		}
	}
}

func TestReleaseQuarter(t *testing.T) {
	t.Parallel()
	for format, want := range []int{0, 0, 0, 1, 2, 3, 4, 0} {
		var g game
		if err := json.Unmarshal(fmt.Appendf(nil, `{"first_release_date":1830211200,"release_dates":[{"date":1830211200,"date_format":%d}]}`, format), &g); err != nil {
			t.Fatal(err)
		}
		if _, got := g.releaseDate(); got != want {
			t.Errorf("format %d: quarter %d, want %d", format, got, want)
		}
	}
}
