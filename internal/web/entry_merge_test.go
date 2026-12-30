package web

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// mergeRig is an app with an empty library, to add titles twice to.
type mergeRig struct {
	*client
	t   *testing.T
	st  *store.Store
	u   int64
	dir string
	log *bytes.Buffer
}

func newMergeRig(t *testing.T) mergeRig {
	t.Helper()
	d := dbtest.Migrated(t)
	r := mergeRig{t: t, st: &store.Store{DB: d}, dir: t.TempDir(), log: &bytes.Buffer{}}
	r.client = newApp(t, d, withSources(&fakeSource{}), withCovers(r.dir), func(c *Config) { c.Log = slog.New(slog.NewTextHandler(r.log, nil)) })
	u, err := (&store.Shared{DB: d}).EnsureUser(t.Context(), alex, "")
	r.do(err)
	r.u = u.ID
	return r
}

func (r mergeRig) do(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// from adds a title from a provider, and hand by hand.
func (r mergeRig) from(source string, id int, typ, title string, seasons ...store.CatalogSeason) int64 {
	r.t.Helper()
	a, err := r.st.AddFromCatalog(r.t.Context(), r.u, store.CatalogWork{Type: typ, Title: title, Source: source,
		ExternalIDs: map[string]any{source: id}, Seasons: seasons}, false)
	r.do(err)
	return a.EntryID
}

func (r mergeRig) hand(typ, title string) int64 {
	r.t.Helper()
	id, err := r.st.AddEntry(r.t.Context(), r.u, store.NewEntry{Type: typ, Title: title})
	r.do(err)
	return id
}

func (r mergeRig) pass(entry int64, in store.PassInput) int64 {
	r.t.Helper()
	id, err := r.st.AddPass(r.t.Context(), r.u, entry, in)
	r.do(err)
	return id
}

func (r mergeRig) page(keep, from int64) string {
	return "/entries/" + r.id(keep) + "/merge?from=" + r.id(from)
}

// A film from TMDB and by hand: the page keeps TMDB's, says what moves,
// and asks about the watch on both; merging goes back to Library health,
// with what it did.
func TestEntryMerge(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	kept, hand := r.from("tmdb", 101, "movie", "Northbound"), r.hand("movie", "Northbound")
	r.pass(kept, store.PassInput{Status: "done", Finished: "2023-09-17", Score: 7})
	both := r.pass(hand, store.PassInput{Status: "done", Finished: "2023", Score: 8})
	r.pass(hand, store.PassInput{Status: "dropped", Started: "2020-05-04"})
	r.do(r.st.AddTag(t.Context(), r.u, hand, "ferries"))
	r.do(r.st.AddRecommendation(t.Context(), r.u, hand, "Sam", "", "", ""))
	upload := strings.Repeat("b", 26) + ".jpg"
	for _, f := range []string{upload, covers.Thumb(upload)} {
		r.do(os.WriteFile(filepath.Join(r.dir, f), []byte("\xff\xd8\xff"), 0o600))
	}
	_, err := r.st.DB.ExecContext(t.Context(), `UPDATE works SET cover_path = ? WHERE is_custom = 1`, upload)
	r.do(err)

	w := r.req(http.MethodGet, r.page(hand, kept), nil)
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || loc != r.page(kept, hand) {
		t.Fatalf("the other way round: %d %s", w.Code, loc)
	}
	page := r.get(r.page(kept, hand))
	contains(t, "merge page", page, "<h1>Merge into one</h1>", "TMDB · Watched once", "Entered by hand · Watched once",
		"<li>Gave up · Started 4 May 2020</li>", "<li>Recommended by Sam</li>", "<li>Tags: ferries</li>",
		"Watched 17 Sep 2023 in one, 2023 in the other", `name="pass" value="`+r.id(both)+`"`, `name="same" value="`+r.id(both)+`"`, " checked> Count it once",
		`name="score_`+r.id(both)+`" value="7" checked`, `name="score_`+r.id(both)+`" value="8"`,
		"The cover you added", "This can&#39;t be undone.", `href="/health?show=twice" data-leave>Cancel`)
	lacks(t, "merge page", page, "Keep this one instead", "Your notes", "Which score", "2023</li>", "It keeps")
	r.checkCatalan(r.page(kept, hand))

	// Refused, the page comes back with what was picked.
	post := "/entries/" + r.id(kept) + "/merge"
	w = r.req(http.MethodPost, post, form("from", r.id(hand), "pass", r.id(both), "same", r.id(both), "score_"+r.id(both), "8", "pass", r.id(kept)))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a pass that isn't on both: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), "Something on these two changed", `value="8" checked`, " checked> Count it once")
	w = r.req(http.MethodPost, post, form("from", r.id(hand), "pass", r.id(both), "pass", r.id(kept)))
	lacks(t, "refused, unticked", w.Body.String(), " checked> Count it once")
	contains(t, "refused, unticked", w.Body.String(), `value="7" checked`)

	w = r.req(http.MethodPost, post, form("from", r.id(hand), "pass", r.id(both), "same", r.id(both), "score_"+r.id(both), "5"))
	contains(t, "a score of neither", w.Body.String(), "Something on these two changed", `value="7" checked`)
	// One logged since the page was opened hasn't been asked about.
	contains(t, "asked about since", r.req(http.MethodPost, post, form("from", r.id(hand))).Body.String(), "Something on these two changed", " checked> Count it once")

	w = r.req(http.MethodPost, post, form("from", r.id(hand), "pass", r.id(both), "same", r.id(both), "score_"+r.id(both), "8"))
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || loc != "/health?show=twice" {
		t.Fatalf("merge: %d %s", w.Code, loc)
	}
	if v := toastValues(t, w); v.Get("m") != "toast.merged_twice" || v.Get("t") != "Northbound" || v.Get("s") != "1 pass moved over · 1 counted once" || v.Get("e") != "" {
		t.Errorf("toast %v", v)
	}
	contains(t, "merged", r.get("/entries/"+r.id(kept)), "Watched 17 Sep 2023", "ferries")
	for _, f := range []string{upload, covers.Thumb(upload)} {
		if _, err := os.Stat(filepath.Join(r.dir, f)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still there: %v", f, err)
		}
	}
	if strings.Contains(r.log.String(), "removing") {
		t.Errorf("logged: %s", r.log.String())
	}

	// Pressed twice: back to the page, with nothing to say.
	w = r.req(http.MethodPost, post, form("from", r.id(hand)))
	if w.Code != http.StatusSeeOther || leftToast(t, w) != "" {
		t.Errorf("pressed twice: %d, toast %q", w.Code, leftToast(t, w))
	}
	for name, path := range map[string]string{"merged already": r.page(kept, hand), "with itself": r.page(kept, kept), "no other": post, "a raw ID": "/entries/1/merge?from=2"} {
		if w := r.req(http.MethodGet, path, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := r.req(http.MethodPost, "/entries/"+r.id(r.hand("movie", "Northbound"))+"/merge", form("from", r.id(hand))); w.Code != http.StatusNotFound {
		t.Errorf("into another than it went into: %d", w.Code)
	}
	for name, from := range map[string]string{"with itself": r.id(kept), "with none": ""} {
		if w := r.req(http.MethodPost, post, form("from", from)); w.Code != http.StatusNotFound {
			t.Errorf("posted %s: %d", name, w.Code)
		}
	}
}

// Two from providers, or two by hand, merge either way round.
func TestEntryMergeSwap(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	a, b := r.from("openlibrary", 1, "book", "Ninety Lamps"), r.from("hardcover", 2, "book", "Ninety Lamps")
	r.do(r.st.SetBacklog(t.Context(), r.u, b, true))
	page := r.get(r.page(a, b))
	contains(t, "merge page", page, `href="`+r.page(b, a)+`"`, "Keep this one instead", "Hardcover · Backlog", "<li>Its place in your backlog</li>")
	lacks(t, "merge page", page, "Logged twice", "cover you added")
	contains(t, "the other way", r.get(r.page(b, a)), "Nothing: the one you keep already has it all.")
	// Dismissed, the pair has no Merge.
	contains(t, "health", r.get("/health?show=twice"), `href="`+r.page(a, b)+`"`)
	r.post("/health/dismiss", form("check", "twice", "a", r.id(a), "b", r.id(b)))
	lacks(t, "dismissed", r.get("/health?dismissed=1"), "/merge?")
	if v := toastValues(t, r.req(http.MethodPost, "/entries/"+r.id(b)+"/merge", form("from", r.id(a)))); v.Get("m") != "toast.merged_twice" || v.Get("s") != "" {
		t.Errorf("toast %v", v)
	}
	if strings.Contains(r.log.String(), "removing") {
		t.Errorf("logged: %s", r.log.String())
	}
	if e, err := r.st.Entry(t.Context(), r.u, b); err != nil || !e.InBacklog {
		t.Errorf("kept %+v, %v", e, err)
	}
}

// Board games: which score, when both have one, and the plays that move.
func TestEntryMergeBoardGames(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	a, b := r.hand("board_game", "Harbour"), r.hand("board_game", "Harbour")
	for id, score := range map[int64]int{a: 7, b: 9} {
		_, err := r.st.DB.ExecContext(t.Context(), `UPDATE library_entries SET score = ? WHERE id = ?`, score, id)
		r.do(err)
		_, err = r.st.AddPlay(t.Context(), r.u, id, store.PlayInput{Date: "2024-01-02", Outcome: "unfinished"})
		r.do(err)
	}
	contains(t, "merge page", r.get(r.page(a, b)), "Which score?", `name="score" value="7" checked`, `name="score" value="9"`, "<li>1 play</li>", "Entered by hand · 1 play")
	w := r.req(http.MethodPost, "/entries/"+r.id(a)+"/merge", form("from", r.id(b)))
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("with no score picked: %d", w.Code)
	}
	w = r.req(http.MethodPost, "/entries/"+r.id(a)+"/merge", form("from", r.id(b), "score", "9"))
	if v := toastValues(t, w); v.Get("s") != "1 play moved over" {
		t.Errorf("toast %v", v)
	}
	if e, err := r.st.Entry(t.Context(), r.u, a); err != nil || e.Score != 9 {
		t.Errorf("kept %+v, %v", e, err)
	}
}

// A season logged that the kept one lacks: the page says so, with no
// button to press, and a form sent anyway is refused.
func TestEntryMergeBlocked(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	season := func(n string) store.CatalogSeason {
		return store.CatalogSeason{Number: int(n[0] - '0'), Title: "Season " + n}
	}
	short, long := r.from("tmdb", 1, "show", "Lamps", season("1")), r.from("tmdb", 2, "show", "Lamps", season("1"), season("2"))
	e, err := r.st.Entry(t.Context(), r.u, long)
	r.do(err)
	for _, s := range e.Seasons {
		r.pass(long, store.PassInput{SeasonID: s.ID, Status: "done", Finished: "2024"})
	}
	page := r.get(r.page(short, long))
	contains(t, "blocked", page, "Season 2 has been logged here", "Keep this one instead", "2 seasons")
	lacks(t, "blocked", page, `data-hook="confirm"`, "What moves over")
	r.checkCatalan(r.page(short, long))
	if w := r.req(http.MethodPost, "/entries/"+r.id(short)+"/merge", form("from", r.id(long))); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("sent anyway: %d", w.Code)
	} else {
		contains(t, "sent anyway", w.Body.String(), "Something on these two changed", "Season 2 has been logged here")
	}
	contains(t, "the other way", r.get(r.page(long, short)), `data-hook="confirm"`)
}

// Unticked, a pass on both is two. Two presses at once merge once, and
// both lead back to Library health.
func TestEntryMergeTwice(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	kept, hand := r.from("tmdb", 101, "movie", "Northbound"), r.hand("movie", "Northbound")
	r.pass(kept, store.PassInput{Status: "done", Finished: "2023"})
	both := r.pass(hand, store.PassInput{Status: "done", Finished: "2023"})
	codes := make([]int, 4)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			codes[i] = r.req(http.MethodPost, "/entries/"+r.id(kept)+"/merge", form("from", r.id(hand), "pass", r.id(both))).Code
		})
	}
	wg.Wait()
	for _, c := range codes {
		if c != http.StatusSeeOther {
			t.Fatalf("answers %v", codes)
		}
	}
	if ps, err := r.st.Passes(t.Context(), r.u, kept); err != nil || len(ps) != 2 {
		t.Errorf("passes %+v, %v", ps, err)
	}
}

