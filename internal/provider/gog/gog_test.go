package gog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
	_ "github.com/mechie/butaca/internal/provider/providertest" // a test's server closing breaks no other's request
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/storesync"
)

const player = "example-player"

// serve answers page n of the player's games with pages(n), and counts the
// requests.
func serve(t *testing.T, pages func(n int) (status int, body string)) (*API, *int) {
	t.Helper()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.Header.Get("Accept"); got != "application/hal+json, application/json" {
			t.Errorf("Accept = %q", got)
		}
		if r.URL.Path != "/u/"+player+"/games/stats" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var n int
		if _, err := fmt.Sscan(r.URL.Query().Get("page"), &n); err != nil {
			t.Errorf("page = %q", r.URL.Query().Get("page"))
		}
		status, body := pages(n)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := provider.NewClient("gog", "butaca-test", provider.Limits{MaxInFlight: 1}, nil, slog.New(slog.DiscardHandler))
	c.Sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	// A clock that jumps a minute a look, so that backoff never waits.
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { now = now.Add(time.Minute); return now }
	a := New(c)
	a.Base = srv.URL
	return a, &calls
}

func fixtures(t *testing.T) func(int) (int, string) {
	return func(n int) (int, string) {
		body, err := os.ReadFile(fmt.Sprintf("testdata/page%d.json", n)) // #nosec G304 -- a test's own fixture
		if err != nil {
			t.Errorf("asked for page %d", n)
			return http.StatusNotFound, ""
		}
		return http.StatusOK, string(body)
	}
}

func listing(n, pages, total int, ids ...int) string {
	items := make([]string, len(ids))
	for i, id := range ids {
		items[i] = fmt.Sprintf(`{"game":{"id":"%d","title":"Game %d"},"stats":[]}`, id, id)
	}
	return fmt.Sprintf(`{"page":%d,"pages":%d,"total":%d,"_embedded":{"items":[%s]}}`, n, pages, total, strings.Join(items, ","))
}

// cover is a fixture image's cover, by the eight digits its name repeats.
func cover(part string) string {
	return "https://" + CoverHost + "/" + strings.Repeat(part, 8) + "_glx_vertical_cover.jpg"
}

func games(t *testing.T, a *API) ([]storesync.Game, error) {
	t.Helper()
	return a.Games(t.Context(), player, func(string) error {
		t.Error("a name was renewed")
		return nil
	})
}

