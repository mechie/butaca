package web

import (
	"context"
	"database/sql"
	"errors"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
)

type fakeGames struct{}

func (fakeGames) ID() string              { return "igdb" }
func (fakeGames) Types() []string         { return []string{"game"} }
func (fakeGames) Status() provider.Status { return provider.Status{} }
func (fakeGames) Search(context.Context, string, string) ([]provider.Candidate, error) {
	return []provider.Candidate{{Source: "igdb", ID: "7010", Type: "game", Title: "Lantern Drift"}, {Source: "igdb", ID: "7011", Type: "game", Title: "Lantern Drift II"}}, nil
}
func (fakeGames) Fetch(_ context.Context, typ, id string) (*provider.Work, error) {
	if typ != "game" || id != "7010" {
		return nil, provider.ErrNotFound
	}
	return &provider.Work{Candidate: provider.Candidate{Source: "igdb", ID: "7010", Type: "game", Title: "Lantern Drift", ReleaseDate: "2021"},
		ExternalIDs: map[string]any{"igdb": int64(7010)}, Raw: []byte(`{"id":7010}`)}, nil
}
func (fakeGames) SteamGames(_ context.Context, apps []int64) (map[int64]igdb.SteamGame, error) {
	return map[int64]igdb.SteamGame{10: {ID: 7010}, 11: {ID: 7010}}, nil
}

type fakeOwned struct {
	calls   int
	undated bool // Steam doesn't say when games were last played
	none    bool // the account owns nothing
	more    []steam.Game
	wishes  []steam.StoreItem
	err     error // what reading the games ends with
}

func (f *fakeOwned) Replay(context.Context, string, int) (*steam.Year, error) {
	return nil, steam.ErrNoReplay
}

func (f *fakeOwned) OwnedGames(context.Context, string) ([]steam.Game, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if f.none {
		return nil, nil
	}
	last := time.Date(2026, 10, 20, 21, 0, 0, 0, time.UTC)
	if f.undated {
		return []steam.Game{{AppID: 10, Name: "Lantern Drift", Minutes: 754}, {AppID: 30, Name: "Paper Harbor"}}, nil
	}
	return append([]steam.Game{
		{AppID: 10, Name: "Lantern Drift", Minutes: 754, LastPlayed: last},
		{AppID: 20, Name: "Moss Circuit", Minutes: 95, LastPlayed: last.Add(-48 * time.Hour)},
		{AppID: 30, Name: "Paper Harbor"},
	}, f.more...), nil
}

