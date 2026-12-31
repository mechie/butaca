package web

import (
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/kit/mcp"
)

// assistantRig is an assistant's write tools over the fake provider, and
// what they act on.
type assistantRig struct {
	a     *Assistant
	d     *sql.DB
	st    *store.Store
	u     store.User
	grant int64
	call  func(name, args string) (string, error)
	ok    func(name, args string, want ...string) string // must work, answering want
}

func newAssistantRig(t *testing.T) assistantRig {
	t.Helper()
	d := dbtest.Migrated(t)
	ctx := t.Context()
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := d.Exec(`INSERT INTO oauth_grants (user_id, name, token_tail, scope, resource, created_at, expires_at)
		VALUES (?, 'Laptop', 'Ab3x', 'library:read library:write', 'https://butaca-mcp.example.ts.net/mcp', '2026-10-24T11:00:00Z', '9999-12-31T23:59:59Z')`, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	grant, _ := res.LastInsertId()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := &jobs.Queue{DB: d}
	src := &fakeSource{}
	a := NewAssistant(Config{DB: d, IDs: testIDs(t, d), Now: testNow, Log: log, Sources: []provider.Source{src},
		Matcher: &match.Matcher{Store: st, Shared: &store.Shared{DB: d}, Queue: q, Sources: []provider.Source{src}, Log: log}})
	tools := map[string]mcp.Tool{}
	for _, tool := range a.Tools(Grant{ID: grant, UserID: u.ID}) {
		tools[tool.Name] = tool
	}
	call := func(name, args string) (string, error) {
		t.Helper()
		return tools[name].Call(ctx, json.RawMessage(args))
	}
	ok := func(name, args string, want ...string) string {
		t.Helper()
		out, err := call(name, args)
		if err != nil {
			t.Fatalf("%s %s: %v", name, args, err)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("%s %s lacks %q:\n%s", name, args, w, out)
			}
		}
		return out
	}
	return assistantRig{a, d, st, u, grant, call, ok}
}

