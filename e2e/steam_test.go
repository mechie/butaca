package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeSteam answers the Steam sync for one invented account, which has
// both of Lantern Drift's achievements, so it runs without leaving the
// machine.
func fakeSteam(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		answer, ok := map[string]string{
			"/IPlayerService/GetTopAchievementsForGames/v1/": `{"response":{"games":[{"appid":101,"total_achievements":2,"achievements":[{"name":"First Light"},{"name":"Drifter"}]},{"appid":102,"total_achievements":4}]}}`,
			"/ISteamUserStats/GetPlayerAchievements/v1/": `{"playerstats":{"achievements":[
				{"apiname":"A","achieved":1,"unlocktime":1790000000},{"apiname":"B","achieved":1,"unlocktime":1792000000}],"success":true}}`,
			"/IPlayerService/GetGameAchievements/v1/": `{"response":{"achievements":[
				{"internal_name":"A","localized_name":"First Light","localized_desc":"Light a lamp.","player_percent_unlocked":"71.4"},
				{"internal_name":"B","localized_name":"Drifter","localized_desc":"Let go.","player_percent_unlocked":"0.6"}]}}`,
			"/IPlayerService/GetOwnedGames/v1/": `{"response":{"game_count":3,"games":[
			{"appid":101,"name":"Lantern Drift","playtime_forever":754,"rtime_last_played":1792800000},
			{"appid":102,"name":"Moss Circuit","playtime_forever":95,"rtime_last_played":1792000000},
			{"appid":103,"name":"Paper Harbor","playtime_forever":0,"rtime_last_played":0}]}}`,
		}[r.URL.Path]
		if !ok || q.Get("key") != "e2e-steam-key" || q.Get("steamid") != steamID && !strings.HasSuffix(r.URL.Path, "/GetGameAchievements/v1/") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return srv
}

const steamID = "76561190000000001" // invented

func TestSteamInbox(t *testing.T) {
	steam := fakeSteam(t)
	s := start(t, withEnv("STEAM_API_KEY=e2e-steam-key", "BUTACA_STEAM_API_BASE="+steam.URL))

	s.open("/settings/stores/steam")
	s.toSave("/settings/steam", func() { s.set(`input[name=steam_id]`, steamID) })

	// The sync runs in the background; it takes a moment.
	track := `form[action="/inbox/steam/101/track"]`
	s.reloadUntil("the synced games to reach the inbox", "/inbox?show=played", func() bool { return s.count(track) > 0 })
	s.wantContains(`li:has(`+track+`)`, "Lantern Drift")
	medal := `li:has(` + track + `) [data-hook=medal]`
	s.reloadUntil("its achievements to be counted", "/inbox?show=played", func() bool { return s.count(medal) > 0 })
	if s.count(`form[action="/inbox/steam/103/track"]`) != 0 {
		t.Error("a never-played game is in the played list")
	}

	// Track: no IGDB here, so a game of its own, on to the log sheet with
	// Steam's hours.
	s.tapToLoad(track + ` button[name=then][value=start]`)
	if got := s.value(`input[name=hours]`); got != "12.57" {
		t.Errorf("hours on the log sheet = %q, want 12.57", got)
	}
	// It started on the day of the first achievement, once those are read.
	tip := `[data-hook=inferred]`
	s.reloadUntil("the first achievement's day", s.path(), func() bool { return s.count(tip) > 0 })
	if got := s.date("form", "started"); got != [3]string{"2026", "9", "21"} {
		t.Errorf("started %v, want the first achievement's day", got)
	}
	s.setDate("form", "started", "2026", "9", "20")
	if s.count(tip) != 0 {
		t.Error("a date set by hand still says it's inferred")
	}
	s.tapToLoad(saveForm)
	id := s.entryID()
	s.wantContains("h1", "Lantern Drift")
	if s.count(`main [data-hook=medal]`) == 0 {
		t.Error("no medal on a game with everything unlocked")
	}

	// Its achievements, folded away.
	list := `details[data-hook=achievements]`
	s.reloadUntil("the achievements to be described", "/entries/"+id, func() bool { return s.count(list) > 0 })
	s.tap(list + ` > summary`)
	s.wantContains(list, "Drifter")
	s.open("/inbox?show=played")
	if s.count(track) != 0 {
		t.Error("a tracked game is still in the inbox")
	}

	// Ignore, then bring back.
	s.tap(`li:has(form[action="/inbox/steam/102/ignore"]) [data-hook=row-menu] > summary`)
	s.tapToLoad(`form[action="/inbox/steam/102/ignore"] button[name=ignore][value="1"]`)
	if p := s.path(); p != "/inbox?show=played" {
		t.Errorf("after ignoring: %s", p)
	}
	if s.count(`form[action="/inbox/steam/102/track"]`) != 0 {
		t.Error("an ignored game is still in the inbox")
	}
	s.tapToLoad(`main nav a[href="/inbox?show=ignored"]`)
	s.tapToLoad(`form[action="/inbox/steam/102/ignore"] button[name=ignore][value="0"]`)
	if p := s.path(); p != "/inbox?show=ignored" {
		t.Errorf("after bringing back: %s", p)
	}
	s.open("/inbox")
	if s.count(`form[action="/inbox/steam/102/track"] button[value=start]`) != 1 {
		t.Error("the game didn't come back")
	}
}

// Everything unlocked on Steam picks 100% on the sheet and on the whole
// form it leads to, which says why until something else is picked, there
// or on the sheet before.
func TestAllDetailsKeepsSteamsCompletion(t *testing.T) {
	steam := fakeSteam(t)
	s := start(t, withEnv("STEAM_API_KEY=e2e-steam-key", "BUTACA_STEAM_API_BASE="+steam.URL))
	s.open("/settings/stores/steam")
	s.toSave("/settings/steam", func() { s.set(`input[name=steam_id]`, steamID) })
	track := `form[action="/inbox/steam/101/track"]`
	s.reloadUntil("its achievements to be counted", "/inbox?show=played", func() bool { return s.count(`li:has(`+track+`) [data-hook=medal]`) > 0 })

	const why = `main form [data-until=completion]`
	s.tap(track + ` button[name=then][value=done]`)
	s.eventually("the done sheet", func(context.Context) bool { return s.count(sheet) == 1 })
	s.tapToLoad(sheet + ` form > a[href]`)
	s.wantSent("left alone", map[string]string{"completion": "100%"})
	if s.count(why) != 1 {
		t.Error("the form doesn't say why 100% is picked")
	}

	// The same sheet again, as a page.
	s.open(strings.Replace(s.path(), "/log?", "/finish?", 1))
	s.tap(`form.done label:has(input[name=completion][value=beaten]) span`)
	s.tapToLoad(`form.done > a[href]`)
	s.wantSent("picked on the sheet", map[string]string{"completion": "beaten"})
	if s.count(why) != 0 {
		t.Error("the form still says why 100% is picked, and it isn't")
	}
}
