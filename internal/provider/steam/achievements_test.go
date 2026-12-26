package steam

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

// serve answers each path from a file of testdata, or with a status, and
// keeps the queries it got.
func serve(t *testing.T, answers map[string]any) (*API, *[]string) {
	t.Helper()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path+"?"+r.URL.RawQuery)
		switch a := answers[r.URL.Path].(type) {
		case int:
			w.WriteHeader(a)
		case string:
			b, err := os.ReadFile("testdata/" + a)
			if err != nil {
				t.Error(err)
			}
			w.Write(b)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return at(srv.URL), &asked
}

const (
	progressPath     = "/IPlayerService/GetTopAchievementsForGames/v1/"
	unlocksPath      = "/ISteamUserStats/GetPlayerAchievements/v1/"
	achievementsPath = "/IPlayerService/GetGameAchievements/v1/"
)

func TestProgress(t *testing.T) {
	a, asked := serve(t, map[string]any{progressPath: "progress.json"})
	got, err := a.Progress(t.Context(), steamID, []int64{999001, 999002, 999003})
	if err != nil {
		t.Fatal(err)
	}
	want := []Progress{
		{AppID: 999001, Total: 3, Unlocked: []Named{{"First Tide", "aa01.jpg"}, {"Lamplighter", "aa02.jpg"}, {"Storm", ""}}},
		{AppID: 999002, Total: 12}, {AppID: 999003},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	for _, p := range []string{"appids%5B0%5D=999001", "appids%5B2%5D=999003", "max_achievements=10000", "steamid=" + steamID} {
		if !strings.Contains((*asked)[0], p) {
			t.Errorf("asked %s, without %s", (*asked)[0], p)
		}
	}
	if _, err := a.Progress(t.Context(), steamID, make([]int64, MaxProgressApps)); err != nil {
		t.Errorf("%d games: %v", MaxProgressApps, err)
	}
	for _, n := range []int{0, MaxProgressApps + 1} {
		if _, err := a.Progress(t.Context(), steamID, make([]int64, n)); err == nil {
			t.Errorf("accepted %d games", n)
		}
	}
	if _, err := a.Progress(t.Context(), "123", []int64{1}); err == nil {
		t.Error("accepted a bad Steam ID")
	}
	a, _ = serve(t, map[string]any{progressPath: "private.json"})
	if _, err := a.Progress(t.Context(), steamID, []int64{1}); !errors.Is(err, ErrPrivate) {
		t.Errorf("private: %v", err)
	}
}

func TestUnlocks(t *testing.T) {
	a, asked := serve(t, map[string]any{unlocksPath: "unlocks.json"})
	got, err := a.Unlocks(t.Context(), steamID, 999001)
	want := []Unlock{{Key: "ACH_TIDE", At: time.Unix(1792800000, 0).UTC()}, {Key: "ACH_LAMP"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	if !strings.Contains((*asked)[0], "appid=999001") {
		t.Errorf("asked %s", (*asked)[0])
	}
	if _, err := a.Unlocks(t.Context(), "123", 1); err == nil {
		t.Error("accepted a bad Steam ID")
	}
	a, _ = serve(t, map[string]any{unlocksPath: http.StatusBadRequest})
	if _, err := a.Unlocks(t.Context(), steamID, 1); !errors.Is(err, ErrNoAchievements) {
		t.Errorf("a game without achievements: %v", err)
	}
	a, _ = serve(t, map[string]any{unlocksPath: http.StatusInternalServerError})
	if _, err := a.Unlocks(t.Context(), steamID, 1); err == nil || errors.Is(err, ErrPrivate) {
		t.Errorf("server error: %v", err)
	}
}

// Private games, one after another, don't stop the calls that work.
func TestPrivateGamesKeepTheProvider(t *testing.T) {
	a, asked := serve(t, map[string]any{unlocksPath: http.StatusForbidden, progressPath: "progress.json"})
	for range 8 {
		if _, err := a.Unlocks(t.Context(), steamID, 1); !errors.Is(err, ErrPrivate) {
			t.Fatalf("private game: %v", err)
		}
	}
	if len(*asked) != 8 {
		t.Errorf("asked %d times", len(*asked))
	}
	if _, err := a.Progress(t.Context(), steamID, []int64{1}); err != nil {
		t.Errorf("progress after private games: %v", err)
	}
}

func TestAchievements(t *testing.T) {
	a, _ := serve(t, map[string]any{achievementsPath: "achievements.json"})
	got, err := a.Achievements(t.Context(), 999001)
	want := []Achievement{
		{Key: "ACH_TIDE", Name: "First Tide", Description: "Set sail.", Rarity: 71.4, Icon: "aa01.jpg"},
		{Key: "ACH_LAMP", Name: "Lamplighter", Description: "Light every lamp.", Hidden: true, Rarity: 0.8, Icon: "aa02.jpg"},
		{Key: "ACH_STORM", Name: "ACH_STORM", Rarity: -1},
		{Key: "ACH_ALL", Name: "All", Rarity: 100},
		{Key: "ACH_FEW", Name: "Few", Rarity: 0},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestIcon(t *testing.T) {
	const path = "/steamcommunity/public/images/apps/999001/aa01.jpg"
	a, asked := serve(t, map[string]any{path: "progress.json"})
	if b, err := a.Icon(t.Context(), 999001, "aa01.jpg"); err != nil || len(b) == 0 {
		t.Errorf("icon: %d bytes, %v", len(b), err)
	}
	if strings.Contains((*asked)[0], key) {
		t.Errorf("the image host got the key: %s", (*asked)[0])
	}
	for _, bad := range []string{"", "../aa01.jpg", "aa01.svg", "a/b.jpg"} {
		if _, err := a.Icon(t.Context(), 999001, bad); !errors.Is(err, provider.ErrNotFound) {
			t.Errorf("icon %q: %v", bad, err)
		}
	}
	if len(*asked) != 1 {
		t.Errorf("asked %v", *asked)
	}
}
