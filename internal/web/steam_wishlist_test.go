package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mechie/butaca/internal/provider/steam"
)

func (f *fakeOwned) Wishlist(context.Context, string) ([]steam.Wish, error) {
	if len(f.wishes) == 0 {
		return nil, steam.ErrNoWishlist
	}
	out := make([]steam.Wish, len(f.wishes))
	for i, w := range f.wishes {
		out[i] = steam.Wish{AppID: w.AppID, Added: time.Date(2024, 5, 3, 23, 0, 0, 0, time.UTC)}
	}
	return out, nil
}

func (f *fakeOwned) StoreItems(context.Context, []int64) ([]steam.StoreItem, error) {
	return f.wishes, nil
}

// withToast gets a page with the toast that w left for it.
func withToast(c *client, w *httptest.ResponseRecorder, path string) string {
	r := httptest.NewRequest(http.MethodGet, "https://butaca.example.ts.net"+path, http.NoBody)
	r.Header.Set(loginHeader, c.login)
	for _, k := range w.Result().Cookies() {
		r.AddCookie(k)
	}
	page := httptest.NewRecorder()
	c.h.ServeHTTP(page, r)
	return page.Body.String()
}

func TestSteamWishlist(t *testing.T) {
	t.Parallel()
	c, robin, r, owned := newSteamClient(t, true)
	owned.wishes = []steam.StoreItem{
		{AppID: 201, Name: "Saltpan Express", Release: "2022-01-01"},
		{AppID: 202, Name: "Moth Hotel", Release: "2027", Quarter: 2, Coming: true},
		{AppID: 203, Name: "Glass Orchard", Release: "2026-11-02", Coming: true},
		{AppID: 204, Name: "Kelp Radio", Coming: true},
		{AppID: 205, Name: "Tin Observatory", Release: "2026-10-24"},
		{AppID: 206, Name: "Hollow Tram", Release: "2021-01-01"},
	}
	const setting = `action="/settings/stores/steam/wishlist"`
	lacks(t, "settings before an ID", c.get("/settings/stores/steam"), setting)
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	runJobs(t, r)
	contains(t, "settings", c.get("/settings/stores/steam"), setting)
	lacks(t, "off", c.get("/inbox"), "Saltpan Express", `show=wishlist`)
	lacks(t, "off", c.get("/inbox?show=wishlist"), "Saltpan Express", "show=wishlist")

	if to := c.post("/settings/stores/steam/wishlist", form("wishlist", "1")); to != "/settings/stores/steam" {
		t.Errorf("turned on, to %q", to)
	}
	contains(t, "on", c.get("/settings/stores/steam"), `name="wishlist" value="1" checked`)
	runJobs(t, r)

	page := c.get("/inbox")
	contains(t, "inbox", page, "Out now", "Tin Observatory", "out 24 Oct 2026 · on your wishlist",
		"On your wishlist", "Saltpan Express", "since ",
		"coming 2 Nov 2026", "coming Q2 2027", "Kelp Radio", "to be announced",
		`href="/inbox?show=seasons">New <span class="n">1</span>`, `href="/inbox?show=coming">Upcoming <span class="n">3</span>`)
	lacks(t, "a quarter's made-up day", page, "30 Jun")
	c.checkCatalan("/inbox")
	contains(t, "Steam's tab counts games played and wished for", page, `href="/inbox?show=played">Games <span class="n">4</span>`)
	contains(t, "new tab", c.get("/inbox?show=seasons"), "Tin Observatory")
	lacks(t, "new tab", c.get("/inbox?show=seasons"), "Saltpan Express", "Moth Hotel")
	contains(t, "upcoming tab", c.get("/inbox?show=coming"), "Moth Hotel", "Glass Orchard", "Kelp Radio")
	lacks(t, "upcoming tab", c.get("/inbox?show=coming"), "Saltpan Express", "Tin Observatory")
	wishes := c.get("/inbox?show=wishlist")
	contains(t, "wishlist tab", wishes, "Saltpan Express", "Hollow Tram", "2 games", `href="/inbox?show=wishlist">Wishlist <span class="n">2</span>`)
	lacks(t, "wishlist tab", wishes, "Tin Observatory", "Lantern Drift")
	searched := c.get("/inbox?show=wishlist&q=tr%C3%A0m+hollow")
	contains(t, "searched", searched, "Hollow Tram")
	lacks(t, "searched", searched, "Saltpan Express")
	lacks(t, "played tab", c.get("/inbox?show=played"), "Saltpan Express", "Tin Observatory")
	lacks(t, "robin's", robin.get("/inbox"), "Saltpan Express")
	for _, do := range []string{"track", "skip"} {
		if w := robin.req(http.MethodPost, "/inbox/wishlist/201/"+do, form("then", "backlog")); w.Code != http.StatusNotFound {
			t.Errorf("robin's %s: %d", do, w.Code)
		}
	}

	// Skip, and Undo from its toast; then skip for good, and bring back.
	w := c.req(http.MethodPost, "/inbox/wishlist/206/skip", form("show", "wishlist", "q", "hollow"))
	if to := w.Header().Get("Location"); to != "/inbox?q=hollow&show=wishlist" {
		t.Errorf("skipped, to %q", to)
	}
	contains(t, "toast", withToast(c, w, "/inbox"), "Skipped Hollow Tram", `action="/inbox/wishlist/206/skip"`, `name="skip" value="0"`)
	lacks(t, "skipped", c.get("/inbox?show=wishlist"), "Hollow Tram")
	contains(t, "ignored tab", c.get("/inbox?show=ignored"), "Hollow Tram", "Bring back", `Ignored <span class="n">1</span>`)
	contains(t, "Steam's ignored", c.get("/inbox?show=ignored&store=steam"), "Hollow Tram", `Ignored <span class="n">1</span>`)
	ofGOG := c.get("/inbox?show=ignored&store=gog")
	contains(t, "GOG's ignored", ofGOG, `Ignored <span class="n">0</span>`)
	lacks(t, "GOG's ignored", ofGOG, "Hollow Tram")
	c.post("/inbox/steam/20/ignore", form("ignore", "1"))
	contains(t, "ignored tab, with one ignored", c.get("/inbox?show=ignored"), "Hollow Tram", "Moss Circuit", `Ignored <span class="n">2</span>`)
	if to := c.post("/inbox/wishlist/206/skip", form("skip", "0", "back", "/inbox?show=wishlist")); to != "/inbox?show=wishlist" {
		t.Errorf("undone, to %q", to)
	}
	contains(t, "back", c.get("/inbox?show=wishlist"), "Hollow Tram")

	// On the backlog it's gone until it's out, then it's news.
	if to := c.post("/inbox/wishlist/202/track", form("then", "backlog", "show", "coming")); to != "/inbox?show=coming" {
		t.Errorf("backlogged, to %q", to)
	}
	contains(t, "backlog", c.get("/backlog"), "Moth Hotel")
	lacks(t, "after the backlog", c.get("/inbox"), "Moth Hotel")
	if to := c.post("/inbox/wishlist/205/track", form("then", "start")); !strings.Contains(to, "/start?") || !strings.Contains(to, "service=steam") || !strings.Contains(to, "platform=PC") {
		t.Errorf("started, to %q", to)
	}
	// Finished while it's still wished for, it was played somewhere else.
	for app, says := range map[string]string{"205": "", "206": "toast.added"} { // the first is in the library by now
		w := c.req(http.MethodPost, "/inbox/wishlist/"+app+"/track", form("then", "done"))
		if to := w.Header().Get("Location"); !strings.HasSuffix(to, "/finish?back=%2Finbox") {
			t.Errorf("finished: on to %q", to)
		}
		said := ""
		if len(w.Result().Cookies()) > 0 {
			said = toastValues(t, w).Get("m")
		}
		if said != says {
			t.Errorf("%s: its sheet closed instead, it says %q, want %q", app, said, says)
		}
	}
	// In the library since the page was shown, it still goes on the backlog.
	c.post("/inbox/wishlist/201/track", form("then", "start"))
	lacks(t, "before", c.get("/backlog"), "Saltpan Express")
	c.post("/inbox/wishlist/201/track", form("then", "backlog"))
	contains(t, "after", c.get("/backlog"), "Saltpan Express")
	if w := c.req(http.MethodPost, "/inbox/wishlist/201/track", form("then", "nothing")); w.Code != http.StatusNotFound {
		t.Errorf("track with no then: %d", w.Code)
	}

	if to := c.post("/settings/stores/steam/wishlist", form()); to != "/settings/stores/steam" {
		t.Errorf("turned off, to %q", to)
	}
	lacks(t, "off again", c.get("/inbox"), "Saltpan Express")
	lacks(t, "off again", c.get("/settings/stores/steam"), `value="1" checked`)
}

