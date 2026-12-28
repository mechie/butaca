package web

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/storesync"
)

func TestStoreWishlist(t *testing.T) {
	t.Parallel()
	c, gog, _, r := newStoresClient(t)
	gog.wishes = []storesync.Wish{
		{ID: "11", Name: "Saltpan Express"},
		{ID: "12", Name: "Moth Hotel", Coming: true, Release: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)},
		{ID: "13", Name: "Tin Observatory", Release: time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC)},
	}
	const path = "/settings/stores/gog"
	const setting = `action="/settings/stores/gog/wishlist"`
	lacks(t, "before an account", c.get(path), setting)
	if w := c.req(http.MethodPost, path+"/wishlist", form("wishlist", "1")); w.Code != http.StatusNotFound {
		t.Errorf("turned on with no account: %d", w.Code)
	}
	c.post(path, form("input", "s3cret-key"))
	runJobs(t, r)
	page := c.get(path)
	contains(t, "connected", page, setting)
	lacks(t, "connected", page, `value="1" checked`)
	lacks(t, "off", c.get("/inbox?show=wishlist"), "Saltpan Express", "show=wishlist")

	if to := c.post(path+"/wishlist", form("wishlist", "1")); to != path {
		t.Errorf("turned on, to %q", to)
	}
	runJobs(t, r)
	contains(t, "on", c.get(path), `name="wishlist" value="1" checked`)
	page = c.get("/inbox")
	contains(t, "inbox", page, "Out now", "Tin Observatory", "Saltpan Express", "Moth Hotel", "coming 2 Nov 2026")
	contains(t, "tab", c.get("/inbox?show=wishlist"), "Saltpan Express", `href="/inbox?show=wishlist">Wishlist <span class="n">1</span>`)
	c.checkCatalan("/inbox")

	action := func(name string) string {
		t.Helper()
		page := c.get("/inbox")
		_, row, _ := strings.Cut(page, `<span class="title">`+name)
		_, row, _ = strings.Cut(row, `action="/inbox/wishlist/games/`)
		id, _, ok := strings.Cut(row, "/")
		if !ok {
			t.Fatalf("no form for %s", name)
		}
		return "/inbox/wishlist/games/" + id
	}
	saltpan := action("Saltpan Express")
	w := c.req(http.MethodPost, saltpan+"/skip", form("show", "wishlist"))
	contains(t, "toast", withToast(c, w, "/inbox"), "Skipped Saltpan Express", `action="`+saltpan+`/skip"`, `name="skip" value="0"`)
	lacks(t, "skipped", c.get("/inbox?show=wishlist"), "Saltpan Express")
	contains(t, "GOG's ignored", c.get("/inbox?show=ignored&store=gog"), "Saltpan Express", `Ignored <span class="n">1</span>`)
	lacks(t, "Epic's ignored", c.get("/inbox?show=ignored&store=epic"), "Saltpan Express")
	c.post(saltpan+"/skip", form("skip", "0"))
	contains(t, "undone", c.get("/inbox?show=wishlist"), "Saltpan Express")

	if to := c.post(action("Tin Observatory")+"/track", form("then", "start")); !strings.Contains(to, "service=gog") || strings.Contains(to, "platform") {
		t.Errorf("started, to %q", to)
	}
	c.post(saltpan+"/track", form("then", "backlog"))
	contains(t, "backlog", c.get("/backlog"), "Saltpan Express")
	lacks(t, "after the backlog", c.get("/inbox"), "Saltpan Express", "Tin Observatory")

	c.post(path+"/wishlist", form())
	lacks(t, "off again", c.get("/inbox"), "Moth Hotel")
	for _, service := range []string{"epic", "battlenet", "steam", "nowhere"} {
		if w := c.req(http.MethodPost, "/settings/stores/"+service+"/wishlist", form("wishlist", "1")); w.Code != http.StatusNotFound {
			t.Errorf("%s's: %d", service, w.Code)
		}
	}
	lacks(t, "a store without one", c.get("/settings/stores/epic"), "/wishlist")
}

func TestStoreWishlistUnread(t *testing.T) {
	t.Parallel()
	c, gog, _, r := newStoresClient(t)
	const path, problem = "/settings/stores/gog", "Is your GOG profile public?"
	c.post(path, form("input", "s3cret-key"))
	runJobs(t, r)
	lacks(t, "off", c.get(path), problem)
	gog.wishErr = errors.New("down")
	c.post(path+"/wishlist", form("wishlist", "1"))
	lacks(t, "not read yet", c.get(path), problem)
	runJobs(t, r)
	contains(t, "unread", c.get(path), problem, "Synced ", `href="https://www.gog.com/account/settings/privacy"`)
	c.checkCatalan(path)
	gog.wishErr = nil
	c.post(path+"/sync", nil)
	runJobs(t, r)
	lacks(t, "read", c.get(path), problem)
}