// What a pass on both says on each, and what's kept where they differ.
func TestSameSaid(t *testing.T) {
	t.Parallel()
	p := i18n.For("en")
	for name, tc := range map[string]struct {
		keep, from store.Pass
		said, kept string
	}{
		"the same day":               {store.Pass{Status: "done", Finished: "2023-09-17"}, store.Pass{Status: "done", Finished: "2023-09-17"}, "Played 17 Sep 2023, in both", ""},
		"a finer day":                {store.Pass{Status: "done", Finished: "2023"}, store.Pass{Status: "done", Finished: "2023-09-17"}, "Played 17 Sep 2023 in one, 2023 in the other", ""},
		"no dates":                   {store.Pass{Status: "done"}, store.Pass{Status: "done"}, "Done, in both", ""},
		"no date on one":             {store.Pass{Status: "dropped", Started: "2023"}, store.Pass{Status: "dropped"}, "Gave up · Started 2023 in one, no date in the other", ""},
		"a start on one":             {store.Pass{Status: "done", Started: "2023-02", Finished: "2023-05"}, store.Pass{Status: "done", Finished: "2023-05"}, "Played Feb 2023 – May 2023 in one, played May 2023 in the other", ""},
		"a start, an end":            {store.Pass{Status: "done", Started: "2023"}, store.Pass{Status: "done", Finished: "2023-05"}, "Played May 2023 in one, started 2023 in the other", ""},
		"paused on one":              {store.Pass{Status: "paused", Started: "2024"}, store.Pass{Status: "in_progress"}, "Paused · Started 2024 in one, in progress in the other", ""},
		"a season":                   {store.Pass{Status: "done", SeasonID: 1, SeasonTitle: "Season 2"}, store.Pass{Status: "done", SeasonID: 2, SeasonTitle: "Season 2"}, "Season 2 · Done, in both", ""},
		"other hours":                {store.Pass{Status: "done", Hours: 5, Service: "gog"}, store.Pass{Status: "done", Hours: 60.5, Service: "steam", Platform: "Deck"}, "Done, in both", "It keeps 5h · GOG, not 61h · Steam · Deck."},
		"a console it lacks":         {store.Pass{Status: "done", Service: "steam"}, store.Pass{Status: "done", Service: "steam", Platform: "Deck"}, "Done, in both", ""},
		"a store that says more":     {store.Pass{Status: "done", Service: "steam", Platform: "Deck"}, store.Pass{Status: "done", Service: "steam"}, "Done, in both", ""},
		"a console it has":           {store.Pass{Status: "done", Service: "steam", Platform: "Deck"}, store.Pass{Status: "done", Platform: "Deck"}, "Done, in both", ""},
		"a store of another console": {store.Pass{Status: "done", Platform: "Deck"}, store.Pass{Status: "done", Service: "gog", Platform: "PC"}, "Done, in both", "It keeps Deck, not GOG · PC."},
		"hours on one":               {store.Pass{Status: "done", Hours: 5}, store.Pass{Status: "done", Format: "digital"}, "Done, in both", ""},
		"all it can say": {store.Pass{Status: "done", Platform: "A", Format: "cinema", Completion: "beaten", Progress: "B", Venue: "C", City: "D", Performers: "E"},
			store.Pass{Status: "done", Platform: "a", Format: "disc", Completion: "100%", Progress: "b", Venue: "c", City: "d", Performers: "e"}, "Done, in both",
			"It keeps A · Cinema · Beaten · B · C · D · E, not a · Disc · 100% · b · c · d · e."},
	} {
		x := store.SamePass{Keep: tc.keep, From: tc.from}
		if got := sameSaid(p, "game", x); got != tc.said {
			t.Errorf("%s: said %q, want %q", name, got, tc.said)
		}
		if got := keptSaid(p, x); got != tc.kept {
			t.Errorf("%s: kept %q, want %q", name, got, tc.kept)
		}
	}
}

