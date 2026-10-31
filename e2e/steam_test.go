package e2e

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// fakeSteam answers GetOwnedGames for one invented account, so the app's
// Steam sync runs without leaving the machine.
func fakeSteam(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/IPlayerService/GetOwnedGames/v1/" || q.Get("key") != "e2e-steam-key" || q.Get("steamid") != steamID {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"response":{"game_count":3,"games":[
			{"appid":101,"name":"Lantern Drift","playtime_forever":754,"rtime_last_played":1792800000},
			{"appid":102,"name":"Moss Circuit","playtime_forever":95,"rtime_last_played":1792000000},
			{"appid":103,"name":"Paper Harbor","playtime_forever":0,"rtime_last_played":0}]}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

const steamID = "76561190000000001" // invented

func TestSteamInbox(t *testing.T) {
	steam := fakeSteam(t)
	s := start(t, withEnv("STEAM_API_KEY=e2e-steam-key", "BUTACA_STEAM_API_BASE="+steam.URL))

	s.open("/settings")
	s.typeIn(`input[name=steam_id]`, steamID)
	s.tapToLoad(`form[action="/settings/steam"] button`)

	// The sync runs in the background; it takes a moment.
	track := `form[action="/steam/101/track"]`
	deadline := time.Now().Add(stepTimeout)
	for {
		s.open("/steam")
		if s.count(track) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the synced games never reached the inbox")
		}
		time.Sleep(200 * time.Millisecond)
	}
	s.wantContains(`li.row:has(`+track+`)`, "Lantern Drift")
	if s.count(`form[action="/steam/103/track"]`) != 0 {
		t.Error("a never-played game is in the played list")
	}

	// Track: no IGDB here, so a game of its own, on to the log sheet with
	// Steam's hours.
	s.tapToLoad(track + ` button[name=then][value=start]`)
	if got := s.value(`input[name=hours]`); got != "12.6" {
		t.Errorf("hours on the log sheet = %q, want 12.6", got)
	}
	s.tapToLoad(`main form button.primary`)
	s.entryID()
	s.wantText("header.item h1", "Lantern Drift")
	s.open("/steam")
	if s.count(track) != 0 {
		t.Error("a tracked game is still in the inbox")
	}

	// Ignore, then bring back.
	s.tapToLoad(`form[action="/steam/102/ignore"] button[name=ignore][value="1"]`)
	if p := s.path(); p != "/steam" {
		t.Errorf("after ignoring: %s", p)
	}
	if s.count(`form[action="/steam/102/track"]`) != 0 {
		t.Error("an ignored game is still in the inbox")
	}
	s.tapToLoad(`nav.strip a[href="/steam?show=ignored"]`)
	s.tapToLoad(`form[action="/steam/102/ignore"] button[name=ignore][value="0"]`)
	if p := s.path(); p != "/steam?show=ignored" {
		t.Errorf("after bringing back: %s", p)
	}
	s.open("/steam")
	if s.count(`form[action="/steam/102/track"]`) != 1 {
		t.Error("the game didn't come back")
	}
}
