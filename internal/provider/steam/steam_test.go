package steam

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
	_ "github.com/mechie/butaca/internal/provider/providertest" // a test's server closing breaks no other's request
)

// Invented IDs: a public-looking SteamID64 and one whose profile is
// private.
const (
	steamID   = "76561190000000001"
	privateID = "76561190000000002"
	key       = "steam-secret"
)

func fake(t *testing.T) *API {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/IPlayerService/GetOwnedGames/v1/" || q.Get("key") != key {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if q.Get("include_appinfo") != "1" || q.Get("include_played_free_games") != "1" || q.Get("skip_unvetted_apps") != "false" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		file := "testdata/owned_games.json"
		switch q.Get("steamid") {
		case steamID:
		case privateID:
			file = "testdata/private.json"
		default:
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		b, err := os.ReadFile(file)
		if err != nil {
			t.Error(err)
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return at(srv.URL)
}

func at(base string) *API {
	client := func(name string) *provider.Client {
		c := provider.NewClient(name, "Butaca/test", provider.Limits{}, nil, slog.New(slog.DiscardHandler))
		now := time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)
		c.Now = func() time.Time { return now }
		c.Sleep = func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }
		return c
	}
	a := New(client("steam"), client("steam-icons"), client("steam-replay"), key)
	a.Base, a.IconBase = base, base
	return a
}

func TestOwnedGames(t *testing.T) {
	a := fake(t)
	got, err := a.OwnedGames(t.Context(), steamID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("%d games: %+v", len(got), got)
	}
	if g := got[0]; g.AppID != 999001 || g.Name != "Tidebreaker" || g.Minutes != 754 || !g.LastPlayed.Equal(time.Unix(1792800000, 0)) {
		t.Errorf("first %+v", g)
	}
	if g := got[1]; g.Name != "Moss Circuit" || g.Minutes != 0 || !g.LastPlayed.IsZero() {
		t.Errorf("never played %+v", g)
	}
	if g := got[2]; g.Name != "" || g.Minutes != 42 {
		t.Errorf("nameless %+v", g)
	}
	if g := got[3]; g.Minutes != 1260 || !g.LastPlayed.IsZero() {
		t.Errorf("played, no telling when %+v", g)
	}
}

func TestOwnedGamesErrors(t *testing.T) {
	a := fake(t)
	if _, err := a.OwnedGames(t.Context(), privateID); !errors.Is(err, ErrPrivate) {
		t.Errorf("private profile: %v", err)
	}
	if _, err := a.OwnedGames(t.Context(), "123"); err == nil {
		t.Error("accepted a bad Steam ID")
	}
	a.Key = "wrong-key"
	_, err := a.OwnedGames(t.Context(), steamID)
	var se *provider.StatusError
	if !errors.As(err, &se) || se.Status != http.StatusForbidden {
		t.Errorf("bad key: %v", err)
	}
	if strings.Contains(err.Error(), "wrong-key") || strings.Contains(err.Error(), steamID) {
		t.Errorf("error leaks the key or ID: %v", err)
	}
}

func TestLimits(t *testing.T) {
	t.Parallel()
	for name, l := range map[string]provider.Limits{"the Web API": Limits, "icons": IconLimits} {
		if l.Interval < 100*time.Millisecond || l.MaxInFlight != 1 {
			t.Errorf("%s: %+v", name, l)
		}
	}
}

func TestParseID(t *testing.T) {
	for in, want := range map[string]string{
		"76561190000000001":   "76561190000000001",
		" 76561190000000001 ": "76561190000000001",
		"https://steamcommunity.com/profiles/76561190000000001/": "76561190000000001",
		"steamcommunity.com/profiles/76561190000000001":          "76561190000000001",
	} {
		if got, ok := ParseID(in); !ok || got != want {
			t.Errorf("ParseID(%q) = %q, %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "1234", "86561190000000001", "7656119000000000x", "https://steamcommunity.com/id/someone", "https://example.com/profiles/76561190000000001"} {
		if _, ok := ParseID(bad); ok {
			t.Errorf("ParseID(%q) accepted", bad)
		}
	}
}
