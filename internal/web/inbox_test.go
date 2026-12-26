package web

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

func TestInboxNewSeasons(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	// Finished in 2025: season 3 aired since, season 4 is announced; a
	// second show has only an announced season.
	addShow := func(id int, title string, dates ...fuzzy.Date) (int64, []int64) {
		w := store.CatalogWork{Type: "show", Title: title, Source: "tmdb", ExternalIDs: map[string]any{"tmdb": id}}
		for i, date := range dates {
			w.Seasons = append(w.Seasons, store.CatalogSeason{Number: i + 1, Title: "Season", ReleaseDate: date,
				ExternalIDs: map[string]any{"tmdb": id*10 + i}})
		}
		a, err := st.AddFromCatalog(ctx, u.ID, w, false)
		if err != nil {
			t.Fatal(err)
		}
		e, err := st.Entry(ctx, u.ID, a.EntryID)
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for _, s := range e.Seasons {
			ids = append(ids, s.ID)
		}
		return a.EntryID, ids
	}
	radio, rs := addShow(1, "Saltmarsh Radio", "2023-01", "2024-01", "2026-10-02", "2027-03-14")
	lamps, ls := addShow(2, "The Lamplighters", "2024-05", "")
	for _, p := range []struct {
		entry, season int64
		finished      fuzzy.Date
	}{{radio, rs[0], "2024-03"}, {radio, rs[1], "2025-02"}, {lamps, ls[0], "2025-06"}} {
		if _, err := st.AddPass(ctx, u.ID, p.entry, store.PassInput{SeasonID: p.season, Status: "done", Finished: p.finished}); err != nil {
			t.Fatal(err)
		}
	}
	c := newApp(t, d)

	page := c.get("/inbox")
	contains(t, "inbox", page, "Saltmarsh Radio", "S3 aired", "The Lamplighters", "S2 announced",
		`href="/entries/`+c.id(radio)+`/start?season=`+c.id(rs[2])+`"`,
		`action="/inbox/`+c.id(radio)+`/skip"`, `action="/inbox/`+c.id(lamps)+`/backlog"`)
	lacks(t, "inbox without Steam", page, `href="/inbox?show=played"`)
	// Each kind has a tab of its own: aired on New, announced on Upcoming.
	contains(t, "tabs", page, `href="/inbox?show=seasons">New <span class="n">1</span>`, `href="/inbox?show=coming">Upcoming <span class="n">1</span>`)
	contains(t, "new tab", c.get("/inbox?show=seasons"), "Saltmarsh Radio")
	lacks(t, "new tab", c.get("/inbox?show=seasons"), "The Lamplighters")
	contains(t, "upcoming tab", c.get("/inbox?show=coming"), "The Lamplighters")
	lacks(t, "upcoming tab", c.get("/inbox?show=coming"), "Saltmarsh Radio")
	if strings.Index(page, "Saltmarsh Radio") > strings.Index(page, "The Lamplighters") {
		t.Error("announced seasons before aired ones")
	}
	contains(t, "menu", c.get("/"), `<a href="/inbox" class="waiting">`, `<b class="count">1</b>`)
	lacks(t, "offline page, cached for whoever comes next", c.get("/offline"), `class="waiting"`, `class="count"`)
	c.checkCatalan("/inbox")
	lacks(t, "robin's inbox", c.as("robin@example.com").get("/inbox"), "Saltmarsh Radio")

	w := c.req(http.MethodPost, "/inbox/"+c.id(radio)+"/skip", form("show", "seasons"))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/inbox?show=seasons" {
		t.Fatalf("skip: %d %s", w.Code, w.Header().Get("Location"))
	}
	if !strings.Contains(w.Header().Get("Set-Cookie"), toastCookie+"=") {
		t.Error("no toast after skipping")
	}
	lacks(t, "after skipping", c.get("/inbox"), "Saltmarsh Radio")
	lacks(t, "menu after skipping", c.get("/"), `<a href="/inbox" class="waiting">`)

	c.post("/inbox/"+c.id(lamps)+"/backlog", form("show", "all"))
	contains(t, "backlog", c.get("/backlog"), "The Lamplighters")
	contains(t, "empty inbox", c.get("/inbox"), "Nothing new.")
}