func TestSteamWishlistHidden(t *testing.T) {
	t.Parallel()
	c, _, r, owned := newSteamClient(t, true)
	const problem = "Steam returned no wishlist"
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	runJobs(t, r)
	lacks(t, "off", c.get("/settings/stores/steam"), problem)
	c.post("/settings/stores/steam/wishlist", form("wishlist", "1"))
	lacks(t, "not read yet", c.get("/settings/stores/steam"), problem)
	runJobs(t, r)
	contains(t, "hidden", c.get("/settings/stores/steam"), problem)
	owned.wishes = []steam.StoreItem{{AppID: 201, Name: "Saltpan Express"}}
	c.post("/settings/stores/steam/sync", form())
	runJobs(t, r)
	lacks(t, "visible", c.get("/settings/stores/steam"), problem)

	// An account that owns nothing has synced all the same.
	c, _, r, owned = newSteamClient(t, true)
	owned.none = true
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	c.post("/settings/stores/steam/wishlist", form("wishlist", "1"))
	contains(t, "nothing owned, before", c.get("/settings/stores/steam"), "Syncing…")
	runJobs(t, r)
	contains(t, "nothing owned", c.get("/settings/stores/steam"), problem, "Synced ")
	c.post("/settings/stores/steam/sync", form())
	contains(t, "syncing again", c.get("/settings/stores/steam"), "Syncing…")
	lacks(t, "syncing again", c.get("/settings/stores/steam"), problem)

	off, _, _, _ := newSteamClient(t, false)
	if w := off.req(http.MethodPost, "/settings/stores/steam/wishlist", form("wishlist", "1")); w.Code != http.StatusNotFound {
		t.Errorf("without a Steam key: %d", w.Code)
	}
}

