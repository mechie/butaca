package web

import (
	"bytes"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

func TestInboxNewSeasons(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, alex, "")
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
	ids := testIDs(t, d)
	h := New(Config{DB: d, IDs: ids, AllowedLogins: []string{alex, "robin@example.com"}, Version: "test",
		Log: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)), Now: func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) }})
	c := &client{t: t, h: h, login: alex, ids: ids}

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

func TestHead(t *testing.T) {
	rows := []int{1, 2, 3, 4, 5}
	if got := head(rows, inboxPreview); len(got) != inboxPreview {
		t.Errorf("head of 5: %v", got)
	}
	if got := head(rows[:2], inboxPreview); len(got) != 2 {
		t.Errorf("head of 2: %v", got)
	}
}
