package steam

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
)

const replayPath = "/ISaleFeatureService/GetUserYearInReview/v1/"

func TestReplay(t *testing.T) {
	a, asked := serve(t, map[string]any{replayPath: "replay.json"})
	got, err := a.Replay(t.Context(), steamID, 2025)
	if err != nil {
		t.Fatal(err)
	}
	jan, dec := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)
	want := &Year{Played: 9100 * time.Second, Whole: true, Months: []MonthPlay{
		{AppID: 999001, Month: jan, Played: 90 * time.Minute, Sessions: 4, Windows: 1, Linux: 2, Deck: 1},
		{AppID: 999002, Month: jan, Played: 100 * time.Second, Sessions: 1, MacOS: 1},
		{AppID: 999001, Month: dec, Played: time.Hour},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	for _, p := range []string{"year=2025", "steamid=" + steamID, "key="} {
		if !strings.Contains((*asked)[0], p) {
			t.Errorf("no %s in the query", p)
		}
	}
	// An answer for another year isn't this one's.
	if _, err := a.Replay(t.Context(), steamID, 2024); !errors.Is(err, ErrNoReplay) {
		t.Errorf("2024: %v", err)
	}
}

func TestReplayShort(t *testing.T) {
	a, _ := serve(t, map[string]any{replayPath: "replay_short.json"})
	if got, err := a.Replay(t.Context(), steamID, 2025); err != nil || got.Whole || len(got.Months) != 1 {
		t.Errorf("a second short: %+v, %v", got, err)
	}
}

// Play it can't say the game or month of doesn't make up for what's missing.
func TestReplayUnusable(t *testing.T) {
	a, _ := serve(t, map[string]any{replayPath: "replay_unusable.json"})
	if got, err := a.Replay(t.Context(), steamID, 2025); err != nil || got.Whole || len(got.Months) != 1 {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestReplayNone(t *testing.T) {
	a, asked := serve(t, map[string]any{replayPath: "private.json"})
	if _, err := a.Replay(t.Context(), steamID, 2025); !errors.Is(err, ErrNoReplay) {
		t.Errorf("empty answer: %v", err)
	}
	if _, err := a.Replay(t.Context(), "me", 2025); err == nil || len(*asked) != 1 {
		t.Errorf("bad ID: %v, %d calls", err, len(*asked))
	}
	a, _ = serve(t, map[string]any{replayPath: http.StatusForbidden})
	if _, err := a.Replay(t.Context(), steamID, 2025); !errors.Is(err, ErrNoReplay) {
		t.Errorf("403: %v", err)
	}
}

// Replay's failures never park the client a sync lists games with.
func TestReplayFailsAlone(t *testing.T) {
	a, _ := serve(t, map[string]any{replayPath: http.StatusUnauthorized, "/IPlayerService/GetOwnedGames/v1/": "owned_games.json"})
	var err error
	for range 20 {
		if _, err = a.Replay(t.Context(), steamID, 2025); err == nil || errors.Is(err, ErrNoReplay) {
			t.Fatalf("401: %v", err)
		}
	}
	if !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Replay isn't parked: %v", err)
	}
	if _, err := a.OwnedGames(t.Context(), steamID); err != nil {
		t.Errorf("listing games after: %v", err)
	}
}