// Achievements: all of Lantern Drift's, the first from June; some of
// Moss Circuit's, one with no date.
func (f *fakeOwned) Progress(_ context.Context, _ string, apps []int64) ([]steam.Progress, error) {
	named := []steam.Named{{Name: "First Light", Icon: "a1.jpg"}, {Name: "Last Light", Icon: "a2.jpg"}}
	all := map[int64]steam.Progress{10: {AppID: 10, Total: 2, Unlocked: named}, 20: {AppID: 20, Total: 5, Unlocked: named}}
	var out []steam.Progress
	for _, app := range apps {
		if p, ok := all[app]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeOwned) Unlocks(_ context.Context, _ string, app int64) ([]steam.Unlock, error) {
	first := time.Date(2026, 6, 14, 18, 0, 0, 0, time.UTC)
	if app == 20 {
		return []steam.Unlock{{Key: "A1", At: first}, {Key: "A2"}}, nil
	}
	return []steam.Unlock{{Key: "A1", At: first}, {Key: "A2", At: first.AddDate(0, 2, 0)}}, nil
}

func (f *fakeOwned) Achievements(context.Context, int64) ([]steam.Achievement, error) {
	return []steam.Achievement{
		{Key: "A1", Name: "First Light", Description: "Light a lamp.", Rarity: 70.5, Icon: "a1.jpg"},
		{Key: "A2", Name: "Last Light", Rarity: 0.4, Icon: "a2.jpg", Hidden: true},
	}, nil
}

func (f *fakeOwned) Icon(context.Context, int64, string) ([]byte, error) {
	return nil, provider.ErrNotFound
}

func newSteamClient(t *testing.T, withSteam bool, opts ...func(*Config)) (*client, *client, *jobs.Runner, *fakeOwned) {
	owned := &fakeOwned{}
	var runner *jobs.Runner
	opts = append([]func(*Config){withSources(fakeGames{})}, opts...)
	a := newApp(t, dbtest.Migrated(t), append(opts, func(c *Config) {
		if withSteam {
			q := &jobs.Queue{DB: c.DB}
			c.Steam = &steamsync.Syncer{Store: &store.Store{DB: c.DB}, Shared: &store.Shared{DB: c.DB}, Queue: q, Steam: owned, IGDB: fakeGames{}, Log: c.Log, Now: c.Now}
			runner = &jobs.Runner{Queue: q, Handlers: c.Steam.Handlers(), Log: c.Log}
		}
	})...)
	return a, a.as(robin), runner, owned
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
	t.Parallel()
	const path, account, other = "/settings/stores/steam", "76561190000000001", "76561190000000002"
	c, robin, r, owned := newSteamClient(t, true)
	page := c.get(path)
	contains(t, "not connected", page, `action="/settings/stores/steam"`, `name="input"`, "SteamID64 (17 digits) or profile link", ">Connect<", `href="https://steamcommunity.com/my/edit/settings"`)
	lacks(t, "not connected", page, "/sync", "/wishlist", "/disconnect", "data-poll", `role="alert"`)

	for _, input := range []string{"https://steamcommunity.com/id/someone", ""} {
		w := c.req(http.MethodPost, path, form("input", input))
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%q: %d", input, w.Code)
		}
		contains(t, "refused", w.Body.String(), `class="invalid"`, `value="`+input+`"`, "That isn&#39;t a SteamID64")
	}

	if to := c.post(path, form("input", " https://steamcommunity.com/profiles/"+account+"/ ")); to != path {
		t.Errorf("saved to %q", to)
	}
	page = c.get(path)
	contains(t, "connected", page, account, "Syncing…", `data-poll="store-connect store-status store-games"`, path+"/disconnect", path+"/wishlist")
	lacks(t, "a sync under way", page, path+"/sync", "Not synced yet", `name="input"`)
	runJobs(t, r)
	if owned.calls != 1 {
		t.Errorf("%d syncs after connecting", owned.calls)
	}
	page = c.get(path)
	contains(t, "synced", page, "status-done", "Synced 24 Oct 2026", `href="/inbox?show=unplayed&amp;store=steam">3 not in your library`, path+"/sync")
	lacks(t, "synced", page, "data-poll", "Syncing…", ">3 in your", `name="input"`)

	if to := c.post(path+"/sync", nil); to != path {
		t.Errorf("Sync now went to %q", to)
	}
	runJobs(t, r)
	if owned.calls != 2 {
		t.Errorf("%d syncs after Sync now", owned.calls)
	}

	// Disconnected, it stops, and what was sorted waits for the account:
	// a game added, one ignored, and the wishlist's setting.
	c.post("/inbox/steam/10/track", form("then", "backlog"))
	c.post("/inbox/steam/20/ignore", form("ignore", "1"))
	c.post(path+"/wishlist", form("wishlist", "1"))
	runJobs(t, r)
	for _, id := range []string{account, other} { // the same one again, and another
		w := c.req(http.MethodPost, path+"/disconnect", nil)
		if to := w.Header().Get("Location"); to != "/settings#stores" {
			t.Errorf("disconnected, to %q", to)
		}
		contains(t, "toast", withToast(c, w, "/settings"), "Disconnected Steam")
		contains(t, "disconnected", c.storeRow("steam"), ">Connect<")
		page = c.get(path)
		contains(t, "disconnected", page, `name="input"`)
		lacks(t, "disconnected", page, account, "/disconnect", "/sync", "/wishlist", "in your library")
		calls := owned.calls
		c.post(path+"/sync", nil)
		runJobs(t, r)
		if owned.calls != calls {
			t.Error("synced while disconnected")
		}
		lacks(t, "the inbox without it", c.get("/inbox?show=ignored"), "Moss Circuit")

		c.post(path, form("input", id))
		runJobs(t, r)
		contains(t, id, c.get(path), id, "1 in your library", "1 not in your library", `value="1" checked`)
		contains(t, id, c.get("/inbox?show=ignored"), "Moss Circuit")
		lacks(t, id, c.get("/inbox?show=played"), "Moss Circuit", "Lantern Drift")
	}
	lacks(t, "another user", robin.get(path), account, other, "/disconnect")
	c.checkCatalan(path)
	robin.checkCatalan(path)
}

