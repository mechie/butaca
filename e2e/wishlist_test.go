package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeWishlist answers the Steam sync for an account that owns nothing
// and wishes for three invented games: one long out, one out today and one
// known only by its quarter.
func fakeWishlist(t *testing.T, nextYear int) *httptest.Server {
	t.Helper()
	quarter := time.Date(nextYear, time.June, 30, 0, 0, 0, 0, time.UTC).Unix()
	answers := map[string]string{
		"/IPlayerService/GetOwnedGames/v1/": `{"response":{"game_count":0,"games":[]}}`,
		"/IWishlistService/GetWishlist/v1/": `{"response":{"items":[{"appid":201,"date_added":1714737600},{"appid":202,"date_added":1714737600},{"appid":203,"date_added":1714737600}]}}`,
		"/IStoreBrowseService/GetItems/v1/": `{"response":{"store_items":[
			{"appid":201,"name":"Saltpan Express","release":{"steam_release_date":1650000000}},
			{"appid":202,"name":"Tin Observatory","release":{"steam_release_date":%d}},
			{"appid":203,"name":"Moth Hotel","release":{"steam_release_date":%d,"is_coming_soon":true,"coming_soon_display":"date_quarter"}}]}}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(answer, "%d") {
			// Out the day it's asked about, whenever that is.
			answer = fmt.Sprintf(answer, time.Now().Unix(), quarter)
		}
		w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Turned on in Settings, the wishlist reaches the inbox: skipped and
// undone, put on the backlog, or started when it's out.
func TestSteamWishlist(t *testing.T) {
	nextYear := time.Now().UTC().Year() + 1
	steam := fakeWishlist(t, nextYear)
	s := start(t, withEnv("STEAM_API_KEY=e2e-steam-key", "BUTACA_STEAM_API_BASE="+steam.URL))
	s.open("/settings/stores/steam")
	s.set(`input[name=steam_id]`, steamID)
	s.toSave("/settings/steam/wishlist", func() { s.tap(wishBox) })

	track := func(app int) string { return fmt.Sprintf(`form[action="/inbox/wishlist/%d/track"]`, app) }
	row := func(app int) string { return "li:has(" + track(app) + ")" }
	s.reloadUntil("the wishlist to reach the inbox", "/inbox", func() bool { return s.count(track(201)) > 0 })
	s.wantContains(row(201), "Saltpan Express")
	s.wantContains(row(203), fmt.Sprintf("Q2 %d", nextYear))
	if s.count(row(202)+` button[value=start]`) != 1 || s.count(row(203)+` button[value=start]`) != 0 {
		t.Error("only what's out can be started")
	}

	s.open("/inbox?show=wishlist")
	s.tap(row(201) + ` [data-hook=row-menu] > summary`)
	s.tapToLoad(row(201) + ` form[action$="/skip"] button`)
	if s.count(row(201)) != 0 {
		t.Error("a skipped game is still in the inbox")
	}
	s.tapToLoad(`[data-toast] form[action="/inbox/wishlist/201/skip"] button`)
	if p := s.path(); p != "/inbox?show=wishlist" {
		t.Errorf("after Undo: %s", p)
	}

	s.tapToLoad(track(201) + ` button[value=backlog]`)
	if s.count(row(201)) != 0 {
		t.Error("a game on the backlog is still in the inbox")
	}
	s.open("/backlog")
	s.wantContains("main", "Saltpan Express")

	s.open("/inbox?show=seasons")
	s.tapToLoad(track(202) + ` button[value=start]`)
	s.tapToLoad(saveForm)
	s.wantContains("h1", "Tin Observatory")
	s.open("/inbox")
	if s.count(row(202)) != 0 {
		t.Error("a started game is still news")
	}

	s.open("/settings/stores/steam")
	s.toSave("/settings/steam/wishlist", func() { s.tap(wishBox) })
	s.open("/inbox")
	if s.count(row(203)) != 0 {
		t.Error("the wishlist is off, and still in the inbox")
	}
}
