package web

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/store"
)

func TestListsGrow(t *testing.T) {
	t.Parallel()
	c := newApp(t, dbtest.Migrated(t), func(c *Config) { c.ListBatch = 2 })
	for _, title := range []string{"Ash Garden", "Brine Tower", "Copper Kite"} {
		c.post("/add", form("type", "book", "title", title, "then", "backlog"))
	}
	for _, name := range []string{"Alex Moss", "Bea Lund", "Cai Rook"} {
		c.post("/people", form("name", name))
	}

	lib := c.get("/library?sort=title")
	contains(t, "first batch", lib, "Ash Garden", "Brine Tower", `href="/library?n=4&amp;sort=title" data-grow="2"`, "3 titles")
	lacks(t, "first batch", lib, "Copper Kite")
	rest := c.get("/library?sort=title&n=4&from=2")
	contains(t, "next batch", rest, "Copper Kite")
	lacks(t, "next batch", rest, "Ash Garden", `data-hook="grow"`)
	if all := c.get("/library?sort=title&n=4"); !strings.Contains(all, "Ash Garden") || !strings.Contains(all, "Copper Kite") {
		t.Error("n=4 should show every row")
	}

	people := c.get("/people")
	contains(t, "people", people, "3 people", `href="/people?n=4" data-grow="2"`)
	found := c.get("/people?q=bea")
	contains(t, "search", found, "1 person", "Bea Lund")
	lacks(t, "search", found, "Alex Moss", `data-hook="grow"`)
	none := c.get("/people?q=zz")
	contains(t, "no match", none, "Nothing matches.", "/people/new")
	lacks(t, "no match", none, "No one here yet.")
}

func TestActivityGrows(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	c := newApp(t, d, func(c *Config) { c.ListBatch = 2 })
	c.get("/settings")
	if _, err := d.Exec(`INSERT INTO oauth_clients (id, name, redirect_uris, created_at)
		VALUES ('c1', 'Claude', '["https://claude.ai/api/mcp/auth_callback"]', '2026-10-24T11:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO oauth_grants (id, user_id, client_id, scope, resource, created_at, expires_at)
		SELECT 6, id, 'c1', 'library:read library:write', 'https://butaca-mcp.example.ts.net/mcp', '2026-09-01T11:00:00Z', '2027-09-01T11:00:00Z'
		FROM users WHERE auth_subject = ?`, alex); err != nil {
		t.Fatal(err)
	}
	var u int64
	if err := d.QueryRow(`SELECT id FROM users WHERE auth_subject = ?`, alex).Scan(&u); err != nil {
		t.Fatal(err)
	}
	st := &store.Store{DB: d}
	var oldest int64
	for _, title := range []string{"Ash Garden", "Brine Tower", "Copper Kite"} {
		id, err := st.Record(t.Context(), u, 6, "add_work", func(ctx context.Context) (string, error) {
			_, err := st.AddEntry(ctx, u, store.NewEntry{Type: "book", Title: title, Backlog: true})
			return title, err
		})
		if err != nil {
			t.Fatal(err)
		}
		if oldest == 0 {
			oldest = id
		}
	}

	page := "/settings/connections/" + c.id(6)
	first := c.get(page)
	contains(t, "first batch", first, `id="actions-rows"`, "Copper Kite", "Brine Tower", `href="`+page+`?n=4" data-grow="2"`)
	lacks(t, "first batch", first, "Ash Garden")
	rest := c.get(page + "?n=4&from=2")
	contains(t, "next batch", rest, "Ash Garden", `class="label history-day" data-key="`, `class="history-event" data-key="`)
	lacks(t, "next batch", rest, "Brine Tower", `data-hook="grow"`)

	// Undo comes back to as many actions as were shown.
	contains(t, "an action's Undo", rest, `<form method="get" action="/settings/actions/`+c.id(oldest)+`/undo"><input type="hidden" name="n" value="4">`)
	undo := "/settings/actions/" + c.id(oldest) + "/undo"
	contains(t, "confirming Undo", c.get(undo+"?n=4"), `name="n" value="4"`, `href="`+page+`?n=4" data-leave`)
	if loc := c.post(undo, form("n", "4")); loc != page+"?n=4" {
		t.Errorf("after undoing: %s", loc)
	}
}