// Beside other stores, each page is its own store's.
func TestSteamBesideOthers(t *testing.T) {
	t.Parallel()
	c, _, _, _ := newStoresClient(t, func(c *Config) {
		c.Steam = &steamsync.Syncer{Store: &store.Store{DB: c.DB}, Shared: &store.Shared{DB: c.DB}, Queue: &jobs.Queue{DB: c.DB}, Steam: &fakeOwned{}, Log: c.Log, Now: c.Now}
	})
	contains(t, "Steam's", c.get("/settings/stores/steam"), "SteamID64 (17 digits) or profile link")
	contains(t, "GOG's", c.get("/settings/stores/gog"), "Username or profile link", `action="/settings/stores/gog"`)
	contains(t, "Steam's row", c.storeRow("steam"), ">Connect<")
	if w := c.req(http.MethodGet, "/settings/stores/nowhere", nil); w.Code != http.StatusNotFound {
		t.Errorf("a store there isn't: %d", w.Code)
	}
}

// Another account's page has nothing of the one before it.
func TestSteamAnotherAccount(t *testing.T) {
	t.Parallel()
	const path, other = "/settings/stores/steam", "76561190000000002"
	for _, tc := range []struct {
		name string
		set  func(*fakeOwned)
		says []string
	}{
		{"private", func(f *fakeOwned) { f.err = steam.ErrPrivate }, []string{"Private profile"}},
		{"unreachable", func(f *fakeOwned) { f.err = errors.New("down") }, []string{"Last sync failed"}},
		{"with no games", func(f *fakeOwned) { f.none = true }, []string{"Synced ", "0 games"}},
	} {
		c, _, r, owned := newSteamClient(t, true)
		c.post(path, form("input", "76561190000000001"))
		runJobs(t, r)
		c.post("/inbox/steam/10/track", form("then", "backlog"))
		contains(t, "the first", c.get(path), "1 in your library", "2 not in your library")
		contains(t, "the first's", c.get("/library?type=game&owned=steam"), "Lantern Drift")
		contains(t, "the first's", c.get("/inbox?show=played"), "Moss Circuit")
		none := func(what string) {
			t.Helper()
			lacks(t, what, c.get("/library?type=game&owned=steam"), "Lantern Drift")
			for _, show := range []string{"played", "unplayed"} {
				lacks(t, what, c.get("/inbox?show="+show), "Moss Circuit")
			}
		}
		c.post(path+"/disconnect", nil)
		none("disconnected")
		c.post(path, form("input", other))
		none("syncing")
		page := c.get(path)
		contains(t, "syncing", page, other, "Syncing…")
		lacks(t, "syncing", page, "in your library", " games", "Synced")
		tc.set(owned)
		runJobs(t, r)
		none(tc.name)
		page = c.get(path)
		contains(t, tc.name, page, append(tc.says, other)...)
		lacks(t, tc.name, page, "in your library")
		if tc.name != "with no games" {
			lacks(t, tc.name, page, "Synced", " games")
		}
	}
}

// An account that came with a library brought from elsewhere, before its
// first sync here.
func TestSteamNotSyncedYet(t *testing.T) {
	t.Parallel()
	var d *sql.DB
	c, _, _, _ := newSteamClient(t, true, func(c *Config) { d = c.DB })
	c.get("/settings") // makes the user
	if _, err := d.ExecContext(t.Context(), `UPDATE users SET steam_id = '76561190000000001'`); err != nil {
		t.Fatal(err)
	}
	page := c.get("/settings/stores/steam")
	contains(t, "page", page, `<span class="status">Not synced yet</span>`, "76561190000000001", "/sync")
	lacks(t, "page", page, "status-done", "0 games")
}

