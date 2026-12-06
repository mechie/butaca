package web

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
)

// fakeGames is IGDB with one game, for tracking a matched Steam game.
type fakeGames struct{}

func (fakeGames) ID() string      { return "igdb" }
func (fakeGames) Types() []string { return []string{"game"} }
func (fakeGames) Search(context.Context, string, string) ([]provider.Candidate, error) {
	return nil, nil
}
func (fakeGames) Fetch(_ context.Context, typ, id string) (*provider.Work, error) {
	if typ != "game" || id != "7010" {
		return nil, provider.ErrNotFound
	}
	return &provider.Work{Candidate: provider.Candidate{Source: "igdb", ID: "7010", Type: "game", Title: "Lantern Drift", ReleaseDate: "2021"},
		ExternalIDs: map[string]any{"igdb": int64(7010)}, Raw: []byte(`{"id":7010}`)}, nil
}
func (fakeGames) SteamGames(_ context.Context, apps []int64) (map[int64]int64, error) {
	return map[int64]int64{10: 7010}, nil
}

type fakeOwned struct{ calls int }

func (f *fakeOwned) OwnedGames(context.Context, string) ([]steam.Game, error) {
	f.calls++
	last := time.Date(2026, 10, 20, 21, 0, 0, 0, time.UTC)
	return []steam.Game{
		{AppID: 10, Name: "Lantern Drift", Minutes: 754, LastPlayed: last},
		{AppID: 20, Name: "Moss Circuit", Minutes: 95, LastPlayed: last.Add(-48 * time.Hour)},
		{AppID: 30, Name: "Paper Harbor"},
	}, nil
}

func newSteamClient(t *testing.T, withSteam bool) (*client, *client, *jobs.Runner, *fakeOwned) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	q := &jobs.Queue{DB: d}
	owned := &fakeOwned{}
	var syncer *steamsync.Syncer
	var runner *jobs.Runner
	if withSteam {
		syncer = &steamsync.Syncer{Store: &store.Store{DB: d}, Queue: q, Steam: owned, IGDB: fakeGames{}, Log: log}
		runner = &jobs.Runner{Queue: q, Handlers: syncer.Handlers(), Log: log}
	}
	h := New(Config{
		DB: d, IDs: testIDs(t, d), AllowedLogins: []string{alex, "robin@example.com"}, Version: "test", Log: log,
		Now:     func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) },
		Sources: []provider.Source{fakeGames{}}, Steam: syncer,
	})
	a := &client{t: t, h: h, login: alex, ids: testIDs(t, d)}
	return a, a.as("robin@example.com"), runner, owned
}