func TestBacklogGrows(t *testing.T) {
	t.Parallel()
	c := newApp(t, dbtest.Migrated(t), func(c *Config) { c.ListBatch = 2 })
	var ids []string
	for _, title := range []string{"Ash Garden", "Brine Tower", "Copper Kite"} {
		ids = append(ids, c.post("/add", form("type", "book", "title", title, "then", "backlog")))
	}
	a, b, k := ids[0], ids[1], ids[2]
	order := func() string {
		return strings.Join(regexp.MustCompile(`(Ash Garden|Brine Tower|Copper Kite)</a>`).FindAllString(c.get("/backlog?n=4"), -1), ",")
	}

	first := c.get("/backlog?type=book")
	contains(t, "first batch", first, `id="backlog-rows"`, "Ash Garden", "Brine Tower",
		`href="/backlog?n=4&amp;type=book" data-grow="2"`, `<input type="hidden" name="n" value="2">`)
	lacks(t, "first batch", first, "Copper Kite")
	contains(t, "all types", c.get("/backlog"), `href="/backlog?n=4" data-grow="2"`)
	rest := c.get("/backlog?type=book&n=4&from=2")
	contains(t, "next batch", rest, `<span class="rank">3</span>`, "Copper Kite", `<input type="hidden" name="n" value="4">`)
	lacks(t, "next batch", rest, "Ash Garden", `data-hook="grow"`, " disabled")

	// The last row loaded, moved down, comes back loaded and in view.
	through := "/backlog?n=3&type=book#row-" + strings.TrimPrefix(b, "/entries/")
	contains(t, "last row loaded", first, `<input type="hidden" name="back" value="`+strings.ReplaceAll(through, "&", "&amp;")+`">`,
		`id="row-`+strings.TrimPrefix(b, "/entries/")+`"`)
	if loc := c.post(b+"/move", form("move", "down", "back", through, "n", "2")); loc != "/backlog?n=3&type=book#row-"+strings.TrimPrefix(b, "/entries/") {
		t.Errorf("moved below the rows shown: back to %s", loc)
	}
	c.post(b+"/move", form("move", "up", "back", "/backlog?type=book", "n", "2"))
	// Its forms come back to as many rows as were shown.
	if loc := c.post(k+"/move", form("move", "up", "back", "/backlog?type=book", "n", "4")); loc != "/backlog?n=4&type=book" {
		t.Errorf("moved: back to %s", loc)
	}
	if loc := c.post(k+"/move", form("move", "down", "back", "/backlog", "n", "2")); loc != "/backlog" {
		t.Errorf("moved in the first batch: back to %s", loc)
	}
	// A drop under the last row shown: below it, not at the very bottom.
	if loc := c.post(k+"/move", form("after", strings.TrimPrefix(a, "/entries/"))); loc != "/backlog" {
		t.Errorf("dropped: back to %s", loc)
	}
	if got := order(); got != "Ash Garden</a>,Copper Kite</a>,Brine Tower</a>" {
		t.Errorf("after the drop: %s", got)
	}
	c.post(a+"/move", form("after", strings.TrimPrefix(a, "/entries/")))
	if got := order(); got != "Ash Garden</a>,Copper Kite</a>,Brine Tower</a>" {
		t.Errorf("dropped after itself: %s", got)
	}
	if w := c.req(http.MethodPost, a+"/move", form("after", "nonsense")); w.Code != http.StatusNotFound {
		t.Errorf("drop below nonsense: %d", w.Code)
	}
	// Another user's entry is as missing as nonsense, under either.
	robin := c.as("robin@example.com")
	r := robin.post("/add", form("type", "book", "title", "Dune Lamp", "then", "backlog"))
	if w := robin.req(http.MethodPost, r+"/move", form("after", strings.TrimPrefix(a, "/entries/"))); w.Code != http.StatusNotFound {
		t.Errorf("drop below another user's entry: %d", w.Code)
	}
	if w := robin.req(http.MethodPost, a+"/move", form("after", strings.TrimPrefix(r, "/entries/"))); w.Code != http.StatusNotFound {
		t.Errorf("another user's drop: %d", w.Code)
	}
	if got := order(); got != "Ash Garden</a>,Copper Kite</a>,Brine Tower</a>" {
		t.Errorf("after another user's drops: %s", got)
	}
	if loc := c.post(b+"/backlog", form("on", "0", "back", "/backlog?type=book", "n", "4")); loc != "/backlog?n=4&type=book" {
		t.Errorf("removed: back to %s", loc)
	}
	if loc := c.post(a+"/backlog", form("on", "0")); loc != a {
		t.Errorf("removed from the entry: back to %s", loc)
	}
}
