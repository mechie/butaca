package itch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/storesync"
)

const token = "invented0token0for0tests0only00000000000"

// serve is an Account talking to h, with a clock that doesn't wait.
func serve(t *testing.T, h http.HandlerFunc) *Account {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := provider.NewClient("itch", "Butaca/test", provider.Limits{}, nil, slog.New(slog.DiscardHandler))
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return now }
	c.Sleep = func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }
	a := New(c)
	a.Base = srv.URL
	return a
}

// serveKeys is serve for an account without bundles: h answers for its keys.
func serveKeys(t *testing.T, h http.HandlerFunc) *Account {
	return serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/profile/owned-bundles" {
			answer(w, http.StatusOK, `{"bundle_keys":{}}`)
			return
		}
		h(w, r)
	})
}

func answer(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprint(w, body)
}

// itch answers as the real API does, from testdata.
func itch(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			answer(w, http.StatusForbidden, `{"errors":["invalid key"]}`)
			return
		}
		file := "testdata/profile.json"
		if r.URL.Path != "/profile" {
			list := map[string]string{"/profile/owned-keys": "owned_keys", "/bundles/77/bundle-games": "bundle_games"}[r.URL.Path]
			switch {
			case r.URL.String() == "/profile/owned-bundles":
				file = "testdata/owned_bundles.json"
			case list == "" || r.URL.Query().Get("per_page") != "500":
				t.Errorf("asked for %s", r.URL)
			default:
				file = "testdata/" + list + "_" + r.URL.Query().Get("page") + ".json"
			}
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Error(err)
		}
		answer(w, http.StatusOK, string(b))
	}
}

// page is a page of n keys to different games, counting up from first.
func page(first, n int) string {
	var b strings.Builder
	for i := first; i < first+n; i++ {
		if i > first {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":%d,"game_id":%d,"game":{"title":"Game %d","classification":"game"}}`, i, i, i)
	}
	return `{"owned_keys":[` + b.String() + `]}`
}

func TestGames(t *testing.T) {
	a := serve(t, itch(t))
	got, err := a.Games(t.Context(), token, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []storesync.Game{
		{ID: "880001", Name: "Lantern Drift", IGDBUIDs: []string{"880001"}, CoverURL: "https://img.itch.zone/invented/880001.png"},
		{ID: "880004", Name: "Moth & Ember", IGDBUIDs: []string{"880004"}, CoverURL: "https://img.itch.zone/invented/880004.gif"},
		{ID: "880008", Name: "Untagged", IGDBUIDs: []string{"880008"}},
		{ID: "880021", Name: "Paper Comet", IGDBUIDs: []string{"880021"}, CoverURL: "https://img.itch.zone/invented/880021.png", Bundled: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if a.Service() != "itch" {
		t.Errorf("service %q", a.Service())
	}
}

func TestGamesNone(t *testing.T) {
	for _, body := range []string{`{"owned_keys":[]}`, `{"owned_keys":{}}`, `{"owned_keys":{ }}`} {
		a := serveKeys(t, func(w http.ResponseWriter, _ *http.Request) { answer(w, http.StatusOK, body) })
		if got, err := a.Games(t.Context(), token, nil); err != nil || len(got) != 0 {
			t.Errorf("%s: %v, %v", body, got, err)
		}
	}
}

// A key that lacks what tells its game is an error, not a game less.
func TestIncompleteKeys(t *testing.T) {
	for name, key := range map[string]string{
		"no ID":      `{"game_id":2,"game":{"title":"B"}}`,
		"no game ID": `{"id":2,"game":{"title":"B"}}`,
		"no game":    `{"id":2,"game_id":2}`,
		"not a game": `{"id":2,"game_id":2,"game":"B"}`,
		"null":       `null`,
	} {
		t.Run(name, func(t *testing.T) {
			a := serveKeys(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("page") != "1" {
					answer(w, http.StatusOK, `{"owned_keys":[]}`)
					return
				}
				answer(w, http.StatusOK, `{"owned_keys":[{"id":1,"game_id":1,"game":{"title":"A"}},`+key+`]}`)
			})
			if got, err := a.Games(t.Context(), token, nil); err == nil || errors.Is(err, storesync.ErrSignedOut) {
				t.Errorf("%+v, %v", got, err)
			}
		})
	}
}

func TestIsGame(t *testing.T) {
	for c, want := range map[string]bool{
		"game": true, "": true, "tool": false, "assets": false, "game_mod": false, "physical_game": false,
		"soundtrack": false, "other": false, "comic": false, "book": false,
	} {
		if isGame(c) != want {
			t.Errorf("%q: %v", c, !want)
		}
	}
}

// A listing that breaks off is an error, never the part that came.
func TestGamesBrokenOff(t *testing.T) {
	for name, second := range map[string]struct {
		status int
		body   string
		is     error
	}{
		"outage":           {http.StatusInternalServerError, `{}`, nil},
		"busy":             {http.StatusServiceUnavailable, ``, nil},
		"key revoked":      {http.StatusForbidden, `{"errors":["invalid key"]}`, storesync.ErrSignedOut},
		"no token taken":   {http.StatusUnauthorized, `{"errors":["authentication required"]}`, nil},
		"gone":             {http.StatusNotFound, `{"errors":["invalid api endpoint"]}`, provider.ErrNotFound},
		"error with a 200": {http.StatusOK, `{"errors":["try later"],"owned_keys":[]}`, nil},
		"no list":          {http.StatusOK, `{"page":2,"per_page":500}`, nil},
		"null list":        {http.StatusOK, `{"owned_keys":null}`, nil},
		"list of another":  {http.StatusOK, `{"owned_keys":{"id":1}}`, nil},
		"cut short":        {http.StatusOK, `{"owned_keys":[{"id":3,`, nil},
		"web page":         {http.StatusOK, `<!DOCTYPE html>`, nil},
		"too long":         {http.StatusOK, `{"owned_keys":[],"x":"` + strings.Repeat("x", provider.MaxBodyBytes) + `"}`, provider.ErrTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			a := serveKeys(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("page") == "1" {
					answer(w, http.StatusOK, page(1, 2))
					return
				}
				answer(w, second.status, second.body)
			})
			got, err := a.Games(t.Context(), token, nil)
			if err == nil || got != nil {
				t.Fatalf("got %v, %v", got, err)
			}
			if second.is != nil && !errors.Is(err, second.is) {
				t.Errorf("got %v, want %v", err, second.is)
			}
			if second.is == nil && errors.Is(err, storesync.ErrSignedOut) {
				t.Errorf("signed the user out: %v", err)
			}
			if strings.Contains(err.Error(), token) {
				t.Errorf("error leaks the key: %v", err)
			}
		})
	}
}

func TestGamesOutagePasses(t *testing.T) {
	calls := 0
	a := serveKeys(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch {
		case calls == 2:
			answer(w, http.StatusBadGateway, "")
		case r.URL.Query().Get("page") == "1":
			answer(w, http.StatusOK, page(1, 2))
		default:
			answer(w, http.StatusOK, `{"owned_keys":{}}`)
		}
	})
	if got, err := a.Games(t.Context(), token, nil); err != nil || len(got) != 2 || calls != 3 {
		t.Errorf("%d games in %d calls, %v", len(got), calls, err)
	}
}