// New and Upcoming each count seasons and series entries together, and All
// previews three rows of Upcoming.
func TestInboxCountsSeasonsAndSeries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	fatal := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, alex, "")
	fatal(err)
	for i, released := range []fuzzy.Date{"2025-09", "", ""} {
		i++
		show, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "show", Title: fmt.Sprint("Show ", i), Source: "tmdb", ExternalIDs: map[string]any{"tmdb": i},
			Seasons: []store.CatalogSeason{
				{Number: 1, Title: "Season", ReleaseDate: "2024-05", ExternalIDs: map[string]any{"tmdb": i * 10}},
				{Number: 2, Title: "Season", ReleaseDate: released, ExternalIDs: map[string]any{"tmdb": i*10 + 1}},
			}}, false)
		fatal(err)
		e, err := st.Entry(ctx, u.ID, show.EntryID)
		fatal(err)
		_, err = st.AddPass(ctx, u.ID, show.EntryID, store.PassInput{SeasonID: e.Seasons[0].ID, Status: "done", Finished: "2025-06"})
		fatal(err)

		first, series := fmt.Sprint(i*100), fmt.Sprint("Series ", i)
		book, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "book", Title: series, Source: "hardcover",
			ExternalIDs: map[string]any{"hardcover": i * 100, "hardcover_series": i}}, false)
		fatal(err)
		_, err = st.AddPass(ctx, u.ID, book.EntryID, store.PassInput{Status: "done", Finished: "2025-01"})
		fatal(err)
		_, err = (&store.Shared{DB: d}).ApplySeries(ctx, "hardcover", fmt.Sprint(i), &provider.Series{Name: series, Members: []provider.SeriesMember{
			{Number: "1", Candidate: provider.Candidate{Source: "hardcover", ID: first, Type: "book", Title: series, ReleaseDate: "2023-01-01"}},
			{Number: "2", Candidate: provider.Candidate{Source: "hardcover", ID: first + "1", Type: "book", Title: series + ", again", ReleaseDate: released}},
		}})
		fatal(err)
	}
	// Two games of a wishlist are upcoming too, after the rest.
	const account = "76561190000000001"
	fatal(st.SetSteamID(ctx, u.ID, account))
	fatal(st.SetSteamWishlist(ctx, u.ID, true))
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fatal(st.SaveSteamWishlist(ctx, u.ID, account, []store.SteamWish{{AppID: 1}, {AppID: 2}}, at))
	fatal(st.SetSteamWishDetails(ctx, u.ID, account, []int64{1, 2}, map[int64]store.WishDetails{1: {Name: "Kelp", Unreleased: true}, 2: {Name: "Moth", Unreleased: true}}, at))

	c := newApp(t, d)
	for path, rows := range map[string]int{"/inbox": 2 + inboxPreview, "/inbox?show=seasons": 2, "/inbox?show=coming": 6} {
		page := c.get(path)
		if n := strings.Count(page, `<li class="row`); n != rows {
			t.Errorf("%s: %d rows, want %d", path, n, rows)
		}
		for tab, n := range map[string]int{"seasons": 2, "coming": 6} {
			if !regexp.MustCompile(fmt.Sprintf(`href="/inbox\?show=%s"[^>]*>[^<]*<span[^>]*>%d<`, tab, n)).MatchString(page) {
				t.Errorf("%s: the %s tab doesn't count %d", path, tab, n)
			}
		}
		if all := strings.Contains(page, `<a href="/inbox?show=coming">See all 6 ›</a>`); all != (path == "/inbox") {
			t.Errorf("%s: See all 6 offered: %v", path, all)
		}
	}
}

func TestHead(t *testing.T) {
	t.Parallel()
	rows := []int{1, 2, 3, 4, 5}
	if got := head(rows, inboxPreview); len(got) != inboxPreview {
		t.Errorf("head of 5: %v", got)
	}
	if got := head(rows[:2], inboxPreview); len(got) != 2 {
		t.Errorf("head of 2: %v", got)
	}
}
