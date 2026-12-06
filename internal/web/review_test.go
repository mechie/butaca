package web

import (
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/keep"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// reviewSetup imports the example Keep lists for alex and runs the
// matching jobs against the fake TMDB.
func reviewSetup(t *testing.T) (alexC, robin *client, st *store.Store, alexID int64) {
	t.Helper()
	ctx := t.Context()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	st = &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open("../keep/testdata/export.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	notes, err := keep.ReadNotes(f)
	if err != nil {
		t.Fatal(err)
	}
	g, err := os.Open("../keep/testdata/export.extracted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	recs, err := keep.ReadExtracted(g)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportKeep(ctx, u.ID, keep.Assemble(keep.Parse(notes).Lines, recs), nil, false); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := &jobs.Queue{DB: d}
	m := &match.Matcher{Store: st, Queue: q, Sources: []provider.Source{&fakeSource{}}, Log: log}
	if _, err := m.QueueAll(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	runner := &jobs.Runner{Queue: q, Handlers: m.Handlers(), Log: log}
	for {
		ran, err := runner.RunOne(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !ran {
			break
		}
	}
	// Shows always wait for review; this one is picked at once.
	if _, err := m.Accept(ctx, u.ID, matchID(t, st, u.ID, "show:paper-moons"), "tmdb", "201", "user", 1); err != nil {
		t.Fatal(err)
	}
	h := New(Config{
		DB: d, IDs: testIDs(t, d), AllowedLogins: []string{alex, "robin@example.com"}, Version: "test", Log: log,
		Now:     func() time.Time { return time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC) },
		Sources: []provider.Source{&fakeSource{}}, Matcher: m,
	})
	a := &client{t: t, h: h, login: alex, ids: testIDs(t, d)}
	return a, a.as("robin@example.com"), st, u.ID
}

func matchID(t *testing.T, st *store.Store, userID int64, key string) int64 {
	t.Helper()
	for _, status := range store.MatchStatuses {
		ms, err := st.Matches(t.Context(), userID, status, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if m.Hints.Key == key {
				return m.ID
			}
		}
	}
	t.Fatalf("no match for %s", key)
	return 0
}

func TestReviewQueue(t *testing.T) {
	alexC, robin, st, alexID := reviewSetup(t)

	// Northbound matched on its own and Paper Moons by a pick; Iron
	// Garden found nothing; the books and the board game have no provider
	// here.
	contains(t, "home", alexC.get("/"), `href="/review"`, "4 imported titles need a look")
	lacks(t, "robin's home", robin.get("/"), "need a look")
	list := alexC.get("/review")
	contains(t, "review list", list, "<span>2 matched</span>", "<strong>4</strong><span>To review</span>",
		"Iron Garden", "The Long Orbit", "No candidates found.")
	// Everything was queued already: no button that would do nothing.
	lacks(t, "review list", list, ">Northbound<", `action="/review/match"`)
	contains(t, "settings", alexC.get("/settings"), `href="/review"`)

	ig := matchID(t, st, alexID, "show:iron-garden")
	igPath := "/review/" + alexC.id(ig)
	item := alexC.get(igPath)
	contains(t, "item", item, "Iron Garden", "First on your lists in 2024.", "If this one is anime", `name="q" value="Iron Garden"`,
		`action="`+igPath+`/keep"`)
	if w := robin.req(http.MethodGet, igPath, nil); w.Code != http.StatusNotFound {
		t.Errorf("robin saw alex's match: %d", w.Code)
	}
	if w := robin.req(http.MethodPost, igPath+"/keep", form()); w.Code != http.StatusNotFound {
		t.Errorf("robin kept alex's match: %d", w.Code)
	}
	if w := robin.req(http.MethodPost, igPath+"/pick", form("source", "tmdb", "work", "101")); w.Code != http.StatusNotFound {
		t.Errorf("robin picked for alex's match: %d", w.Code)
	}

	// Nothing found: said under the search, not as a problem with the item.
	nothing := alexC.get(igPath + "?q=zzqx")
	if form, msg := strings.Index(nothing, `name="q"`), strings.Index(nothing, "Nothing found."); msg < form {
		t.Errorf("no results: the note at %d, the search at %d", msg, form)
	}
	lacks(t, "no results", nothing, `role="alert"`)

	// Search again: Paper Moons is in the library already, so picking it
	// merges the two.
	found := alexC.get(igPath + "?q=paper")
	contains(t, "search again", found, "Paper Moons", "Already in your library", `action="`+igPath+`/pick"`,
		`<a href="https://www.themoviedb.org/tv/201" target="_blank" rel="noreferrer" aria-label="View on TMDB">TMDB</a>`)
	next := alexC.post(igPath+"/pick", form("source", "tmdb", "work", "201", "score", "0.4"))
	if !strings.HasPrefix(next, "/review/") || next == igPath {
		t.Errorf("after picking: %s", next)
	}
	m, err := st.Match(t.Context(), alexID, ig)
	if err != nil || m.Status != store.MatchAccepted || m.DecidedBy != "user" || m.Score != 0.4 {
		t.Errorf("picked: %+v, %v", m, err)
	}
	contains(t, "decided", alexC.get(igPath), "Matched.")
	lacks(t, "decided", alexC.get(igPath), `/pick"`)

	// Keep the books and the board game as entered, oldest first.
	left := []int64{matchID(t, st, alexID, "book:the-long-orbit"), matchID(t, st, alexID, "book:salt-and-static"),
		matchID(t, st, alexID, "board_game:harbor-lights")}
	slices.Sort(left)
	contains(t, "no provider", alexC.get("/review/"+alexC.id(left[0])), "No provider for this type is set up")
	for i, id := range left {
		want := "/review"
		if i+1 < len(left) {
			want += "/" + alexC.id(left[i+1])
		}
		if next := alexC.post("/review/"+alexC.id(id)+"/keep", form()); next != want {
			t.Errorf("after keeping %d: %s, want %s", id, next, want)
		}
	}
	contains(t, "done", alexC.get("/review"), "Nothing to review.", "<span>3 kept as entered</span>")
	lacks(t, "home", alexC.get("/"), "need a look")
	// Matching again finds nothing new.
	if loc := alexC.post("/review/match", form()); loc != "/review?queued=0" {
		t.Errorf("match all: %s", loc)
	}
	contains(t, "matched again", alexC.get("/review?queued=0"), "Every imported title is matched")
	// A decided match takes no more picks.
	if w := alexC.req(http.MethodPost, "/review/"+alexC.id(left[0])+"/pick", form("source", "tmdb", "work", "101")); w.Code != http.StatusNotFound {
		t.Errorf("picked for a decided match: %d", w.Code)
	}
}

func TestTypeChangeSearchesAgain(t *testing.T) {
	c, _, st, u := reviewSetup(t)
	ctx := t.Context()
	inReview, err := st.Matches(ctx, u, store.MatchReview, 100)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(inReview, func(m store.Match) bool { return m.Type == "book" })
	if i < 0 {
		t.Fatal("no book in review")
	}
	m := inReview[i]
	item := "/review/" + c.ids.Encode(m.ID)
	entry := "/entries/" + c.ids.Encode(m.EntryID)
	contains(t, "the way to the form", c.get(item), entry+"/edit")

	c.post(entry+"/edit", form("title", m.Title, "type", "comic"))
	got, err := st.Match(ctx, u, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.MatchPending || got.Type != "comic" {
		t.Errorf("after the change: %s, %s", got.Status, got.Type)
	}
	var waiting int
	if err := st.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE done_at IS NULL AND payload ->> '$.match_id' = ?`, m.ID).Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	if waiting != 1 {
		t.Errorf("%d jobs waiting for the match", waiting)
	}
}