// The write tools against the fake provider; the whole flow, consent to
// Undo, is tested in kit/remote.
func TestAssistantTools(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	ctx, a, d, st, u, grant, call, ok := t.Context(), rig.a, rig.d, rig.st, rig.u, rig.grant, rig.call, rig.ok

	ok("find_work", `{"query":"paper","type":"show"}`, "tmdb\t201\tPaper Moons\t2022-04-01")
	ok("add_work", `{"source":"tmdb","type":"show","id":"201"}`, "Added Paper Moons", "Put in the backlog")
	ok("add_work", `{"source":"tmdb","type":"show","id":"201"}`, "Already in the library")
	ok("find_work", `{"query":"paper","type":"show"}`, "in the library as entry")
	ok("add_work", `{"link":"https://www.themoviedb.org/movie/101","backlog":false}`, "Added Northbound")
	if _, err := call("add_work", `{"link":"https://example.com/nothing"}`); err == nil || !strings.Contains(err.Error(), "find_work") {
		t.Errorf("unknown link: %v", err)
	}

	items := `[{"title":"Northbound","type":"movie","year":2024},{"title":"Low Tide","type":"movie","year":2021,"creator":"Mara Lind"},{"title":"low tide","type":"movie"}]`
	ok("import_works", `{"items":`+items+`,"dry_run":true}`, "skipped Northbound", "would add Low Tide", "skipped low tide: listed twice")
	var n int
	d.QueryRow(`SELECT count(*) FROM works WHERE title = 'Low Tide'`).Scan(&n)
	if n != 0 {
		t.Error("a dry run added something")
	}
	ok("import_works", `{"items":`+items+`}`, "Added 1 title to match", "Low Tide", "Review matches")
	var hints string
	d.QueryRow(`SELECT m.hints FROM matches m JOIN works w ON w.id = m.work_id WHERE w.title = 'Low Tide' AND m.status = 'pending'`).Scan(&hints)
	if !strings.Contains(hints, `"creator":"Mara Lind"`) {
		t.Errorf("import's match hints: %q", hints)
	}
	d.QueryRow(`SELECT count(*) FROM jobs WHERE kind = ?`, match.Kind).Scan(&n)
	if n != 1 {
		t.Errorf("%d match jobs queued", n)
	}

	// Finished once today, then started again: finishing today finishes the new one.
	ok("finish_pass", `{"title":"Paper Moons","season":2}`, "Finished Paper Moons")
	ok("start_pass", `{"title":"Paper Moons","season":2,"date":"2026-10"}`, "Started Paper Moons")
	ok("finish_pass", `{"title":"Paper Moons","season":2}`, "Finished Paper Moons", "Status: In progress → Done")
	ok("finish_pass", `{"title":"Paper Moons","season":2}`, "Nothing changed")
	ok("start_pass", `{"title":"Paper Moons","season":1,"date":"2026-10"}`, "Started Paper Moons")
	if _, err := call("start_pass", `{"title":"Paper Moons","season":7}`); err == nil || !strings.Contains(err.Error(), "no season 7") {
		t.Errorf("unknown season: %v", err)
	}
	var pass int64
	d.QueryRow(`SELECT id FROM passes WHERE status = 'in_progress'`).Scan(&pass)
	pid := a.s.IDs.Encode(pass)
	ok("edit_pass", `{"pass_id":"`+pid+`","score":8,"notes":"lovely"}`, "Edited a pass of Paper Moons", "Score: 8")
	ok("edit_pass", `{"pass_id":"`+pid+`","score":8,"notes":"lovely"}`, "Nothing changed")
	ok("delete_pass", `{"pass_id":"`+pid+`"}`, "Deleted a pass of Paper Moons")
	if _, err := call("delete_pass", `{"pass_id":"`+pid+`"}`); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("deleting twice: %v", err)
	}
	// Starting it took Paper Moons off the backlog; Low Tide, never started, stays in the library.
	ok("take_off_backlog", `{"title":"Paper Moons"}`, "Nothing changed")
	if out := ok("take_off_backlog", `{"title":"Low Tide"}`, "Took Low Tide off the backlog"); strings.Contains(out, "Trash") {
		t.Errorf("taking a title never started off the backlog trashed it:\n%s", out)
	}
	ok("take_off_backlog", `{"title":"Low Tide"}`, "Nothing changed")
	ok("take_off_backlog", `{"title":"Northbound"}`, "Nothing changed")

	// Finishing a pass by id, twice: the second is a retry.
	ok("start_pass", `{"title":"Paper Moons","season":1,"date":"2026-11"}`, "Started Paper Moons")
	ok("start_pass", `{"title":"Paper Moons","season":1,"date":"2026-11"}`, "Nothing changed")
	d.QueryRow(`SELECT id FROM passes WHERE status = 'in_progress' AND deleted_at IS NULL`).Scan(&pass)
	byID := `{"title":"Paper Moons","season":1,"pass_id":"` + a.s.IDs.Encode(pass) + `","date":"2026-11-20"}`
	ok("finish_pass", byID, "Finished Paper Moons")
	ok("finish_pass", byID, "Nothing changed")
	ok("finish_pass", `{"title":"Paper Moons","pass_id":"`+a.s.IDs.Encode(pass)+`","date":"2026-11-20"}`, "Nothing changed")
	if _, err := call("finish_pass", `{"title":"Paper Moons","season":2,"pass_id":"`+a.s.IDs.Encode(pass)+`"}`); err == nil {
		t.Error("finished another season's pass")
	}

	// No season named: the pass in progress, whichever season; no whole-show pass.
	ok("start_pass", `{"title":"Paper Moons","season":2,"date":"2026-12-01"}`, "Started Paper Moons")
	ok("finish_pass", `{"title":"Paper Moons","date":"2026-12-05"}`, "Finished Paper Moons", "Status: In progress → Done")
	ok("finish_pass", `{"title":"Paper Moons","date":"2026-12-05"}`, "Nothing changed")
	var whole int
	d.QueryRow(`SELECT count(*) FROM passes WHERE season_work_id IS NULL AND deleted_at IS NULL
		AND entry_id = (SELECT entry_id FROM passes WHERE id = ?)`, pass).Scan(&whole)
	if whole != 0 {
		t.Errorf("%d whole-show passes", whole)
	}

	if _, err := call("import_works", `{"items":[{"title":"Low Tide","type":"movie","year":0}],"dry_run":true}`); err == nil {
		t.Error("imported with year 0")
	}

	// A title too short to search is still found when it's the same.
	if _, err := st.AddEntry(ctx, u.ID, store.NewEntry{Type: "movie", Title: "It", Backlog: true}); err != nil {
		t.Fatal(err)
	}
	ok("take_off_backlog", `{"title":"it"}`, "Took It off the backlog")

	// Nor is one of only punctuation, told apart from another.
	for _, title := range []string{"!", "?"} {
		if _, err := st.AddEntry(ctx, u.ID, store.NewEntry{Type: "movie", Title: title, Backlog: true}); err != nil {
			t.Fatal(err)
		}
	}
	ok("take_off_backlog", `{"title":"!"}`, "Took ! off the backlog")
	ok("take_off_backlog", `{"title":"?"}`, "Took ? off the backlog")

	// Sequels aren't duplicates.
	ok("import_works", `{"items":[{"title":"Low Tide: Part 1","type":"movie"},{"title":"Low Tide: Part 2","type":"movie"}],"dry_run":true}`,
		"would add Low Tide: Part 1", "would add Low Tide: Part 2")

	// A live event is only ever logged done.
	if _, err := st.AddEntry(ctx, u.ID, store.NewEntry{Type: "live_event", Title: "Harbour Lights", Backlog: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := call("start_pass", `{"title":"Harbour Lights"}`); err == nil || !strings.Contains(err.Error(), "finish_pass") {
		t.Errorf("starting a live event: %v", err)
	}
	ok("finish_pass", `{"title":"Harbour Lights","date":"2026-12-01"}`, "Finished Harbour Lights")
	var gig int64
	d.QueryRow(`SELECT p.id FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works w ON w.id = e.work_id
		WHERE w.title = 'Harbour Lights'`).Scan(&gig)
	if _, err := call("edit_pass", `{"pass_id":"`+a.s.IDs.Encode(gig)+`","status":"in_progress"}`); err == nil {
		t.Error("a live event's pass was put in progress")
	}
	ok("edit_pass", `{"pass_id":"`+a.s.IDs.Encode(gig)+`","status":"done","score":7}`, "Score: 7")

	// Every write the assistant made is listed, newest first.
	actions, _, err := st.Actions(ctx, u.ID, grant, store.Window{})
	if err != nil {
		t.Fatal(err)
	}
	var tools2 []string
	for _, a := range actions {
		tools2 = append(tools2, a.Tool)
	}
	if got := strings.Join(tools2, " "); got != "edit_pass finish_pass take_off_backlog take_off_backlog take_off_backlog finish_pass start_pass finish_pass start_pass take_off_backlog delete_pass edit_pass start_pass finish_pass start_pass finish_pass import_works add_work add_work" {
		t.Errorf("actions: %s", got)
	}
}

// An assistant names people as they're found when logging by hand, and
// makes none.
func TestAssistantPeople(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	ctx := t.Context()
	film, err := rig.st.AddEntry(ctx, rig.u.ID, store.NewEntry{Type: "movie", Title: "Paper Moons"})
	if err != nil {
		t.Fatal(err)
	}
	person, err := rig.st.AddPerson(ctx, rig.u.ID, "Àngel")
	if err != nil {
		t.Fatal(err)
	}
	if err := rig.st.UpdatePerson(ctx, rig.u.ID, person, "Àngel", "", []string{"Família"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"àngel", "FAMÍLIA"} {
		if out, err := rig.call("finish_pass", `{"title":"Paper Moons","date":"2025","with":["`+name+`","Kim"]}`); err == nil || !strings.Contains(err.Error(), "not people in the library: Kim. Known: Àngel.") {
			t.Errorf("with %s and a stranger: %q, %v", name, out, err)
		}
	}
	rig.ok("start_pass", `{"title":"Paper Moons","date":"2025","with":["àngel"]}`, "Started Paper Moons")
	passes, err := rig.st.Passes(ctx, rig.u.ID, film)
	if err != nil || len(passes) != 1 || len(passes[0].Companions) != 1 || passes[0].Companions[0].ID != person {
		t.Errorf("passes %+v, %v", passes, err)
	}
	if all, err := rig.st.People(ctx, rig.u.ID); err != nil || len(all) != 1 {
		t.Errorf("people %+v, %v", all, err)
	}
}

// An assistant can say the user won't score a pass, and take it back.
func TestAssistantNoScore(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	call, ok := rig.call, rig.ok
	film, err := rig.st.AddEntry(t.Context(), rig.u.ID, store.NewEntry{Type: "movie", Title: "Paper Moons"})
	if err != nil {
		t.Fatal(err)
	}
	ok("finish_pass", `{"title":"Paper Moons","date":"2025","no_score":true}`, "Finished Paper Moons", "No score")
	passes, err := rig.st.Passes(t.Context(), rig.u.ID, film)
	if err != nil || len(passes) != 1 {
		t.Fatalf("passes %+v, %v", passes, err)
	}
	pid := rig.a.s.IDs.Encode(passes[0].ID)
	ok("edit_pass", `{"pass_id":"`+pid+`","score":8}`, "Score: 8")
	ok("edit_pass", `{"pass_id":"`+pid+`","no_score":true}`, "Edited a pass of Paper Moons", "No score")
	ok("edit_pass", `{"pass_id":"`+pid+`","no_score":true}`, "Nothing changed")
	if _, err := call("edit_pass", `{"pass_id":"`+pid+`","no_score":true,"score":5}`); err == nil {
		t.Error("a pass scored and declined at once")
	}
	ok("edit_pass", `{"pass_id":"`+pid+`","score":0}`, "No longer marked as no score")
	ok("edit_pass", `{"pass_id":"`+pid+`","no_score":true}`, "No score")
	ok("edit_pass", `{"pass_id":"`+pid+`","no_score":false}`, "No longer marked as no score")
	ok("edit_pass", `{"pass_id":"`+pid+`","score":6}`, "Score: 6")
	ok("edit_pass", `{"pass_id":"`+pid+`","no_score":false}`, "Nothing changed")

	// Finishing a pass under way with a score.
	ok("start_pass", `{"title":"Paper Moons","date":"2026-10"}`, "Started Paper Moons")
	passes, _ = rig.st.Passes(t.Context(), rig.u.ID, film)
	pid = rig.a.s.IDs.Encode(passes[0].ID)
	ok("edit_pass", `{"pass_id":"`+pid+`","score":7}`, "Score: 7")
	ok("finish_pass", `{"pass_id":"`+pid+`","title":"Paper Moons","no_score":true}`, "No score")
	if passes, _ = rig.st.Passes(t.Context(), rig.u.ID, film); passes[0].Score != 0 || !passes[0].ScoreDeclined {
		t.Errorf("finished with no score: %+v", passes[0])
	}

	// Finishing without a word on the score keeps the one it has; a score
	// given replaces it.
	for i, c := range []struct {
		arg  string
		want int
	}{{"", 7}, {`,"score":9`, 9}} {
		month := []string{"2026-06", "2026-07"}[i]
		ok("start_pass", `{"title":"Paper Moons","date":"`+month+`"}`, "Started Paper Moons")
		passes, _ = rig.st.Passes(t.Context(), rig.u.ID, film)
		at := slices.IndexFunc(passes, func(p store.Pass) bool { return p.Status == "in_progress" })
		id := passes[at].ID
		ok("edit_pass", `{"pass_id":"`+rig.a.s.IDs.Encode(id)+`","score":7}`, "Score: 7")
		ok("finish_pass", `{"title":"Paper Moons","date":"`+month+`"`+c.arg+`}`, "Finished Paper Moons")
		if p, err := rig.st.Pass(t.Context(), rig.u.ID, id); err != nil || p.Score != c.want || p.ScoreDeclined {
			t.Errorf("finished with %q: %+v, %v; want score %d", c.arg, p, err, c.want)
		}
	}
}

// A game in the Steam library is started on Steam.
func TestAssistantStartsOnSteam(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	ctx := t.Context()
	if err := rig.st.SetSteamID(ctx, rig.u.ID, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	for _, g := range []struct{ title, app, want string }{{"Lantern Drift", "10", store.ServiceSteam}, {"Paper Harbor", "20", ""}} {
		id, err := rig.st.AddEntry(ctx, rig.u.ID, store.NewEntry{Type: "game", Title: g.title, ExternalIDs: map[string]any{"steam": g.app}})
		if err != nil {
			t.Fatal(err)
		}
		if err := rig.st.SaveSteamGames(ctx, rig.u.ID, []store.SteamOwned{{AppID: 10, Name: "Lantern Drift"}}, time.Now()); err != nil {
			t.Fatal(err)
		}
		rig.ok("start_pass", `{"title":"`+g.title+`"}`, "Started "+g.title)
		passes, err := rig.st.Passes(ctx, rig.u.ID, id)
		if err != nil || len(passes) != 1 || passes[0].Service != g.want {
			t.Errorf("%s: %+v, %v", g.title, passes, err)
		}
	}
}

// An action's page tells what changed in its entry, not what became of
// the Steam play that waited.
func TestAssistantActionDetails(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	ctx := t.Context()
	if err := rig.st.SetSteamID(ctx, rig.u.ID, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.AddEntry(ctx, rig.u.ID, store.NewEntry{Type: "game", Title: "Lantern Drift", ExternalIDs: map[string]any{"steam": "10"}}); err != nil {
		t.Fatal(err)
	}
	at := testNow().Add(-2 * time.Hour)
	for i, minutes := range []int64{600, 640} {
		at := at.Add(time.Duration(i) * time.Hour)
		if err := rig.st.SaveSteamGames(ctx, rig.u.ID, []store.SteamOwned{{AppID: 10, Name: "Lantern Drift", Minutes: minutes, LastPlayed: at}}, at); err != nil {
			t.Fatal(err)
		}
	}
	rig.ok("finish_pass", `{"title":"Lantern Drift"}`)
	rig.ok("add_work", `{"source":"tmdb","type":"show","id":"201"}`)
	var marks int
	if err := rig.d.QueryRow(`SELECT count(*) FROM change_log WHERE table_name = 'steam_playtime' AND op = 'update'`).Scan(&marks); err != nil || marks != 1 {
		t.Fatalf("%d changes to Steam play, %v", marks, err)
	}
	c := newApp(t, rig.d)
	page := c.get("/settings/connections/" + c.id(rig.grant))
	var got []string
	for _, m := range regexp.MustCompile(`(?s)<div class="history-details">(.*?)</div>`).FindAllStringSubmatch(page, -1) {
		got = append(got, m[1])
	}
	if want := []string{`<p class="meta">Put in the backlog</p>`, `<p class="meta">Finished: 24 Oct 2026</p>`}; !slices.Equal(got, want) {
		t.Errorf("details %q, want %q", got, want)
	}
}

func TestAssistantBudgets(t *testing.T) {
	t.Parallel()
	now := testNow()
	b := budgets{now: func() time.Time { return now }, m: map[string]*budget{}}
	l := limit{"writes", 3, 5}
	for range 3 {
		if err := b.take(1, l, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.take(1, l, 1); err == nil || !strings.Contains(err.Error(), "this minute") {
		t.Errorf("fourth in a minute: %v", err)
	}
	if err := b.take(2, l, 1); err != nil {
		t.Errorf("another grant's budget: %v", err)
	}
	now = now.Add(time.Minute)
	if err := b.take(1, l, 2); err != nil {
		t.Errorf("next minute: %v", err)
	}
	if err := b.take(1, l, 1); err == nil || !strings.Contains(err.Error(), "for today") {
		t.Errorf("past the day's: %v", err)
	}
	now = now.Add(24 * time.Hour)
	if err := b.take(1, l, 1); err != nil {
		t.Errorf("next day: %v", err)
	}
	// Spent together or not at all: titles refused with their write.
	titles := limit{"titles", 50, 200}
	for range 3 {
		if err := b.takeAll(3, spend{l, 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.takeAll(3, spend{l, 1}, spend{titles, 50}); err == nil {
		t.Error("a fourth write in a minute went through")
	}
	if err := b.take(3, titles, 50); err != nil {
		t.Errorf("titles spent by a refused write: %v", err)
	}
	// And the write refused with its titles.
	if err := b.take(4, titles, 50); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := b.takeAll(4, spend{l, 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.takeAll(4, spend{l, 1}, spend{titles, 1}); err == nil {
		t.Error("a 51st title in a minute went through")
	}
	if err := b.take(4, l, 1); err != nil {
		t.Errorf("a write spent by refused titles: %v", err)
	}
}

func TestPlanFinish(t *testing.T) {
	t.Parallel()
	const s1, s2 = 11, 12
	passes := []store.Pass{
		{ID: 1, SeasonID: s1, Status: "done", Finished: "2026-10"},
		{ID: 2, SeasonID: s2, Status: "in_progress"},
		{ID: 3, SeasonID: s2, Status: "abandoned"},
	}
	two := append(slices.Clone(passes), store.Pass{ID: 4, SeasonID: s1, Status: "paused"})
	for _, c := range []struct {
		name        string
		passes      []store.Pass
		season      int64
		named       bool
		passID      int64
		finished    fuzzy.Date
		pass        int64 // the pass finished; 0 adds one
		retry       bool
		several, ok bool
	}{
		{name: "the one in progress, no season named", passes: passes, finished: "2026-11", pass: 2, ok: true},
		{name: "the one in progress in the season named", passes: two, season: s1, named: true, finished: "2026-11", pass: 4, ok: true},
		{name: "several in progress, no season named", passes: two, finished: "2026-11", several: true, ok: true},
		{name: "none in progress in the season named: a new one", passes: passes, season: s1, named: true, finished: "2026-11", ok: true},
		{name: "the same call again", passes: passes, season: s1, named: true, finished: "2026-10", retry: true, ok: true},
		{name: "by id", passes: two, passID: 4, finished: "2026-11", pass: 4, ok: true},
		{name: "by id, finished already: a retry", passes: passes, passID: 1, finished: "2026-10", retry: true, ok: true},
		{name: "by id, not in progress", passes: passes, passID: 3, finished: "2026-11"},
		{name: "by id, another season's", passes: passes, passID: 2, season: s1, named: true, finished: "2026-11"},
		{name: "by id, unknown", passes: passes, passID: 9, finished: "2026-11"},
	} {
		plan, err := planFinish(c.passes, c.season, c.named, c.passID, c.finished)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		var got int64
		if plan.pass != nil {
			got = plan.pass.ID
		}
		if got != c.pass || plan.retry != c.retry || (len(plan.several) > 0) != c.several {
			t.Errorf("%s: %+v", c.name, plan)
		}
	}
}

func TestTitleKey(t *testing.T) {
	t.Parallel()
	if titleKey("!") == titleKey("?") {
		t.Error("titles folding to nothing compare equal")
	}
	if titleKey("Low Tide") != titleKey("low tide") || titleKey(" ! ") != titleKey("!") {
		t.Error("the same title compares unequal")
	}
}