func TestGames(t *testing.T) {
	a, calls := serve(t, fixtures(t))
	got, err := games(t, a)
	if err != nil {
		t.Fatal(err)
	}
	want := []storesync.Game{
		{ID: "1000000001", Name: "Lantern Hollow", IGDBUIDs: []string{"1000000001"}, CoverURL: cover("00000001")},
		{ID: "1", Name: "Old Harbour Classic", IGDBUIDs: []string{"1"}, CoverURL: cover("00000002")},
		{ID: "1000000005", Name: "Tin Orchard", Minutes: 1720, LastPlayed: time.Date(2025, time.December, 17, 15, 19, 11, 0, time.UTC), IGDBUIDs: []string{"1000000005"}, CoverURL: cover("00000005")},
		{ID: "1000000006", Name: "GOG Product 1000000006", IGDBUIDs: []string{"1000000006"}},
		{ID: "1000000007", Name: "Soundtrack Shop Simulator", Minutes: 3, IGDBUIDs: []string{"1000000007"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if *calls != 2 {
		t.Errorf("%d requests, want 2", *calls)
	}
}

func TestGamesNone(t *testing.T) {
	for _, pages := range []int{0, 1} {
		a, _ := serve(t, func(int) (int, string) { return http.StatusOK, listing(1, pages, 0) })
		if got, err := games(t, a); err != nil || len(got) != 0 {
			t.Errorf("%d pages: got %v, %v", pages, got, err)
		}
	}
}

func TestGamesLargest(t *testing.T) {
	a, calls := serve(t, func(n int) (int, string) { return http.StatusOK, listing(n, maxPages, maxPages, n) })
	if got, err := games(t, a); err != nil || len(got) != maxPages || *calls != maxPages {
		t.Errorf("got %d games in %d requests, %v", len(got), *calls, err)
	}
}

func TestGamesRepeatedOnOnePage(t *testing.T) {
	a, _ := serve(t, func(int) (int, string) { return http.StatusOK, listing(1, 1, 2, 7, 7) })
	if got, err := games(t, a); err != nil || len(got) != 1 {
		t.Errorf("got %v, %v", got, err)
	}
}

// A list that can't be whole is an error, never a shorter list.
func TestGamesBroken(t *testing.T) {
	ok := func(body string) func() (int, string) { return func() (int, string) { return http.StatusOK, body } }
	fails := func(status int) func() (int, string) { return func() (int, string) { return status, "" } }
	for name, tc := range map[string]struct {
		pages []func() (int, string)
		calls int
	}{
		"a page repeated under its number": {[]func() (int, string){ok(listing(1, 3, 6, 1, 2)), ok(listing(2, 3, 6, 1, 2))}, 2},
		"the last page again":              {[]func() (int, string){ok(listing(1, 3, 6, 1, 2)), ok(listing(1, 3, 6, 1, 2))}, 2},
		"a game moved between pages":       {[]func() (int, string){ok(listing(1, 2, 4, 1, 2)), ok(listing(2, 2, 4, 2, 3))}, 2},
		"a page more":                      {[]func() (int, string){ok(listing(1, 2, 4, 1, 2)), ok(listing(2, 3, 4, 3, 4))}, 2},
		"a game more":                      {[]func() (int, string){ok(listing(1, 2, 4, 1, 2)), ok(listing(2, 2, 5, 3, 4))}, 2},
		"endless":                          {[]func() (int, string){ok(listing(1, maxPages+1, 4, 1, 2))}, 1},
		"no count of pages":                {[]func() (int, string){ok(`{"page":1,"total":120,"_embedded":{"items":[{"game":{"id":"1","title":"One"}}]}}`)}, 1},
		"no total":                         {[]func() (int, string){ok(`{"page":1,"pages":1,"_embedded":{"items":[]}}`)}, 1},
		"games on no pages":                {[]func() (int, string){ok(listing(1, 0, 0, 1))}, 1},
		"a total on no pages":              {[]func() (int, string){ok(listing(1, 0, 4))}, 1},
		"an empty page part way":           {[]func() (int, string){ok(listing(1, 3, 6, 1, 2)), ok(listing(2, 3, 6))}, 2},
		"a page too long":                  {[]func() (int, string){ok(listing(1, 1, 1, 1) + strings.Repeat(" ", maxPageBytes))}, 1},
		"none listed":                      {[]func() (int, string){ok(listing(1, 1, 4))}, 1},
		"only unnamed ones listed":         {[]func() (int, string){ok(`{"page":1,"pages":1,"total":1,"_embedded":{"items":[{"game":null}]}}`)}, 1},
		"a page missing":                   {[]func() (int, string){ok(listing(1, 2, 4, 1, 2)), fails(http.StatusNotFound)}, 2},
		"an outage part way":               {[]func() (int, string){ok(listing(1, 2, 4, 1, 2)), fails(http.StatusBadGateway)}, 6},
		"an outage":                        {[]func() (int, string){fails(http.StatusBadGateway)}, 5},
		"turned away":                      {[]func() (int, string){fails(http.StatusUnauthorized)}, 1},
		"a web page":                       {[]func() (int, string){ok("<!DOCTYPE html><title>GOG</title>")}, 1},
		"another shape":                    {[]func() (int, string){ok(`{"page":1,"pages":1,"total":0}`)}, 1},
		"a game without an ID":             {[]func() (int, string){ok(`{"page":1,"pages":1,"total":1,"_embedded":{"items":[{"game":{"title":"Nameless"}}]}}`)}, 1},
		"an ID that isn't a number":        {[]func() (int, string){ok(`{"page":1,"pages":1,"total":1,"_embedded":{"items":[{"game":{"id":"../x","title":"Odd"}}]}}`)}, 1},
		"playtime of another shape":        {[]func() (int, string){ok(`{"page":1,"pages":1,"total":1,"_embedded":{"items":[{"game":{"id":"5","title":"Odd"},"stats":{"4":{"playtime":"long"}}}]}}`)}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			a, calls := serve(t, func(n int) (int, string) {
				if n > len(tc.pages) {
					t.Errorf("asked for page %d", n)
					return http.StatusNotFound, ""
				}
				return tc.pages[n-1]()
			})
			got, err := games(t, a)
			if err == nil || got != nil {
				t.Fatalf("got %v, %v", got, err)
			}
			for _, wrong := range []error{storesync.ErrSignedOut, storesync.ErrPrivate, storesync.ErrInput} {
				if errors.Is(err, wrong) {
					t.Errorf("%v reads as %q", err, wrong)
				}
			}
			if *calls != tc.calls {
				t.Errorf("%d requests, want %d", *calls, tc.calls)
			}
		})
	}
}

func TestPrivate(t *testing.T) {
	a, calls := serve(t, func(int) (int, string) { return http.StatusForbidden, "" })
	// More often than the breaker allows failures: one user's private
	// profile mustn't stop the others' syncs.
	for range 6 {
		if _, err := games(t, a); !errors.Is(err, storesync.ErrPrivate) {
			t.Fatalf("Games: %v", err)
		}
	}
	if got, err := a.Connect(t.Context(), player); err != nil || got.Secret != player {
		t.Errorf("Connect: %+v, %v", got, err)
	}
	if *calls != 7 {
		t.Errorf("%d requests, want 7", *calls)
	}
}

// The site turning the server away isn't a private profile.
func TestTurnedAway(t *testing.T) {
	a, _ := serve(t, func(int) (int, string) {
		return http.StatusForbidden, "<!DOCTYPE html><title>Access denied</title>"
	})
	if _, err := games(t, a); !errors.Is(err, provider.ErrRefused) || errors.Is(err, storesync.ErrPrivate) {
		t.Errorf("Games: %v", err)
	}
	if _, err := a.Connect(t.Context(), player); err == nil || errors.Is(err, storesync.ErrInput) {
		t.Errorf("Connect: %v", err)
	}
}

// The last page may have only games GOG doesn't list, and a time it has no
// date for isn't worth the list.
func TestGamesOddButWhole(t *testing.T) {
	for name, pages := range map[string][]string{
		"an empty last page": {listing(1, 2, 3, 1), listing(2, 2, 3)},
		"no such time":       {`{"page":1,"pages":1,"total":1,"_embedded":{"items":[{"game":{"id":"1","title":"Odd"},"stats":{"4":{"playtime":0,"lastSession":"-0001-11-30T00:00:00+00:00"}}}]}}`},
		"goodies too":        {`{"page":1,"pages":1,"total":3,"_embedded":{"items":[{"game":{"id":"1","title":"Tin"}},{"game":{"id":"2","title":"Tin — Soundtrack"}},{"game":{"id":"3","title":"Tin - OST"}}]}}`},
	} {
		a, _ := serve(t, func(n int) (int, string) { return http.StatusOK, pages[n-1] })
		if got, err := games(t, a); err != nil || len(got) != 1 || got[0].ID != "1" || !got[0].LastPlayed.IsZero() {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestPrivatePartWay(t *testing.T) {
	a, _ := serve(t, func(n int) (int, string) {
		if n == 2 {
			return http.StatusForbidden, ""
		}
		return http.StatusOK, listing(n, 2, 2, n)
	})
	if got, err := games(t, a); !errors.Is(err, storesync.ErrPrivate) || got != nil {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestGoneProfile(t *testing.T) {
	a, calls := serve(t, fixtures(t))
	for _, secret := range []string{"renamed-player", "", "not a name"} {
		if got, err := a.Games(t.Context(), secret, nil); !errors.Is(err, storesync.ErrSignedOut) || got != nil {
			t.Errorf("%q: got %v, %v", secret, got, err)
		}
	}
	if *calls != 1 {
		t.Errorf("%d requests, want 1", *calls)
	}
}

func TestConnect(t *testing.T) {
	a, calls := serve(t, fixtures(t))
	got, err := a.Connect(t.Context(), "  https://www.gog.com/u/"+player+"/games \n")
	if want := (storesync.Credentials{Name: player, Secret: player}); err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
	if *calls != 1 {
		t.Errorf("%d requests, want 1", *calls)
	}
	if _, err := a.Connect(t.Context(), "nobody-here"); !errors.Is(err, storesync.ErrInput) {
		t.Errorf("unknown name: %v", err)
	}
	if _, err := a.Connect(t.Context(), "player@example.com"); !errors.Is(err, storesync.ErrInput) {
		t.Errorf("email: %v", err)
	}
	if *calls != 2 {
		t.Errorf("%d requests, want 2", *calls)
	}
	if a.Service() != "gog" {
		t.Errorf("Service = %q", a.Service())
	}
}

func TestConnectOutage(t *testing.T) {
	a, _ := serve(t, func(int) (int, string) { return http.StatusInternalServerError, "" })
	_, err := a.Connect(t.Context(), player)
	var status *provider.StatusError
	if !errors.As(err, &status) || errors.Is(err, storesync.ErrInput) {
		t.Errorf("got %v", err)
	}
}

func TestParseName(t *testing.T) {
	long := strings.Repeat("a", 100)
	for in, want := range map[string]string{
		"example-player":     "example-player",
		"  Example_Player\t": "Example_Player",
		"@example.player":    "example.player",
		"Jugadora·1":         "",
		"Núria1":             "Núria1",
		"gog.com/u/player1":  "player1",
		"https://www.gog.com/u/player1/games?sort=x#y":              "player1",
		"HTTP://WWW.GOG.COM/u/Player1/":                             "Player1",
		"https://www.gog.com/en/u/player1":                          "player1",
		"https://www.gog.com/pt-BR/u/player1":                       "player1",
		"https://www.gog.com/u/N%C3%BAria1":                         "Núria1",
		"https://embed.gog.com/u/player1/friends":                   "player1",
		"https://www.gog.com/u/%2e%2e":                              "",
		"https://www.gog.com/u/a%2fb":                               "",
		"https://www.gog.com/u/%zz":                                 "",
		"https://www.gog.com/u/":                                    "",
		"https://www.gog.com/account":                               "",
		"https://gog.com.example.com/u/player1":                     "",
		"https://example.com/gog.com/u/player1":                     "",
		"https://embed.gog.com/on_login_success?origin=client&code": "",
		"player@example.com":                                        "",
		"two words":                                                 "",
		"..":                                                        "",
		".":                                                         "",
		"":                                                          "",
		long:                                                        long,
		long + "a":                                                  "",
	} {
		if got, ok := ParseName(in); got != want || ok != (want != "") {
			t.Errorf("ParseName(%q) = %q, %v, want %q", in, got, ok, want)
		}
	}
}

func TestCoverHost(t *testing.T) {
	if !slices.Contains(registry.StoreCoverHosts, CoverHost) {
		t.Errorf("covers from %s are refused", CoverHost)
	}
}

func TestCoverURL(t *testing.T) {
	hash := strings.Repeat("0a", 32)
	want := "https://" + CoverHost + "/" + hash + "_glx_vertical_cover.jpg"
	for in, want := range map[string]string{
		"https://images.gog-statics.com/" + hash + ".png":      want,
		"//images.gog-statics.com/" + hash + "_392.jpg":        want,
		"//images-4.gog-statics.com/" + hash:                   want, // a wishlist's
		"https://images.gog-statics.com/" + hash + "0":         "",
		"https://images.gog-statics.com/" + hash + "0.png":     "",
		"https://images.gog-statics.com.example/" + hash + ".": "",
		"https://example.com/" + hash + ".png":                 "",
		"":                                                     "",
	} {
		if got := coverURL(in); got != want {
			t.Errorf("coverURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// The account's name is in every address and its ID in its playtime; both
// stay out of errors, which are logged.
func TestErrorsLackTheName(t *testing.T) {
	a, _ := serve(t, func(int) (int, string) { return http.StatusOK, "nonsense" })
	_, garbled := games(t, a)
	b, _ := serve(t, func(int) (int, string) {
		return http.StatusOK, `{"page":1,"pages":1,"total":1,"_embedded":{"items":[{"game":{"id":"5","title":"Odd"},"stats":{"48000000000000001":{"playtime":"long"}}}]}}`
	})
	_, odd := games(t, b)
	a.Base = "http://127.0.0.1:1"
	_, unreachable := games(t, a)
	_, connecting := a.Connect(t.Context(), player)
	for _, err := range []error{garbled, odd, unreachable, connecting} {
		if err == nil || strings.Contains(err.Error(), player) || strings.Contains(err.Error(), "48000000000000001") {
			t.Errorf("got %v", err)
		}
	}
}

func TestLimits(t *testing.T) {
	if Limits.Interval != 2*time.Second || Limits.MaxInFlight != 1 {
		t.Errorf("%+v", Limits)
	}
}