// Steam's row among the stores in Settings.
func TestSteamRow(t *testing.T) {
	t.Parallel()
	c, _, r, owned := newSteamClient(t, true)
	contains(t, "not connected", c.storeRow("steam"), ">Connect<")
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	row := c.storeRow("steam")
	contains(t, "syncing", row, "status-backlog", "Syncing…", `data-poll="store-list"`)
	lacks(t, "syncing", row, ">Connect<", " games")
	runJobs(t, r)
	row = c.storeRow("steam")
	contains(t, "synced", row, "status-done", "3 games")
	lacks(t, "synced", row, ">Connect<", "data-poll")
	for _, tc := range []struct {
		name        string
		err         error
		class, says string
	}{
		{"waiting to retry", errors.New("down"), "status-paused", "Last sync failed"},
		{"private", steam.ErrPrivate, "status-failed", "Private profile"},
		{"a bad key", &provider.StatusError{Status: http.StatusForbidden}, "status-paused", "Last sync failed"},
	} {
		owned.err = tc.err
		c.post("/settings/stores/steam/sync", nil)
		runJobs(t, r)
		row := c.storeRow("steam")
		contains(t, tc.name, row, tc.class, tc.says)
		lacks(t, tc.name, row, " games")
		page := c.get("/settings/stores/steam")
		contains(t, tc.name, page, `class="status `+tc.class+`">`+tc.says, "Synced ", `action="/settings/stores/steam/sync"`)
		if says := strings.Contains(page, "Make your game details public, then sync again."); says != (tc.err == steam.ErrPrivate) {
			t.Errorf("%s: says what to do: %v", tc.name, says)
		}
	}
}

// steamGames is IGDB knowing Lantern Drift's Steam app.
type steamGames struct{ fakeGames }

func (f steamGames) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	w, err := f.fakeGames.Fetch(ctx, typ, id)
	if err == nil {
		w.ExternalIDs["steam"] = "10"
	}
	return w, err
}

// Two Steam apps of one game: the entry has the hours of both, and links
// to the one IGDB says, or else to the one it was added from.
func TestSteamTwoApps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, app string
		source    provider.Source
	}{{"IGDB knows its app", "10", steamGames{}}, {"IGDB doesn't", "11", fakeGames{}}} {
		c, _, r, owned := newSteamClient(t, true, withSources(tc.source))
		owned.more = []steam.Game{{AppID: 11, Name: "Lantern Drift Demo", Minutes: 60}}
		c.post("/settings/stores/steam", form("input", "76561190000000001"))
		runJobs(t, r)
		to := c.post("/inbox/steam/11/track", form("then", "start"))
		if !strings.HasSuffix(to, "/start?hours=13.57&platform=PC&service=steam") {
			t.Errorf("%s: started, to %q", tc.name, to)
		}
		entry, _, _ := strings.Cut(to, "/start")
		contains(t, tc.name, c.get(entry), "https://store.steampowered.com/app/"+tc.app+"/")
	}
}

func TestSteamDisabled(t *testing.T) {
	t.Parallel()
	c, _, _, _ := newSteamClient(t, false)
	page := c.get("/settings/stores/steam")
	contains(t, "settings without a key", page, "Steam isn&#39;t set up on this server.")
	lacks(t, "settings without a key", page, `name="input"`, "/disconnect", "store-status")
	if w := c.req(http.MethodPost, "/settings/stores/steam", form("input", "76561190000000001")); w.Code != http.StatusNotFound {
		t.Errorf("saving without a key: %d", w.Code)
	}
	for _, do := range []string{"/sync", "/wishlist", "/disconnect"} {
		if w := c.req(http.MethodPost, "/settings/stores/steam"+do, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s without a key: %d", do, w.Code)
		}
	}
	others, _, _, _ := newStoresClient(t)
	contains(t, "no key, other stores", others.get("/settings/stores/steam"), "Steam isn&#39;t set up on this server.")
	page = c.get("/inbox?show=played")
	contains(t, "inbox without Steam", page, "New seasons of shows")
	lacks(t, "inbox without Steam", page, `href="/inbox?show=played"`)
}