func TestGamesSamePage(t *testing.T) {
	calls := 0
	a := serveKeys(t, func(w http.ResponseWriter, _ *http.Request) { calls++; answer(w, http.StatusOK, page(1, 3)) })
	if got, err := a.Games(t.Context(), token, nil); err == nil || got != nil || calls != 2 {
		t.Errorf("%v, %v after %d calls", got, err, calls)
	}
}

func TestGamesEndless(t *testing.T) {
	calls, last := 0, maxPages
	a := serveKeys(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls >= last {
			answer(w, http.StatusOK, `{"owned_keys":[]}`)
			return
		}
		answer(w, http.StatusOK, page(calls, 1))
	})
	if got, err := a.Games(t.Context(), token, nil); err != nil || len(got) != maxPages-1 {
		t.Errorf("up to the limit: %d games, %v", len(got), err)
	}
	calls, last = 0, maxPages+1
	if got, err := a.Games(t.Context(), token, nil); err == nil || got != nil || calls != maxPages {
		t.Errorf("past the limit: %d games, %v after %d calls", len(got), err, calls)
	}
}

// TestBundles: a bundle's games come after the keys', each game once, and a
// bundle that breaks off fails the list.
func TestBundles(t *testing.T) {
	for name, tc := range map[string]struct {
		bundles, games string // their first pages
		want           string // "!" fails
	}{
		"claimed too":        {`{"id":1,"bundle_id":5}`, `{"game_id":1,"game":{"title":"A"}},{"game_id":9,"game":{"title":"B"}}`, "1 9+"},
		"opened twice":       {`{"id":1,"bundle_id":5},{"id":2,"bundle_id":5}`, `{"game_id":9,"game":{"title":"B"}}`, "1 9+"},
		"in two bundles":     {`{"id":1,"bundle_id":5},{"id":2,"bundle_id":6}`, `{"game_id":9,"game":{"title":"B"}}`, "1 9+"},
		"not a game":         {`{"id":1,"bundle_id":5}`, `{"game_id":9,"game":{"title":"B","classification":"physical_game"}}`, "1"},
		"bundle without ID":  {`{"id":1}`, ``, "!"},
		"game without ID":    {`{"id":1,"bundle_id":5}`, `{"game":{"title":"B"}}`, "!"},
		"game without more":  {`{"id":1,"bundle_id":5}`, `{"game_id":9}`, "!"},
		"bundles refused":    {`refused`, ``, "!"},
		"games answer fails": {`{"id":1,"bundle_id":404}`, ``, "!"},
		"games are refused":  {`{"id":1,"bundle_id":403}`, ``, "!"},
		"bundles fail":       {`{"id":`, ``, "!"},
	} {
		t.Run(name, func(t *testing.T) {
			asked := map[string]int{}
			a := serve(t, func(w http.ResponseWriter, r *http.Request) {
				asked[r.URL.String()]++
				first := r.URL.Query().Get("page") == "1"
				rows := func(field, rows string) {
					if !first {
						rows = ""
					}
					answer(w, http.StatusOK, `{"`+field+`":[`+rows+`]}`)
				}
				switch r.URL.Path {
				case "/profile/owned-keys":
					rows("owned_keys", `{"id":1,"game_id":1,"game":{"title":"A"}}`)
				case "/profile/owned-bundles":
					if tc.bundles == "refused" {
						answer(w, http.StatusForbidden, `{"errors":["no longer here"]}`)
						return
					}
					answer(w, http.StatusOK, `{"bundle_keys":[`+tc.bundles+`]}`)
				case "/bundles/5/bundle-games", "/bundles/6/bundle-games":
					rows("bundle_games", tc.games)
				case "/bundles/0/bundle-games":
					t.Error("asked for a bundle without an ID")
				case "/bundles/403/bundle-games":
					answer(w, http.StatusForbidden, `{"errors":["not yours"]}`)
				default:
					answer(w, http.StatusNotFound, `{"errors":["no such bundle"]}`)
				}
			})
			list, err := a.Games(t.Context(), token, nil)
			var got []string
			for _, g := range list {
				id := g.ID
				if g.Bundled {
					id += "+"
				}
				got = append(got, id)
			}
			if err != nil {
				got = append(got, "!")
			}
			if s := strings.Join(got, " "); s != tc.want || errors.Is(err, storesync.ErrSignedOut) {
				t.Errorf("got %q, want %q (%v)", s, tc.want, err)
			}
			for u, n := range asked {
				if n > 1 && err == nil {
					t.Errorf("asked %d times for %s", n, u)
				}
			}
		})
	}
}

