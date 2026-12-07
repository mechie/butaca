package igdb

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/provider"
)

func TestResolve(t *testing.T) {
	t.Parallel()
	s, f := fake(t)
	var queries []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+f.valid.Load().(string) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		q := string(b)
		queries = append(queries, r.URL.Path+" "+q)
		switch {
		case r.URL.Path == "/v4/games" && strings.Contains(q, `where slug = "tidebreaker";`):
			w.Write([]byte(`[{"id":7001}]`))
		case r.URL.Path == "/v4/external_games" && strings.Contains(q, `uid = "999001";`):
			w.Write([]byte(`[{"id":11,"game":7001}]`))
		default:
			w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(api.Close)
	s.Base = api.URL + "/v4"

	for _, c := range [][2]string{{provider.RefSlug, "tidebreaker"}, {provider.RefSteam, "999001"}} {
		typ, id, err := s.Resolve(t.Context(), c[0], c[1])
		if err != nil || typ != "game" || id != "7001" {
			t.Errorf("%v: %s %s %v", c, typ, id, err)
		}
	}
	if want := "/v4/external_games fields game; where external_game_source = 1 & uid = \"999001\"; limit 1;"; queries[1] != want {
		t.Errorf("Steam query %q", queries[1])
	}
	for _, c := range [][2]string{{provider.RefSlug, "nothing-here"}, {provider.RefSteam, "5"}} {
		if _, _, err := s.Resolve(t.Context(), c[0], c[1]); err != provider.ErrNotFound {
			t.Errorf("%v: %v", c, err)
		}
	}
	for _, c := range [][2]string{{provider.RefSlug, `x"; fields *`}, {provider.RefSteam, "12 | 1"}, {provider.RefIMDb, "tt1"}} {
		if _, _, err := s.Resolve(t.Context(), c[0], c[1]); err == nil || err == provider.ErrNotFound {
			t.Errorf("%v accepted: %v", c, err)
		}
	}
}