// A played game Steam gives no last-played time isn't "never played".
func TestSteamInboxNoLastPlayed(t *testing.T) {
	t.Parallel()
	c, _, r, owned := newSteamClient(t, true)
	owned.undated = true
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	runJobs(t, r)
	page := c.get("/inbox?show=played")
	contains(t, "played", page, "Lantern Drift", `</span> · 13h</span>`)
	lacks(t, "played", page, "never played", "last played")
	contains(t, "others", c.get("/inbox?show=unplayed"), "Paper Harbor")
}

func TestSteamInbox(t *testing.T) {
	t.Parallel()
	c, robin, r, _ := newSteamClient(t, true)
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	runJobs(t, r)

	page := c.get("/inbox?show=played")
	contains(t, "inbox", page, "Lantern Drift", "Moss Circuit", "13h", "1h\u00a035min", `action="/inbox/steam/10/track"`, `action="/inbox/steam/20/ignore"`)
	lacks(t, "inbox", page, "Paper Harbor")
	if strings.Index(page, "Lantern Drift") > strings.Index(page, "Moss Circuit") {
		t.Error("not most recently played first")
	}
	contains(t, "others", c.get("/inbox?show=unplayed"), "Paper Harbor")
	none := c.get("/inbox?show=ignored")
	contains(t, "nothing ignored", none, "Nothing here.")
	lacks(t, "nothing ignored", none, `name="q"`)
	searched := c.get("/inbox?show=played&q=circ%C3%BCit+moss")
	contains(t, "searched", searched, "Moss Circuit")
	lacks(t, "searched", searched, "Lantern Drift")
	contains(t, "a game IGDB doesn't have", page, "not on IGDB")
	// Another user sees none of it and can't act on it.
	lacks(t, "robin's inbox", robin.get("/inbox"), "Lantern Drift")
	if w := robin.req(http.MethodPost, "/inbox/steam/10/ignore", form("ignore", "1")); w.Code != http.StatusNotFound {
		t.Errorf("robin ignoring alex's game: %d", w.Code)
	}
	if w := robin.req(http.MethodPost, "/inbox/steam/10/track", form("then", "start")); w.Code != http.StatusNotFound {
		t.Errorf("robin tracking alex's game: %d", w.Code)
	}

	// Matched: the IGDB game, on to the log sheet with Steam's hours.
	to := c.post("/inbox/steam/10/track", form("then", "start", "show", "played"))
	if !strings.HasPrefix(to, "/entries/") || !strings.HasSuffix(to, "/start?hours=12.57&platform=PC&service=steam&steam=10") {
		t.Fatalf("track went to %q", to)
	}
	sheet := c.get(to)
	contains(t, "log sheet", sheet, `name="hours" value="12.57"`, `name="platform" value="PC" list="platforms"`,
		`name="service" value="steam" checked`)
	entry := strings.TrimSuffix(to, "/start?hours=12.57&platform=PC&service=steam&steam=10")
	// Started on the day of the first achievement; 100% is for a finish.
	contains(t, "log sheet", sheet, `name="started_y" value="2026"`, `name="started_d" value="14"`, "Inferred from your first achievement")
	lacks(t, "log sheet", sheet, "checked><span>Today", `name="started_today" value="1" data-today="2026-10-24" checked`, "achievements unlocked")
	contains(t, "started later, in the Steam library", c.get(entry+"/start"), `name="service" value="steam" checked`)
	contains(t, "logged by hand", c.get(entry+"/log?status=done"), `name="service" value="" checked`)
	finish := c.get(entry + "/log?status=done&date=2026-10-20&steam=10")
	contains(t, "finish sheet", finish, `name="started_d" value="14"`, `name="finished_d" value="20"`,
		`name="completion" value="100%" checked`, "All 2 achievements unlocked")
	// Sent back, it still says what's as it was, and not what changed.
	refused := func(status string, kv ...string) string {
		t.Helper()
		w := c.req(http.MethodPost, entry+"/log", form(append([]string{"steam", "10", "status", status, "finished_y", "2026", "finished_m", "6", "finished_d", "1",
			"started_y", "2026", "started_m", "6"}, kv...)...))
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("a finish before its start: %d", w.Code)
		}
		return w.Body.String()
	}
	contains(t, "refused", refused("done", "started_d", "14", "completion", "100%"), "Inferred from your first achievement", "All 2 achievements unlocked", `name="steam" value="10"`)
	const inferred, unlocked = "Inferred from your first achievement", "All 2 achievements unlocked"
	for _, x := range []struct{ status, day, completion, has, lacks string }{
		{"done", "14", "beaten", inferred, unlocked},
		{"done", "15", "100%", unlocked, inferred},
		{"dropped", "14", "100%", inferred, unlocked},
	} {
		sheet := refused(x.status, "started_d", x.day, "completion", x.completion)
		contains(t, "refused, "+x.status+" "+x.completion, sheet, x.has)
		lacks(t, "refused, "+x.status+" "+x.completion, sheet, x.lacks)
	}
	// The done sheet has it all too, and hands it on to the whole form.
	sheet = c.get(entry + "/finish?date=2026-10-20&service=steam&platform=PC&steam=10")
	contains(t, "done sheet", sheet, `name="started" value="2026-06-14"`, `name="steam" value="10"`, inferred, unlocked, `value="100%" checked`)
	link := regexp.MustCompile(`href="(` + entry + `/log\?[^"]+)"`).FindStringSubmatch(sheet)
	if link == nil {
		t.Fatal("no All details on the done sheet")
	}
	contains(t, "its whole form", c.get(html.UnescapeString(link[1])), `name="started_d" value="14"`, `name="finished_d" value="20"`,
		`name="completion" value="100%" checked`, inferred, unlocked)
	for _, x := range []struct{ started, completion, has, lacks string }{
		{"2026-06-14", "beaten", inferred, unlocked},
		{"2026-06-15", "100%", unlocked, inferred},
	} {
		w := c.req(http.MethodPost, entry+"/finish", form("steam", "10", "started", x.started, "completion", x.completion, "finished", "2026-06-01"))
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("a finish before its start: %d", w.Code)
		}
		contains(t, "done sheet refused, "+x.started+" "+x.completion, w.Body.String(), x.has)
		lacks(t, "done sheet refused, "+x.started+" "+x.completion, w.Body.String(), x.lacks)
	}
	lacks(t, "given up", c.get(entry+"/log?status=dropped&date=2026-10-20&steam=10"), "achievements unlocked", `value="100%" checked`)
	// Not past the finish, nor from a game that isn't this entry's.
	lacks(t, "finished before the first achievement", c.get(entry+"/log?status=done&date=2026-06-13&steam=10"), "Inferred from")
	contains(t, "finished on the day of the first achievement", c.get(entry+"/log?status=done&date=2026-06-14&steam=10"), "Inferred from")
	for _, q := range []string{"20", "99", "x"} {
		lacks(t, "another game's achievements", c.get(entry+"/log?status=done&steam="+q), "Inferred from", "achievements unlocked")
	}

	page = c.get(entry)
	contains(t, "entry", page, "Lantern Drift", "2021", "https://store.steampowered.com/app/10/", `data-hook="medal"`)
	lacks(t, "entry before its achievements are read", page, `data-hook="achievements"`)
	runJobs(t, r)
	page = c.get(entry)
	contains(t, "entry", page, `data-hook="achievements"`, "All 2", "First Light", "Light a lamp.", "0.4% of players", "achievement rarest", "14 Jun 2026")
	lacks(t, "entry", page, "Locked", "hidden achievement", `id="achievements" data-hook="achievements" open`)
	contains(t, "entry scrolled", c.get(entry+"?n=100"), `id="achievements" data-hook="achievements" open`)
	lacks(t, "inbox after tracking", c.get("/inbox"), "Lantern Drift")
	// Tracking again just goes to the entry's log sheet.
	if again := c.post("/inbox/steam/10/track", form("then", "start")); !strings.HasPrefix(again, entry+"/start") {
		t.Errorf("tracking again went to %q", again)
	}

	// Unmatched, to the backlog: a custom game, and back to the inbox.
	if to := c.post("/inbox/steam/30/track", form("then", "backlog", "show", "unplayed")); to != "/inbox?show=unplayed" {
		t.Errorf("backlog went to %q", to)
	}
	contains(t, "backlog", c.get("/backlog"), "Paper Harbor")
	if to := c.post("/inbox/steam/30/track", form("then", "start")); strings.Contains(to, "steam=") {
		t.Errorf("a game with no achievements unlocked, tracked to %q", to)
	}

	// Ignore and bring back.
	if to := c.post("/inbox/steam/20/ignore", form("ignore", "1", "show", "played")); to != "/inbox?show=played" {
		t.Errorf("ignore went to %q", to)
	}
	lacks(t, "inbox after ignoring", c.get("/inbox"), "Moss Circuit")
	contains(t, "ignored", c.get("/inbox?show=ignored"), "Moss Circuit", `name="ignore" value="0"`)
	c.post("/inbox/steam/20/ignore", form("ignore", "0", "show", "ignored"))
	contains(t, "inbox after bringing back", c.get("/inbox"), "Moss Circuit")

	contains(t, "inbox", c.get("/inbox"), "Moss Circuit")
	lacks(t, "inbox, a game not all unlocked", c.get("/inbox"), `data-hook="medal"`)

	// Finishing defaults to the day last played, not today.
	to = c.post("/inbox/steam/20/track", form("then", "done"))
	contains(t, "track", to, "&steam=20")
	done := c.get(to)
	contains(t, "done sheet", done, `name="finished" value="2026-10-18"`, `name="service" value="steam"`, `name="platform" value="PC"`)
	lacks(t, "done sheet", done,
		"Inferred from" /* one of its achievements has no date */, "achievements unlocked", `value="100%" checked`)

	if w := c.req(http.MethodPost, "/inbox/steam/20/track", form("then", "nonsense")); w.Code != http.StatusNotFound {
		t.Errorf("bad then: %d", w.Code)
	}
	if w := c.req(http.MethodPost, "/inbox/steam/99/track", form("then", "start")); w.Code != http.StatusNotFound {
		t.Errorf("unknown app: %d", w.Code)
	}
}

