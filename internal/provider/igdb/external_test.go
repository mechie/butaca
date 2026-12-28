package igdb

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// answering is a source whose API answers each query with answer's JSON,
// and the queries it was sent.
func answering(t *testing.T, answer func(endpoint, q string) string) (*Source, *[]string) {
	t.Helper()
	s, f := fake(t)
	var queries []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+f.valid.Load().(string) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		queries = append(queries, string(b))
		body := answer(strings.TrimPrefix(r.URL.Path, "/v4/"), string(b))
		if body == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(api.Close)
	s.Base = api.URL + "/v4"
	return s, &queries
}

func TestStoreGames(t *testing.T) {
	t.Parallel()
	s, queries := answering(t, func(endpoint, _ string) string {
		if endpoint != "external_games" {
			t.Errorf("asked %s", endpoint)
		}
		return `[{"uid":"u1","game":{"id":7001,"cover":{"image_id":"co1"}}},
			{"uid":"u2","game":{"id":7002,"cover":{"image_id":"co2"},"version_parent":{"id":7001,"cover":{"image_id":"co1"}}}},
			{"uid":"u3","game":{"id":7003}},{"uid":"u3","game":{"id":7004}},
			{"uid":"u4","game":{"id":7005}},{"uid":"u4","game":{"id":7005}},
			{"uid":"u5"}]`
	})
	uids := make([]string, 251)
	for i := range uids {
		uids[i] = fmt.Sprintf("x%d", i)
	}
	uids[0] = `a"b`
	got, err := s.StoreGames(t.Context(), StoreSources["gog"], uids)
	want := map[string]StoreGame{"u1": {ID: 7001, CoverURL: imageBase + "co1.jpg"}, "u2": {ID: 7001, CoverURL: imageBase + "co1.jpg"}, "u4": {ID: 7005}}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("found %v, %v", got, err)
	}
	if len(*queries) != 2 || !strings.HasPrefix((*queries)[0], "fields uid,game.id,"+storeFields("game.")+",game.version_parent.id,"+storeFields("game.version_parent.")+`; where external_game_source = 5 & uid = ("a\"b","x1",`) ||
		!strings.HasSuffix((*queries)[1], `uid = ("x250"); sort id asc; limit 500;`) {
		t.Errorf("asked %.200q", *queries)
	}
	if got, err := s.StoreGames(t.Context(), 5, nil); err != nil || len(got) != 0 || len(*queries) != 2 {
		t.Errorf("nothing to ask: %v, %v", got, err)
	}
}

// An ID's rows may be on two pages, and one page alone would make it one
// game's.
func TestStoreGamesPages(t *testing.T) {
	t.Parallel()
	s, queries := answering(t, func(_, q string) string {
		full := strings.Repeat(`,{"uid":"u3","game":{"id":7004}}`, 499) + `]`
		_, page, _ := strings.Cut(q, " sort id asc; limit 500;")
		switch {
		case !strings.HasPrefix(q, "fields "):
		case page == "":
			return `[{"uid":"u1","game":{"id":7001}}` + full
		case page == " offset 500;":
			return `[{"uid":"u1","game":{"id":7002}}` + full
		case page == " offset 1000;":
			return `[{"uid":"u2","game":{"id":7003}}]`
		}
		return `[]`
	})
	got, err := s.StoreGames(t.Context(), 5, []string{"u1", "u2", "u3"})
	if err != nil || !maps.Equal(got, map[string]StoreGame{"u2": {ID: 7003}, "u3": {ID: 7004}}) || len(*queries) != 3 {
		t.Errorf("found %v, %v in %d queries", got, err, len(*queries))
	}
}

func TestGamesByID(t *testing.T) {
	t.Parallel()
	s, queries := answering(t, func(_, _ string) string {
		return `[{"id":7001,"cover":{"image_id":"co1"}},{"id":7002,"release_dates":[{"date":1814313600,"date_format":4,"platform":6}]}]`
	})
	got, err := s.GamesByID(t.Context(), []int64{7001, 7002, 7003})
	if err != nil || !maps.Equal(got, map[int64]StoreGame{7001: {ID: 7001, CoverURL: imageBase + "co1.jpg"}, 7002: {ID: 7002, Release: "2027", Quarter: 2}}) {
		t.Errorf("games %v, %v", got, err)
	}
	if len(*queries) != 1 || (*queries)[0] != "fields "+storeFields("")+"; where id = (7001,7002,7003); limit 500;" {
		t.Errorf("asked %q", *queries)
	}
}

