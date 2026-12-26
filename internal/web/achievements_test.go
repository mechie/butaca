package web

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// The demo's Steam games, on every page that shows their achievements.
func TestAchievementsOnDemo(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	c := newApp(t, d)
	c.get("/")
	if err := demo.Seed(ctx, &store.Store{DB: d}, 1, testNow(), ""); err != nil {
		t.Fatal(err)
	}
	ids := testIDs(t, d)
	var untracked string
	if err := d.QueryRowContext(ctx, `SELECT title FROM v_library WHERE user_id = 1 AND type = 'movie' ORDER BY entry_id LIMIT 1`).Scan(&untracked); err != nil {
		t.Fatal(err)
	}
	url := func(title string) string {
		t.Helper()
		var id int64
		if err := d.QueryRowContext(ctx, `SELECT entry_id FROM v_library WHERE user_id = 1 AND title = ?1`, title).Scan(&id); err != nil {
			t.Fatal(title, err)
		}
		return "/entries/" + ids.Encode(id)
	}
	names := func(page string) []string {
		var out []string
		for _, m := range regexp.MustCompile(`data-hook="name">([^<]*)<`).FindAllStringSubmatch(page, -1) {
			out = append(out, m[1])
		}
		return out
	}

	market := c.get(url("Lantern Market"))
	contains(t, "under way", market, "7 of 12", "2 hidden achievements", "Unlocked", "Locked", `achievement rarest"`, `achievement rare"`, `achievement locked"`)
	lacks(t, "under way", market, `data-hook="medal"`, "<details class=\"achievements\" open")
	want := "Closing Time,Regulars,Paper Cuts,Rain Check,The Cat Came Back,Good Neighbours,Open for Business,Night Shift,One of Each,Master of Fire,The Thirteenth Stall,Lights Out"
	if got := strings.Join(names(market), ","); got != want {
		t.Errorf("in order %s", got)
	}

	// A long list comes a page at a time, open once it's been scrolled.
	pastures := url("Endless Pastures")
	page := c.get(pastures)
	contains(t, "all unlocked", page, "All 60", `data-hook="medal"`)
	lacks(t, "all unlocked", page, "hidden achievement", `achievement locked"`)
	some := len(names(page))
	if some == 0 || some >= 60 {
		t.Errorf("%d of 60 at first", some)
	}
	if n := len(names(c.get(pastures + "?n=60"))); n != 60 {
		t.Errorf("%d of 60 once scrolled", n)
	}
	lacks(t, "a game not on Steam", c.get(url(untracked)), `data-hook="achievements"`)

	health := c.get("/health")
	contains(t, "health, played and not logged", c.get("/health?show=unlogged"), "Copper Canyon Line", "5h\u00a040min", "Last played", `href="`+url("Copper Canyon Line")+`" aria-describedby=`)
	lacks(t, "health, only people", c.get("/health?show=people"), "Copper Canyon Line")
	contains(t, "health, only those", c.get("/health?show=unmarked"), "60 of 60 achievements")
	lacks(t, "health, only people", c.get("/health?show=people"), "60 of 60 achievements")
	contains(t, "health", health, "Not marked 100%", "60 of 60 achievements", `href="`+pastures+`" aria-describedby=`)
	id := strings.TrimPrefix(pastures, "/entries/")
	c.post("/health/dismiss", form("check", "unmarked", "a", id))
	lacks(t, "health, dismissed", c.get("/health"), "60 of 60 achievements")
	contains(t, "what's dismissed", c.get("/health?dismissed=1"), "60 of 60 achievements")
	contains(t, "a dismissed game", c.get(pastures), `data-hook="medal"`)
	if w := c.req(http.MethodPost, "/health/dismiss", form("check", "unmarked", "a", strings.TrimPrefix(url("Lantern Market"), "/entries/"))); w.Code != http.StatusNotFound {
		t.Errorf("dismissing what isn't a problem: %d", w.Code)
	}

	all := c.get("/stats/all")
	contains(t, "all time", all, "Achievements", "Games at 100%", "Rarest achievements", "Closing Time", "Closest to 100%", "5 of 6", "No Lifeboats")
	lacks(t, "all time", all, "Lights Out")
	// What isn't dated is in no year.
	var years, perfect int
	for y := 2020; y <= testNow().Year(); y++ {
		page := c.get(fmt.Sprintf("/stats/%d", y))
		years += tileValue(t, page, "Achievements")
		perfect += tileValue(t, page, "Games at 100%")
	}
	if n := tileValue(t, all, "Games at 100%"); n != 2 || perfect != n {
		t.Errorf("%d games at 100%% in all and %d over the years, want 2", n, perfect)
	}
	if n := tileValue(t, all, "Achievements"); n != years+2 {
		t.Errorf("%d unlocked in all and %d over the years, want 2 more", n, years)
	}

	// The list's length counts the locked ones too.
	if _, err := d.ExecContext(ctx, `DELETE FROM steam_unlocks WHERE app_id = 3910004 AND key > 'ACH_10'`); err != nil {
		t.Fatal(err)
	}
	contains(t, "a long list, most of it locked", c.get(pastures), `data-hook="grow"`)
}

// tileValue is the number on a Stats tile; 0 without one.
func tileValue(t *testing.T, page, label string) int {
	t.Helper()
	text := regexp.MustCompile(`\s+`).ReplaceAllString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(page, " "), " ")
	m := regexp.MustCompile(`([\d,]+) ` + regexp.QuoteMeta(label)).FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	n := 0
	for _, r := range m[1] {
		if r != ',' {
			n = 10*n + int(r-'0')
		}
	}
	return n
}

func TestPlayers(t *testing.T) {
	t.Parallel()
	for rarity, want := range map[float64]string{100: "100.0", 43: "43.0", 0.064: "0.1", 0.05: "0.1", 0.04: "<0.1", 0: "<0.1"} {
		if got := players(i18n.For("en"), rarity); got != want+"% of players" {
			t.Errorf("%v: %q", rarity, got)
		}
	}
	if got := players(i18n.For("ca"), 0); got != "<0,1\u00a0% dels jugadors" {
		t.Errorf("in Catalan: %q", got)
	}
}

func TestUnlocked(t *testing.T) {
	t.Parallel()
	if n := unlocked([]store.GameUnlocks{{N: 3}, {N: 4}}); n != 7 {
		t.Errorf("%d unlocked", n)
	}
}