// A game all unlocked has its medal among Add's results before it's in
// the library, and adding it there reads its achievements.
func TestSteamAdd(t *testing.T) {
	t.Parallel()
	c, robin, r, _ := newSteamClient(t, true)
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	runJobs(t, r)
	const search = "/add?type=game&q=lantern"
	page := c.get(search)
	contains(t, "results", page, "Lantern Drift II")
	if n := strings.Count(page, `data-hook="medal"`); n != 1 {
		t.Errorf("%d medals among the results", n)
	}
	lacks(t, "robin's results", robin.get(search), `data-hook="medal"`)
	entry, _, _ := strings.Cut(c.post("/add/catalog", form("source", "igdb", "id", "7010", "type", "game", "then", "backlog")), "?")
	runJobs(t, r)
	if !strings.HasPrefix(entry, "/entries/") {
		entry = regexp.MustCompile(`/entries/[a-z2-7]+`).FindString(c.get("/backlog"))
	}
	contains(t, "entry", c.get(entry), `data-hook="achievements"`)
}

// addsMeanwhile is IGDB answering after the user added the game elsewhere.
type addsMeanwhile struct {
	fakeGames
	add func()
}

func (a *addsMeanwhile) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	if add := a.add; add != nil {
		a.add = nil
		add()
	}
	return a.fakeGames.Fetch(ctx, typ, id)
}