// Cloudflare turning the server away says nothing about the token.
func TestChallenge(t *testing.T) {
	a := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=UTF-8")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, "<title>Just a moment...</title>")
	})
	if _, err := a.Games(t.Context(), token, nil); !errors.Is(err, provider.ErrRefused) || errors.Is(err, storesync.ErrSignedOut) {
		t.Errorf("games: %v", err)
	}
	if _, err := a.SignedIn(t.Context(), "c0de", "ver"); !errors.Is(err, provider.ErrRefused) || errors.Is(err, storesync.ErrInput) {
		t.Errorf("signing in: %v", err)
	}
}

// One user's revoked token doesn't stop the others' syncs.
func TestBadTokensDontParkTheProvider(t *testing.T) {
	a := serve(t, itch(t))
	for range 10 {
		if _, err := a.Games(t.Context(), "revoked", nil); !errors.Is(err, storesync.ErrSignedOut) {
			t.Fatal(err)
		}
	}
	if _, err := a.Games(t.Context(), token, nil); err != nil {
		t.Error(err)
	}
}

func TestUnreachable(t *testing.T) {
	a := serve(t, nil)
	a.Base = "http://127.0.0.1:0"
	if _, err := a.Games(t.Context(), token, nil); err == nil || errors.Is(err, storesync.ErrSignedOut) || strings.Contains(err.Error(), token) {
		t.Errorf("got %v", err)
	}
}

func TestCoverHost(t *testing.T) {
	if !slices.Contains(registry.StoreCoverHosts, CoverHost) {
		t.Errorf("covers from %s are refused", CoverHost)
	}
}

func TestLimits(t *testing.T) {
	if Limits.Interval != 2*time.Second || Limits.MaxInFlight != 1 {
		t.Errorf("%+v", Limits)
	}
}