// Each line says what moves, the passes a few at most.
func TestMergeLines(t *testing.T) {
	t.Parallel()
	p := i18n.For("en")
	m := store.EntriesMerge{From: store.Entry{Work: store.Work{Type: "game"}}, Counted: []int{2018}, Ranked: []int{2019, 2020},
		Collections: []string{"A", "B"}, Owned: []string{"steam", "gog"}, Cover: true, Notes: "x", Score: 8, Tags: []string{"c"}}
	m.Keep.Notes = "y"
	for i := range shownPasses + 2 {
		m.FromPasses = append(m.FromPasses, store.Pass{ID: int64(i + 1), Status: "done"})
	}
	m.FromPasses[0].Finished, m.FromPasses[1].SeasonID, m.FromPasses[1].SeasonTitle = "2024", 3, "Season 4"
	got := strings.Join(mergeLines(p, m), "\n")
	want := "Played 2024\nSeason 4 · Done\nDone\nDone\nDone\nand 2 more\nYour score: 8\nAlso counted in 2018\nTags: c\nCollections: A, B\nOwned on Steam and GOG\n" +
		"Its place in your ranking of 2019 and 2020\nIts cover\nYour notes, after the ones already there:"
	if got != want {
		t.Errorf("lines\n%s\nwant\n%s", got, want)
	}
	m = store.EntriesMerge{From: m.From, FromPasses: m.FromPasses[:shownPasses], Notes: "x"}
	if got := mergeLines(p, m); len(got) != shownPasses+1 || got[shownPasses] != "Your notes:" {
		t.Errorf("lines %q", got)
	}
}

// Two games entered by hand that a store has as two stay two.
func TestEntryMergeTwoGames(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	a, b := r.hand("game", "Harbour"), r.hand("game", "Harbour")
	_, err := r.st.DB.ExecContext(t.Context(), `UPDATE works SET external_ids = json_object('steam', id) WHERE type = 'game'`)
	r.do(err)
	contains(t, "two games", r.get(r.page(a, b)), "Each is its own game on Steam", "Not a problem")
	r.checkCatalan(r.page(a, b))
}
