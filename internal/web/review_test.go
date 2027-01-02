package web

import (
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/store/storetest"
)

// reviewSetup imports the example history for alex and runs the
// matching jobs against the fake TMDB.
func reviewSetup(t *testing.T) (alexC, robin *client, st *store.Store, alexID int64) {
	t.Helper()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st = &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := storetest.AddExample(ctx, st, u.ID); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := &jobs.Queue{DB: d}
	m := &match.Matcher{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Sources: []provider.Source{&fakeSource{}}, Log: log}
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
	a := newApp(t, d, withSources(&fakeSource{}), func(c *Config) { c.Matcher = m })
	return a, a.as("robin@example.com"), st, u.ID
}

func matchID(t *testing.T, st *store.Store, userID int64, key string) int64 {
	t.Helper()
	for _, status := range store.MatchStatuses {
		ms, err := st.Matches(t.Context(), userID, status, store.Window{Limit: 100})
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
	t.Parallel()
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
	contains(t, "item", item, "Iron Garden", "on your lists since 2024", "If this one is anime", `name="q" value="Iron Garden"`,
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
	// asks before it merges the two.
	found := alexC.get(igPath + "?q=paper")
	contains(t, "search again", found, "Paper Moons", "Already in your library", `action="`+igPath+`/pick"`,
		`<a href="https://www.themoviedb.org/tv/201" target="_blank" rel="noreferrer" aria-label="View on TMDB">TMDB</a>`)
	merge := alexC.post(igPath+"/pick", form("source", "tmdb", "work", "201", "score", "0.4"))
	into, _, ok := strings.Cut(merge, "?from=")
	if !ok {
		t.Fatalf("after picking: %s", merge)
	}
	next := alexC.post(into, pageForm(alexC.get(merge)))
	if !strings.HasPrefix(next, "/review/") || next == igPath {
		t.Errorf("after merging: %s", next)
	}
	m, err := st.Match(t.Context(), alexID, ig)
	if err != nil || m.Status != store.MatchAccepted || m.DecidedBy != "user" {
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
	t.Parallel()
	c, _, st, u := reviewSetup(t)
	ctx := t.Context()
	inReview, err := st.Matches(ctx, u, store.MatchReview, store.Window{Limit: 100})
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

func TestReviewMatchQueuesNewImports(t *testing.T) {
	t.Parallel()
	alexC, robin, st, alexID := reviewSetup(t)
	if _, err := storetest.Add(t.Context(), st, alexID, storetest.ImportedWork{
		NewEntry: store.NewEntry{Type: "movie", Title: "Late Arrival"},
		Hints:    store.ImportHints{Key: "movie:late-arrival"},
	}); err != nil {
		t.Fatal(err)
	}
	if loc := robin.post("/review/match", form()); loc != "/review?queued=0" {
		t.Errorf("robin's match all: %s", loc)
	}
	if loc := alexC.post("/review/match", form()); loc != "/review?queued=1" {
		t.Errorf("match all: %s", loc)
	}
}

func TestReviewMatchNeedsMatcher(t *testing.T) {
	t.Parallel()
	c := newApp(t, dbtest.Migrated(t))
	if w := c.req(http.MethodPost, "/review/match", form()); w.Code != http.StatusNotFound {
		t.Errorf("without a matcher: %d", w.Code)
	}
}

// A candidate from a source this server can't use (its key was removed,
// or the demo site, which has none) says so rather than offering a pick
// that would fail.
func TestReviewSourceMissing(t *testing.T) {
	t.Parallel()
	_, _, st, alexID := reviewSetup(t)
	id := matchID(t, st, alexID, "show:iron-garden")
	if _, err := st.DB.ExecContext(t.Context(), `UPDATE matches SET candidates = ? WHERE id = ?`,
		`[{"source":"tmdb","id":"101","title":"Iron Garden","score":0.9}]`, id); err != nil {
		t.Fatal(err)
	}
	a := newApp(t, st.DB, func(c *Config) { c.Matcher = &match.Matcher{Store: st, Shared: &store.Shared{DB: st.DB}} })
	path := "/review/" + a.id(id)
	item := a.get(path)
	contains(t, "item", item, "Iron Garden", "TMDB isn&#39;t set up on this server.")
	lacks(t, "item", item, `action="`+path+`/pick"`, `class="row trailing" data-key="tmdb:101"`) // the note is no button, at the row's end
}

// The search a match offers leaves out an email address in its title,
// so one press doesn't send it to every provider.
func TestReviewQueryLeavesOutEmail(t *testing.T) {
	t.Parallel()
	alexC, _, st, alexID := reviewSetup(t)
	if _, err := storetest.Add(t.Context(), st, alexID, storetest.ImportedWork{
		NewEntry: store.NewEntry{Type: "movie", Title: "Harbor Tales (private feed for someone@example.com)"},
		Hints:    store.ImportHints{Key: "movie:harbor-tales"},
	}); err != nil {
		t.Fatal(err)
	}
	alexC.post("/review/match", form())
	item := alexC.get("/review/" + alexC.id(matchID(t, st, alexID, "movie:harbor-tales")))
	contains(t, "item", item, `name="q" value="Harbor Tales"`)
	lacks(t, "item", item, `value="Harbor Tales (private`)
}

// A podcast named for its feed's host offers no search: the host is part
// of the feed URL, which never goes to a provider.
func TestReviewQueryLeavesOutFeedHost(t *testing.T) {
	t.Parallel()
	alexC, _, st, alexID := reviewSetup(t)
	if _, err := storetest.Add(t.Context(), st, alexID, storetest.ImportedWork{
		// A movie, as the test's provider has none of the podcasts.
		NewEntry: store.NewEntry{Type: "movie", Title: "private.example.com"},
		Hints:    store.ImportHints{Key: "movie:private", FeedURL: "https://private.example.com/rss?auth=1"},
	}); err != nil {
		t.Fatal(err)
	}
	alexC.post("/review/match", form())
	item := alexC.get("/review/" + alexC.id(matchID(t, st, alexID, "movie:private")))
	contains(t, "item", item, `name="q" value=""`)
}