// A backlogged game turns up on the day it's out where the user is.
func TestSteamWishlistLocalDay(t *testing.T) {
	t.Parallel()
	c, _, r, owned := newSteamClient(t, true, at(time.Date(2026, 11, 1, 23, 30, 0, 0, time.UTC)))
	owned.wishes = []steam.StoreItem{{AppID: 203, Name: "Glass Orchard", Release: "2026-11-02", Coming: true}}
	c.post("/settings/stores/steam", form("input", "76561190000000001"))
	c.post("/settings/stores/steam/wishlist", form("wishlist", "1"))
	runJobs(t, r)
	c.post("/inbox/wishlist/203/track", form("then", "backlog"))
	lacks(t, "in UTC", c.get("/inbox"), "Out now")
	c.tz = "Europe/Madrid"
	contains(t, "in Madrid", c.get("/inbox"), "Out now", "Glass Orchard", "on your backlog")
}

// A game added from Steam takes Steam's cover when IGDB has none.
func TestSteamCover(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, _, r, owned := newSteamClient(t, true, withCovers(t.TempDir()))
		owned.wishes = []steam.StoreItem{
			{AppID: 10, Cover: "https://image.tmdb.org/red.png"},
			{AppID: 201, Name: "Saltpan Express", Release: "2022-01-01", Cover: "https://image.tmdb.org/blue.png"},
		}
		c.post("/settings/stores/steam", form("input", "76561190000000001"))
		c.post("/settings/stores/steam/wishlist", form("wishlist", "1"))
		runJobs(t, r)
		for _, path := range []string{"/inbox/steam/10/track", "/inbox/wishlist/201/track"} {
			entry, _, _ := strings.Cut(c.post(path, form("then", "start")), "/start")
			contains(t, path, c.get(entry), `src="/covers/`)
		}
	})
}