func runJobs(t *testing.T, r *jobs.Runner) {
	t.Helper()
	for {
		ran, err := r.RunOne(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !ran {
			return
		}
	}
}

func TestSteamSettings(t *testing.T) {
	c, _, r, owned := newSteamClient(t, true)
	page := c.get("/settings")
	contains(t, "settings", page, `action="/settings/steam"`, `name="steam_id"`)
	lacks(t, "settings before an ID", page, `action="/settings/steam/sync"`)

	w := c.req(http.MethodPost, "/settings/steam", form("steam_id", "https://steamcommunity.com/id/someone"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad ID: %d", w.Code)
	}
	contains(t, "refused ID", w.Body.String(), `class="invalid"`, `value="https://steamcommunity.com/id/someone"`)

	if to := c.post("/settings/steam", form("steam_id", "https://steamcommunity.com/profiles/76561190000000001/")); to != "/settings#steam" {
		t.Errorf("saved to %q", to)
	}
	page = c.get("/settings")
	contains(t, "settings with an ID", page, `value="76561190000000001"`, `action="/settings/steam/sync"`)
	runJobs(t, r)
	if owned.calls != 1 {
		t.Errorf("%d syncs after saving the ID", owned.calls)
	}
	page = c.get("/settings")
	contains(t, "settings after a sync", page, `href="/inbox?show=played"`, "2 played games to sort")

	if to := c.post("/settings/steam/sync", form("back", "/inbox")); to != "/inbox" {
		t.Errorf("Sync now went to %q", to)
	}
	runJobs(t, r)
	if owned.calls != 2 {
		t.Errorf("%d syncs after Sync now", owned.calls)
	}
	// Clearing the ID stops the sync.
	c.post("/settings/steam", form("steam_id", ""))
	lacks(t, "settings after clearing", c.get("/settings"), `action="/settings/steam/sync"`)
}

func TestSteamDisabled(t *testing.T) {
	c, _, _, _ := newSteamClient(t, false)
	page := c.get("/settings")
	lacks(t, "settings without a key", page, `name="steam_id"`)
	if w := c.req(http.MethodPost, "/settings/steam", form("steam_id", "76561190000000001")); w.Code != http.StatusNotFound {
		t.Errorf("saving without a key: %d", w.Code)
	}
	page = c.get("/inbox?show=played")
	contains(t, "inbox without Steam", page, "New seasons of shows")
	lacks(t, "inbox without Steam", page, `href="/inbox?show=played"`)
}

func TestSteamInbox(t *testing.T) {
	c, robin, r, _ := newSteamClient(t, true)
	c.post("/settings/steam", form("steam_id", "76561190000000001"))
	runJobs(t, r)

	if to := c.req(http.MethodGet, "/steam?show=ignored", nil).Header().Get("Location"); to != "/inbox?show=ignored" {
		t.Errorf("the old Steam inbox went to %q", to)
	}
	page := c.get("/inbox?show=played")
	contains(t, "inbox", page, "Lantern Drift", "Moss Circuit", "12.6 h", `action="/steam/10/track"`, `action="/steam/20/ignore"`)
	lacks(t, "inbox", page, "Paper Harbor")
	if strings.Index(page, "Lantern Drift") > strings.Index(page, "Moss Circuit") {
		t.Error("not most recently played first")
	}
	contains(t, "never played", c.get("/inbox?show=unplayed"), "Paper Harbor")
	// Another user sees none of it and can't act on it.
	lacks(t, "robin's inbox", robin.get("/inbox"), "Lantern Drift")
	if w := robin.req(http.MethodPost, "/steam/10/ignore", form("ignore", "1")); w.Code != http.StatusNotFound {
		t.Errorf("robin ignoring alex's game: %d", w.Code)
	}
	if w := robin.req(http.MethodPost, "/steam/10/track", form("then", "start")); w.Code != http.StatusNotFound {
		t.Errorf("robin tracking alex's game: %d", w.Code)
	}

	// Matched: the IGDB game, on to the log sheet with Steam's hours.
	to := c.post("/steam/10/track", form("then", "start", "show", "played"))
	if !strings.HasPrefix(to, "/entries/") || !strings.HasSuffix(to, "/start?hours=12.6&platform=PC") {
		t.Fatalf("track went to %q", to)
	}
	sheet := c.get(to)
	contains(t, "log sheet", sheet, `name="hours" value="12.6"`, `name="platform" list="platforms" value="PC"`)
	entry := strings.TrimSuffix(to, "/start?hours=12.6&platform=PC")
	contains(t, "entry", c.get(entry), "Lantern Drift")
	lacks(t, "inbox after tracking", c.get("/inbox"), "Lantern Drift")
	// Tracking again just goes to the entry's log sheet.
	if again := c.post("/steam/10/track", form("then", "start")); !strings.HasPrefix(again, entry+"/start") {
		t.Errorf("tracking again went to %q", again)
	}

	// Unmatched, to the backlog: a custom game, and back to the inbox.
	if to := c.post("/steam/30/track", form("then", "backlog", "show", "unplayed")); to != "/inbox?show=unplayed" {
		t.Errorf("backlog went to %q", to)
	}
	contains(t, "backlog", c.get("/backlog"), "Paper Harbor")

	// Ignore and bring back.
	if to := c.post("/steam/20/ignore", form("ignore", "1", "show", "played")); to != "/inbox?show=played" {
		t.Errorf("ignore went to %q", to)
	}
	lacks(t, "inbox after ignoring", c.get("/inbox"), "Moss Circuit")
	contains(t, "ignored", c.get("/inbox?show=ignored"), "Moss Circuit", `name="ignore" value="0"`)
	c.post("/steam/20/ignore", form("ignore", "0", "show", "ignored"))
	contains(t, "inbox after bringing back", c.get("/inbox"), "Moss Circuit")

	// Finishing defaults to the day last played, not today.
	done := c.get(c.post("/steam/20/track", form("then", "done")))
	contains(t, "finish sheet", done, `name="finished_y" value="2026"`, `name="finished_d" value="18"`)
	lacks(t, "finish sheet", done, `name="finished_today" value="1" data-today="2026-10-24" checked`)

	if w := c.req(http.MethodPost, "/steam/20/track", form("then", "nonsense")); w.Code != http.StatusNotFound {
		t.Errorf("bad then: %d", w.Code)
	}
	if w := c.req(http.MethodPost, "/steam/99/track", form("then", "start")); w.Code != http.StatusNotFound {
		t.Errorf("unknown app: %d", w.Code)
	}
}