// A game added while IGDB was asked about it isn't added twice, and goes
// on the backlog if that's what was tapped.
func TestTrackedMeanwhile(t *testing.T) {
	t.Parallel()
	for then, want := range map[string]int{"backlog": 1, "start": 0} {
		src := &addsMeanwhile{}
		c, _, r, _ := newSteamClient(t, true, withSources(src))
		c.post("/settings/stores/steam", form("input", "76561190000000001"))
		runJobs(t, r)
		src.add = func() {
			c.post("/add/catalog", form("source", "igdb", "id", "7010", "type", "game", "then", "none"))
		}
		c.post("/inbox/steam/10/track", form("then", then, "show", "played"))
		var entries, backlog int
		if err := r.Queue.DB.QueryRowContext(t.Context(), `SELECT count(*), sum(in_backlog) FROM library_entries`).Scan(&entries, &backlog); err != nil {
			t.Fatal(err)
		}
		if entries != 1 || backlog != want {
			t.Errorf("%s: %d entries, %d on the backlog, want %d", then, entries, backlog, want)
		}
	}
}

// mergedGame is IGDB answering with the game another was merged into.
type mergedGame struct{ fakeGames }

func (mergedGame) Fetch(context.Context, string, string) (*provider.Work, error) {
	return &provider.Work{Candidate: provider.Candidate{Source: "igdb", ID: "7011", Type: "game", Title: "Lantern Drift"},
		ExternalIDs: map[string]any{"igdb": int64(7011)}, Raw: []byte(`{"id":7011}`)}, nil
}