func TestGamesByTitle(t *testing.T) {
	t.Parallel()
	const pc = `"platforms":[6]`
	for _, c := range []struct {
		name, title, rows string
		source            int
		want              int64
	}{
		{"the same title", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp",` + pc + `}`, 0, 1},
		{"case, marks, punctuation and numerals", "CLOCKWORK™ Kelp - Part 2", `{"id":1,"name":"Clockwork Kelp: Part II",` + pc + `}`, 0, 1},
		{"another title", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp 2",` + pc + `}`, 0, 0},
		{"a leading article", "The Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp",` + pc + `}`, 0, 0},
		{"a soundtrack", "Clockwork Kelp Soundtrack", `{"id":1,"name":"Clockwork Kelp",` + pc + `}`, 0, 0},
		{"two games", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp",` + pc + `},{"id":2,"name":"Clockwork Kelp",` + pc + `}`, 0, 0},
		{"two, one for a console", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp",` + pc + `},{"id":2,"name":"Clockwork Kelp","platforms":[19]}`, 0, 1},
		{"two, one on platforms unknown", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp",` + pc + `},{"id":2,"name":"Clockwork Kelp"}`, 0, 0},
		{"DLC", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp","game_type":1,` + pc + `}`, 0, 0},
		{"DLC beside its game", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp","game_type":1,` + pc + `},{"id":2,"name":"Clockwork Kelp","game_type":9,` + pc + `}`, 0, 2},
		{"an edition", "Clockwork Kelp Deluxe", `{"id":1,"name":"Clockwork Kelp Deluxe",` + pc + `,"version_parent":{"id":2}}`, 0, 2},
		{"an edition by its game's title", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp",` + pc + `,"version_parent":{"id":2}},{"id":2,"name":"Clockwork Kelp",` + pc + `}`, 0, 2},
		{"a port beside its game", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp",` + pc + `},{"id":2,"name":"Clockwork Kelp","game_type":11,"parent_game":1,` + pc + `}`, 0, 1},
		{"a port of another game", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp",` + pc + `},{"id":2,"name":"Clockwork Kelp","game_type":11,"parent_game":3,` + pc + `}`, 0, 0},
		{"a port alone", "Clockwork Kelp", `{"id":2,"name":"Clockwork Kelp","game_type":11,"parent_game":1,` + pc + `}`, 0, 2},
		{"two listed there", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp","external_games":[{"external_game_source":26}]},{"id":2,"name":"Clockwork Kelp","external_games":[{"external_game_source":26}]}`, 26, 0},
		{"two, none listed there", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp"},{"id":2,"name":"Clockwork Kelp","external_games":[{"external_game_source":1}]}`, 26, 0},
		{"not listed at the store", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp",` + pc + `,"external_games":[{"external_game_source":1}]}`, 26, 1},
		{"one of two listed there", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp"},{"id":2,"name":"Clockwork Kelp","external_games":[{"external_game_source":1},{"external_game_source":26}]}`, 26, 2},
		{"no ID", "Clockwork Kelp", `{"name":"Clockwork Kelp"}`, 0, 0},
		{"as many as fit", "Clockwork Kelp", `{"id":1,"name":"Clockwork Kelp"}` + strings.Repeat(`,{"id":2,"name":"Other"}`, 499), 0, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, _ := answering(t, func(_, _ string) string { return "[" + c.rows + "]" })
			got, err := s.GamesByTitle(t.Context(), []string{c.title}, c.source)
			if err != nil || got[c.title].ID != c.want || c.want == 0 && len(got) != 0 {
				t.Errorf("found %v, %v; want %d", got, err, c.want)
			}
		})
	}
}

func TestGamesByTitleQuery(t *testing.T) {
	t.Parallel()
	bad := false
	s, queries := answering(t, func(_, _ string) string {
		if bad {
			return ""
		}
		return `[{"id":1,"name":"Kite 3","cover":{"image_id":"co1"}}]`
	})
	got, err := s.GamesByTitle(t.Context(), []string{"Kite®  III", "Kite 3", "???"}, 0)
	if err != nil || len(got) != 2 || got["Kite 3"] != got["Kite®  III"] || got["Kite 3"].CoverURL != imageBase+"co1.jpg" {
		t.Errorf("found %v, %v", got, err)
	}
	if want := `fields name,game_type,platforms,parent_game,` + storeFields("") + `,version_parent.id,` + storeFields("version_parent.") + `,external_games.external_game_source; where slug = (` +
		`"kite-3","kite-3--1","kite-3--2","kite-3--3","kite-iii","kite-iii--1","kite-iii--2","kite-iii--3","kite-3","kite-3--1","kite-3--2","kite-3--3","kite-iii","kite-iii--1","kite-iii--2","kite-iii--3")` +
		` | name ~ "Kite III" | name ~ "Kite 3"; limit 500;`; len(*queries) != 1 || (*queries)[0] != want {
		t.Errorf("asked %q\nwant %q", *queries, want)
	}
	if got, err := s.GamesByTitle(t.Context(), []string{"!!"}, 26); err != nil || len(got) != 0 || len(*queries) != 1 {
		t.Errorf("a title of nothing: %v, %v", got, err)
	}
	names := make([]string, 51)
	for i := range names {
		names[i] = fmt.Sprintf("Kite %d", i+30)
	}
	if _, err := s.GamesByTitle(t.Context(), names, 0); err != nil || len(*queries) != 3 || !strings.HasSuffix((*queries)[2], `"kite-80--3") | name ~ "Kite 80"; limit 500;`) {
		t.Errorf("asked %d, %v", len(*queries), err)
	}
	bad = true
	if _, err := s.GamesByTitle(t.Context(), names, 0); err == nil {
		t.Error("a refused query wasn't an error")
	}
}