func TestSignIn(t *testing.T) {
	to, err := url.Parse((&Account{}).SignInURL("https://butaca.example.ts.net:8443", "a.1.b", "chal"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := url.ParseQuery(to.Fragment)
	want := url.Values{"service": {"itch"}, "to": {"https://butaca.example.ts.net:8443"}, "client_id": {ClientID}, "state": {"a.1.b"}, "code_challenge": {"chal"}}
	if err != nil || to.RawQuery != "" || to.Host+to.Path != "butaca.sal.cat/landing/connect/" || !reflect.DeepEqual(got, want) {
		t.Errorf("signs in at %s", to)
	}

	api := itch(t)
	a := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/token" {
			api(w, r)
			return
		}
		_ = r.ParseForm()
		want := url.Values{"grant_type": {"authorization_code"}, "code": {"c0de"}, "code_verifier": {"ver"}, "redirect_uri": {"https://butaca.sal.cat/landing/connect/"}, "client_id": {ClientID}}
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "" || !reflect.DeepEqual(r.PostForm, want) {
			answer(w, http.StatusBadRequest, `{"error":"invalid_grant"}`)
			return
		}
		answer(w, http.StatusOK, `{"access_token":"`+token+`","token_type":"bearer","scope":"profile:me profile:owned"}`)
	})
	if got, err := a.SignedIn(t.Context(), "c0de", "ver"); err != nil || got != (storesync.Credentials{Name: "alex-example", Secret: token}) {
		t.Errorf("signed in: %+v, %v", got, err)
	}
	if got, err := a.SignedIn(t.Context(), "used", "ver"); !errors.Is(err, storesync.ErrInput) || got != (storesync.Credentials{}) {
		t.Errorf("a code used before: %+v, %v", got, err)
	}
	for _, body := range []string{`{}`, `{"errors":["no"]}`, `<html>`} {
		a := serve(t, func(w http.ResponseWriter, r *http.Request) { answer(w, http.StatusOK, body) })
		if got, err := a.SignedIn(t.Context(), "c0de", "ver"); err == nil || errors.Is(err, storesync.ErrInput) || got != (storesync.Credentials{}) {
			t.Errorf("%s: %+v, %v", body, got, err)
		}
	}
}

// signsIn is an Account whose sign-in gives token, and whose profile is
// answered by h.
func signsIn(t *testing.T, h http.HandlerFunc) *Account {
	return serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			answer(w, http.StatusOK, `{"access_token":"`+token+`"}`)
			return
		}
		h(w, r)
	})
}

func TestSignedInNames(t *testing.T) {
	for body, want := range map[string]string{
		`{"user":{"username":"alex-example","display_name":"Alex"}}`: "alex-example",
		`{"user":{"display_name":"Alex"}}`:                           "",
		`{}`:                                                         "",
	} {
		a := signsIn(t, func(w http.ResponseWriter, _ *http.Request) { answer(w, http.StatusOK, body) })
		got, err := a.SignedIn(t.Context(), "c0de", "ver")
		if got.Name != want || (err == nil) != (want != "") {
			t.Errorf("%s: %+v, %v", body, got, err)
		}
	}
}

func TestSignedInRefused(t *testing.T) {
	a := signsIn(t, func(w http.ResponseWriter, _ *http.Request) { answer(w, http.StatusForbidden, `{"errors":["no"]}`) })
	if got, err := a.SignedIn(t.Context(), "c0de", "ver"); !errors.Is(err, storesync.ErrInput) || errors.Is(err, storesync.ErrSignedOut) || got != (storesync.Credentials{}) {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestEnd(t *testing.T) {
	var form url.Values
	a := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if r.Method != http.MethodPost || r.URL.Path != "/oauth/revoke" || r.Header.Get("Authorization") != "" {
			t.Errorf("asked for %s %s as %q", r.Method, r.URL, r.Header.Get("Authorization"))
		}
		form = r.PostForm
		answer(w, http.StatusOK, `{}`)
	})
	if err := a.End(t.Context(), token); err != nil {
		t.Fatal(err)
	}
	if want := (url.Values{"token": {token}, "client_id": {ClientID}}); !reflect.DeepEqual(form, want) {
		t.Errorf("sent %v, want %v", form, want)
	}
	for _, tc := range []struct {
		status int
		body   string
	}{{http.StatusBadRequest, `{"error":"invalid_client"}`}, {http.StatusOK, `{"errors":["try later"]}`}, {http.StatusBadGateway, ``}} {
		a := serve(t, func(w http.ResponseWriter, _ *http.Request) { answer(w, tc.status, tc.body) })
		if err := a.End(t.Context(), token); err == nil || strings.Contains(err.Error(), token) {
			t.Errorf("HTTP %d %s: %v", tc.status, tc.body, err)
		}
	}
}