// A game in the library as another of IGDB's isn't added twice, and goes
// on the backlog if that's what was tapped.
func TestTrackedAsAnother(t *testing.T) {
	t.Parallel()
	c, _, r, _ := newSteamClient(t, true, withSources(mergedGame{}))
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	runJobs(t, r)
	c.post("/add/catalog", form("source", "igdb", "id", "7011", "type", "game", "then", "none"))
	for i, then := range []string{"start", "backlog"} {
		c.post("/inbox/steam/10/track", form("then", then, "show", "played"))
		var entries, backlog int
		if err := r.Queue.DB.QueryRowContext(t.Context(), `SELECT count(*), sum(in_backlog) FROM library_entries`).Scan(&entries, &backlog); err != nil {
			t.Fatal(err)
		}
		if entries != 1 || backlog != i {
			t.Errorf("%s: %d entries, %d on the backlog, want %d", then, entries, backlog, i)
		}
		// Forget what the first tap learned, that it's this game.
		if _, err := r.Queue.DB.ExecContext(t.Context(), `UPDATE works SET external_ids = '{"igdb": 7011}'`); err != nil {
			t.Fatal(err)
		}
	}
}

// Whichever way a game is added, its achievements are read; and without a
// Steam ID, asking for a sync queues none.
func TestAddedGamesAchievements(t *testing.T) {
	t.Parallel()
	c, _, r, _ := newSteamClient(t, true)
	jobsOf := func(kind string) (n int) {
		t.Helper()
		if err := r.Queue.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM jobs WHERE kind = ? AND done_at IS NULL`, kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	c.post("/settings/stores/steam/sync", form())
	if n := jobsOf(steamsync.Kind); n != 0 {
		t.Errorf("no Steam ID, but %d syncs queued", n)
	}
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	runJobs(t, r)
	for _, f := range []struct {
		path string
		form url.Values
	}{
		{"/inbox/steam/20/track", form("then", "start")}, // not on IGDB
		{"/share", form("source", "igdb", "id", "7010", "type", "game", "people", "Sam", "then", "start")},
	} {
		if _, err := r.Queue.DB.ExecContext(t.Context(), `DELETE FROM jobs; DELETE FROM steam_achievements; DELETE FROM steam_unlocks`); err != nil {
			t.Fatal(err)
		}
		c.post(f.path, f.form)
		if n := jobsOf(steamsync.KindAchievements) + jobsOf(steamsync.KindUnlocks); n == 0 {
			t.Errorf("%s: no achievements to be read", f.path)
		}
	}
	var recommended int
	if err := r.Queue.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM recommendations`).Scan(&recommended); err != nil || recommended != 1 {
		t.Errorf("%d recommendations, %v", recommended, err)
	}
}
