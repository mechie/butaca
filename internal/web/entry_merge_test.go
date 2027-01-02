package web

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/refresh"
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

// sent is what the page's form sends, as the page is now, with the fields given.
func (r mergeRig) sent(keep, from int64, fields ...string) url.Values {
	r.t.Helper()
	m := regexp.MustCompile(`name="plan" value="(\w+)"`).FindStringSubmatch(r.get(r.page(keep, from)))
	if m == nil {
		r.t.Fatal("no plan on the page")
	}
	return form(append([]string{"from", r.id(from), "plan", m[1]}, fields...)...)
}

// A film from TMDB and by hand: the page keeps TMDB's, says what moves,
// and asks about the watch on both; merging goes back to Library health,
// with what it did.
func TestEntryMerge(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	kept, hand := r.from("tmdb", 101, "movie", "Northbound"), r.hand("movie", "Northbound")
	ours := r.pass(kept, store.PassInput{Status: "done", Finished: "2023-09-17", Score: 7})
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
	contains(t, "merge page", page, "<h1>Merge into one</h1>", `TMDB · <span class="nowrap">Watched once</span>`, `Entered by hand · <span class="nowrap">Watched once</span>`,
		"<li>Gave up · Started 4 May 2020</li>", "<li>Recommended by Sam</li>", "<li>Tags: ferries</li>",
		"Watched 17 Sep 2023 in one, 2023 in the other", `name="pass" value="`+r.id(both)+`"`, `name="same" value="`+r.id(both)+`"`, " checked> Count it once",
		`name="score_`+r.id(both)+`" value="7" checked`, `name="score_`+r.id(both)+`" value="8"`,
		"The cover you added", "This can&#39;t be undone.", `href="/health?show=twice" data-leave>Cancel`)
	lacks(t, "merge page", page, "Keep this one instead", "Your notes", "Which score", "2023</li>", "It keeps")
	r.checkCatalan(r.page(kept, hand))

	// Refused, the page comes back with what was picked.
	post := "/entries/" + r.id(kept) + "/merge"
	w = r.req(http.MethodPost, post, r.sent(kept, hand, "pass", r.id(both), "with_"+r.id(both), r.id(ours), "same", r.id(both), "score_"+r.id(both), "8", "pass", r.id(kept), "with_"+r.id(kept), r.id(ours)))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a pass that isn't on both: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), "This has changed. Check it again.", `value="8" checked`, " checked> Count it once")
	w = r.req(http.MethodPost, post, r.sent(kept, hand, "pass", r.id(both), "with_"+r.id(both), r.id(ours), "pass", r.id(kept), "with_"+r.id(kept), r.id(ours)))
	lacks(t, "refused, unticked", w.Body.String(), " checked> Count it once")
	contains(t, "refused, unticked", w.Body.String(), `value="7" checked`)

	w = r.req(http.MethodPost, post, r.sent(kept, hand, "pass", r.id(both), "with_"+r.id(both), r.id(ours), "same", r.id(both), "score_"+r.id(both), "5"))
	contains(t, "a score of neither", w.Body.String(), "This has changed. Check it again.", `value="7" checked`)
	if w := r.req(http.MethodPost, post, r.sent(kept, hand, "pass", r.id(both), "same", r.id(both), "score_"+r.id(both), "8")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("with which of the kept one's unsaid: %d", w.Code)
	}
	// One logged since the page was opened hasn't been asked about.
	contains(t, "asked about since", r.req(http.MethodPost, post, r.sent(kept, hand)).Body.String(), "This has changed. Check it again.", " checked> Count it once")

	w = r.req(http.MethodPost, post, r.sent(kept, hand, "pass", r.id(both), "with_"+r.id(both), r.id(ours), "same", r.id(both), "score_"+r.id(both), "8"))
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || loc != "/health?show=twice" {
		t.Fatalf("merge: %d %s", w.Code, loc)
	}
	if v := toastValues(t, w); v.Get("m") != "toast.merged_twice" || v.Get("t") != "Northbound" || v.Get("s") != "1 pass moved over · 1 pass counted once" || v.Get("e") != "" {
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
	for name, path := range map[string]string{"with itself": r.page(kept, kept), "no other": post, "gone into another": r.page(hand, r.hand("movie", "Southbound")), "a raw ID": "/entries/1/merge?from=2"} {
		if w := r.req(http.MethodGet, path, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	for name, path := range map[string]string{"merged already": r.page(kept, hand), "the other way round": r.page(hand, kept)} {
		if w := r.req(http.MethodGet, path, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/entries/"+r.id(kept) {
			t.Errorf("%s: %d %s", name, w.Code, w.Header().Get("Location"))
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
	contains(t, "merge page", page, `href="`+r.page(b, a)+`"`, "Keep this one instead", `Hardcover · <span class="nowrap">Backlog</span>`, "<li>Its place in your backlog</li>")
	lacks(t, "merge page", page, "Logged twice", "cover you added")
	contains(t, "the other way", r.get(r.page(b, a)), "<li>Nothing</li>")
	// Dismissed, the pair has no Merge.
	contains(t, "health", r.get("/health?show=twice"), `href="`+r.page(a, b)+`"`)
	r.post("/health/dismiss", form("check", "twice", "a", r.id(a), "b", r.id(b)))
	lacks(t, "dismissed", r.get("/health?dismissed=1"), "/merge?")
	if v := toastValues(t, r.req(http.MethodPost, "/entries/"+r.id(b)+"/merge", r.sent(b, a))); v.Get("m") != "toast.merged_twice" || v.Get("s") != "" {
		t.Errorf("toast %v", v)
	}
	if strings.Contains(r.log.String(), "removing") {
		t.Errorf("logged: %s", r.log.String())
	}
	if e, err := r.st.Entry(t.Context(), r.u, b); err != nil || !e.InBacklog {
		t.Errorf("kept %+v, %v", e, err)
	}
}

// What the kept title, entered by hand, takes of the other's details is
// among what moves over; what it has of its own stays.
func TestEntryMergeDetails(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	bare, err := r.st.AddEntry(t.Context(), r.u, store.NewEntry{Type: "game", Title: "Harbour"})
	r.do(err)
	full, err := r.st.AddEntry(t.Context(), r.u, store.NewEntry{Type: "game", Title: "Harbour", OriginalTitle: "El port", ReleaseDate: "2001-02", Genres: []string{"role_playing", "mystery"}})
	r.do(err)
	_, err = r.st.DB.ExecContext(t.Context(), `UPDATE works SET external_ids = json_object('steam', 620) WHERE original_title IS NOT NULL`)
	r.do(err)
	page := r.get(r.page(bare, full))
	contains(t, "onto the bare one", page, "<li>Released: Feb 2001</li>", "<li>Original title: El port</li>", "<li>Genres: Mystery, Role-playing</li>", "<li>Its link to Steam</li>")
	lacks(t, "onto the bare one", page, "<li>Nothing</li>")
	r.checkCatalan(r.page(bare, full))
	page = r.get(r.page(full, bare))
	contains(t, "onto the full one", page, "<li>Nothing</li>")
	lacks(t, "onto the full one", page, "Released", "Genres", "link to Steam")
	r.post("/entries/"+r.id(bare)+"/merge", r.sent(bare, full))
	e, err := r.st.Entry(t.Context(), r.u, bare)
	if w := e.Work; err != nil || w.ReleaseDate != "2001-02" || w.OriginalTitle != "El port" || len(w.Genres) != 2 || w.ExternalIDs["steam"] == nil {
		t.Errorf("kept %+v, %v", e.Work, err)
	}
}

// Seasons entered by hand that the kept show lacks come along, unless it's
// AniList's; the page counts the ones with nothing logged.
func TestEntryMergeNewSeasons(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	add := func(title string, seasons int) int64 {
		t.Helper()
		id, err := r.st.AddEntry(t.Context(), r.u, store.NewEntry{Type: "show", Title: title, Seasons: seasons})
		r.do(err)
		return id
	}
	short, long := add("Lamps", 1), add("Lamps", 4)
	e, err := r.st.Entry(t.Context(), r.u, long)
	r.do(err)
	r.pass(long, store.PassInput{SeasonID: e.Seasons[1].ID, Status: "done"})
	contains(t, "onto the short one", r.get(r.page(short, long)), "<li>S2 · Done</li>", "<li>2 seasons</li>")
	lacks(t, "onto the long one", r.get(r.page(long, short)), "<li>1 season</li>", "<li>S")
	r.post("/entries/"+r.id(short)+"/merge", r.sent(short, long))
	if e, err := r.st.Entry(t.Context(), r.u, short); err != nil || len(e.Seasons) != 4 {
		t.Errorf("seasons %+v, %v", e.Seasons, err)
	}
	contains(t, "onto AniList's", r.get(r.page(r.from("anilist", 7, "show", "Lights", store.CatalogSeason{Number: 1, Title: "Lights"}), add("Lights", 3))), "<li>Nothing</li>")
}

// A watch logged on the kept title while the page is open isn't merged with
// in place of the one the page showed.
func TestEntryMergeAnotherSince(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	kept, hand := r.from("tmdb", 101, "movie", "Northbound"), r.hand("movie", "Northbound")
	shown := r.pass(kept, store.PassInput{Status: "done", Finished: "2023"})
	both := r.pass(hand, store.PassInput{Status: "done", Finished: "2023-09-17"})
	post, body := "/entries/"+r.id(kept)+"/merge", r.sent(kept, hand, "pass", r.id(both), "with_"+r.id(both), r.id(shown), "same", r.id(both))
	since := r.pass(kept, store.PassInput{Status: "done", Finished: "2023-09-17"})
	w := r.req(http.MethodPost, post, body)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("merged with another watch: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), "This has changed. Check it again.", `name="with_`+r.id(both)+`" value="`+r.id(since)+`"`)
}

// Nor is a cover the page said moves over deleted, as the kept one got its
// own meanwhile: the page says so first.
func TestEntryMergeCoverSince(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	a, b := r.hand("book", "Northbound"), r.hand("book", "Northbound")
	cover := func(entry int64, name string) string {
		t.Helper()
		name = strings.Repeat(name, 26) + ".jpg"
		for _, f := range []string{name, covers.Thumb(name)} {
			r.do(os.WriteFile(filepath.Join(r.dir, f), []byte("\xff\xd8\xff"), 0o600))
		}
		_, err := r.st.DB.ExecContext(t.Context(), `UPDATE works SET cover_path = ? WHERE id = (SELECT work_id FROM library_entries WHERE id = ?)`, name, entry)
		r.do(err)
		return filepath.Join(r.dir, name)
	}
	theirs := cover(b, "b")
	contains(t, "merge page", r.get(r.page(a, b)), "<li>Its cover</li>")
	post, body := "/entries/"+r.id(a)+"/merge", r.sent(a, b)
	cover(a, "a")
	w := r.req(http.MethodPost, post, body)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("merged: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), "This has changed. Check it again.", "The cover you added to the other one is deleted.", `name="plan" value="`+r.sent(a, b).Get("plan")+`"`)
	if _, err := os.Stat(theirs); err != nil {
		t.Error(err)
	}
	if w := r.req(http.MethodPost, post, r.sent(a, b)); w.Code != http.StatusSeeOther {
		t.Errorf("sent again: %d", w.Code)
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
	contains(t, "merge page", r.get(r.page(a, b)), "Which score?", `name="score" value="7" checked`, `name="score" value="9"`, "<li>1 play</li>", `Entered by hand · <span class="nowrap">1 play</span>`)
	w := r.req(http.MethodPost, "/entries/"+r.id(a)+"/merge", r.sent(a, b))
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("with no score picked: %d", w.Code)
	}
	w = r.req(http.MethodPost, "/entries/"+r.id(a)+"/merge", r.sent(a, b, "score", "9"))
	if v := toastValues(t, w); v.Get("s") != "1 play moved over" {
		t.Errorf("toast %v", v)
	}
	if e, err := r.st.Entry(t.Context(), r.u, a); err != nil || e.Score != 9 {
		t.Errorf("kept %+v, %v", e, err)
	}
}

// An anime logged by hand too: the page asks which season is which, each
// with its likeliest picked, and shows what follows from the picks. A
// refused form keeps them, and merging moves each season's watches.
func TestEntryMergeSeasons(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	kept := r.from("anilist", 7, "show", "Lamps", store.CatalogSeason{Number: 1, Title: "Lamps", ReleaseDate: "2019", ExternalIDs: map[string]any{"anilist": 7}},
		store.CatalogSeason{Number: 2, Title: "Lamps: The Long Night", ReleaseDate: "2021", ExternalIDs: map[string]any{"anilist": 8}})
	hand, err := r.st.AddEntry(t.Context(), r.u, store.NewEntry{Type: "show", Title: "Lamps", Seasons: 3})
	r.do(err)
	seasons := func(entry int64) (ids []int64) {
		t.Helper()
		e, err := r.st.Entry(t.Context(), r.u, entry)
		r.do(err)
		for _, w := range e.Seasons {
			ids = append(ids, w.ID)
		}
		return ids
	}
	ours, theirs := seasons(kept), seasons(hand)
	mine := r.pass(kept, store.PassInput{SeasonID: ours[1], Status: "done", Finished: "2022", Score: 7})
	first := r.pass(hand, store.PassInput{SeasonID: theirs[0], Status: "done", Finished: "2020-03-04"})
	r.pass(hand, store.PassInput{SeasonID: theirs[0], Status: "dropped", Finished: "2018"})
	both := r.pass(hand, store.PassInput{SeasonID: theirs[1], Status: "done", Finished: "2022", Score: 9})
	third := r.pass(hand, store.PassInput{SeasonID: theirs[2], Status: "done", Finished: "2022"})
	r.pass(hand, store.PassInput{Status: "dropped", Finished: "2017"})
	field := func(i int) string { return "season_" + r.id(theirs[i]) }

	page := r.get(r.page(kept, hand))
	contains(t, "merge page", page, "Which season is which?", `<select name="`+field(0)+`" data-live="merge-rest merge-undo"`, `<select name="`+field(2)+`"`,
		`<option value="`+r.id(ours[0])+`" selected>S1 (2019)</option>`, `<option value="`+r.id(ours[1])+`" selected>S2 · The Long Night (2021)</option>`, `<option value="0" selected>New season</option>`,
		`<span class="title">S1</span> <span class="meta">Watched 4 Mar 2020; Gave up · Watched 2018</span>`,
		"<li>Gave up · Watched 2017</li>", "S2 · The Long Night · Watched 2022", `name="score_`+r.id(both)+`" value="9"`)
	lacks(t, "merge page", page, "<li>Watched", "<li>Season", `name="pass" value="`+r.id(third)+`"`)
	r.checkCatalan(r.page(kept, hand))

	// Other seasons picked: what's logged twice follows.
	picks := []string{"from", r.id(hand), "plan", r.sent(kept, hand).Get("plan"), field(0), r.id(ours[0]), field(1), "0", field(2), r.id(ours[1]), "kept_season", r.id(ours[0]), "kept_season", r.id(ours[1])}
	page = r.get("/entries/" + r.id(kept) + "/merge?" + form(picks...).Encode())
	contains(t, "picked", page, `name="pass" value="`+r.id(third)+`"`)
	lacks(t, "picked", page, `name="pass" value="`+r.id(both)+`"`)

	post := "/entries/" + r.id(kept) + "/merge"
	w := r.req(http.MethodPost, post, form(picks...)) // nothing said of the third
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("with a pass unsaid: %d", w.Code)
	}
	body := w.Body.String()
	contains(t, "refused", body, "This has changed. Check it again.", `name="pass" value="`+r.id(third)+`"`)
	if n := strings.Count(body, `<option value="0" selected>`); n != 1 {
		t.Errorf("refused, %d seasons are new", n)
	}
	for name, bad := range map[string]string{"another title's season": r.id(theirs[0]), "nothing": "", "a raw ID": "1"} {
		in := form(picks...)
		in.Set(field(1), bad)
		in.Set("pass", r.id(third))
		in.Set("with_"+r.id(third), r.id(mine))
		if w := r.req(http.MethodPost, post, in); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("onto %s: %d", name, w.Code)
		}
	}
	if v := toastValues(t, r.req(http.MethodPost, post, form(append(picks, "pass", r.id(third), "with_"+r.id(third), r.id(mine), "same", r.id(third))...))); v.Get("s") != "4 passes moved over · 1 pass counted once" {
		t.Errorf("toast %v", v)
	}
	if n := len(seasons(kept)); n != 3 {
		t.Errorf("%d seasons", n)
	}
	for id, want := range map[int64]int{first: 1, both: 3} {
		if p, err := r.st.Pass(t.Context(), r.u, id); err != nil || p.EntryID != kept || p.SeasonIndex != want {
			t.Errorf("pass %+v, %v; want season %d", p, err, want)
		}
	}
}

// A season logged since the page was opened comes with its likeliest one
// picked too, by name, when the form is refused.
func TestEntryMergeSeasonSince(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	season := func(n int, title string) store.CatalogSeason { return store.CatalogSeason{Number: n, Title: title} }
	kept := r.from("anilist", 7, "show", "Lamps", season(1, "Lamps"), season(2, "Lamps: Harbour"), season(3, "Lamps: The Long Night"))
	other := r.from("tmdb", 1, "show", "Lamps", season(1, "Season 1"), season(2, "The Long Night"))
	k, err := r.st.Entry(t.Context(), r.u, kept)
	r.do(err)
	o, err := r.st.Entry(t.Context(), r.u, other)
	r.do(err)
	r.pass(other, store.PassInput{SeasonID: o.Seasons[1].ID, Status: "done"})
	w := r.req(http.MethodPost, "/entries/"+r.id(kept)+"/merge", r.sent(kept, other))
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("with a season unsaid: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), `<option value="`+r.id(k.Seasons[2].ID)+`" selected>`)
	// Nor does a pick that isn't one of the kept show's lead to its number.
	w = r.req(http.MethodPost, "/entries/"+r.id(kept)+"/merge", r.sent(kept, other, "season_"+r.id(o.Seasons[1].ID), r.id(o.Seasons[0].ID)))
	contains(t, "refused, with another's season", w.Body.String(), `<option value="`+r.id(k.Seasons[2].ID)+`" selected>`)
}

// Where there's nothing to ask, seasons go by number, whatever they're
// called; asked about, the name says more.
func TestEntryMergeSeasonNames(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	season := func(n int, title string) store.CatalogSeason { return store.CatalogSeason{Number: n, Title: title} }
	long, short := r.from("tmdb", 1, "show", "Lamps", season(1, "Dawn"), season(2, "Dusk")), r.from("tmdb", 2, "show", "Lamps", season(1, "Dusk"))
	l, err := r.st.Entry(t.Context(), r.u, long)
	r.do(err)
	s, err := r.st.Entry(t.Context(), r.u, short)
	r.do(err)
	r.pass(long, store.PassInput{SeasonID: l.Seasons[1].ID, Status: "done", Finished: "2022"})
	r.pass(short, store.PassInput{SeasonID: s.Seasons[0].ID, Status: "done", Finished: "2022"})
	lacks(t, "by number", r.get(r.page(long, short)), "Logged twice?", "Which season is which?")
	contains(t, "by name", r.get(r.page(short, long)), "Which season is which?", `<option value="`+r.id(s.Seasons[0].ID)+`" selected>S1 · Dusk</option>`, "Logged twice?")
}

// Between two providers it asks only when the kept one lacks a season.
func TestEntryMergeSeasonLacking(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	season := func(n int) store.CatalogSeason {
		return store.CatalogSeason{Number: n, Title: "Season " + strconv.Itoa(n)}
	}
	short, long := r.from("tmdb", 1, "show", "Lamps", season(1)), r.from("tmdb", 2, "show", "Lamps", season(1), season(2))
	for id, n := range map[int64]int{short: 1, long: 2} {
		e, err := r.st.Entry(t.Context(), r.u, id)
		r.do(err)
		for _, s := range e.Seasons[:n] {
			r.pass(id, store.PassInput{SeasonID: s.ID, Status: "done", Finished: fuzzy.Date(strconv.Itoa(2020 + n))})
		}
	}
	contains(t, "the short one kept", r.get(r.page(short, long)), "Which season is which?", `<span class="title">S2</span>`, "Keep this one instead", "2 seasons")
	page := r.get(r.page(long, short))
	contains(t, "the long one kept", page, "What moves over", "<li>S1 · Watched 2021</li>")
	lacks(t, "the long one kept", page, "Which season is which?")
}

// While AniList is still being asked for the seasons there's nothing to pick
// from: the page says so, looks again by itself and doesn't merge.
func TestEntryMergeWalking(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	r := mergeRig{t: t, st: &store.Store{DB: d}}
	r.client = newApp(t, d, func(c *Config) {
		c.Refresh = &refresh.Refresher{Shared: &store.Shared{DB: d}, Queue: &jobs.Queue{DB: d}, Log: slog.New(slog.DiscardHandler)}
	})
	u, err := (&store.Shared{DB: d}).EnsureUser(t.Context(), alex, "")
	r.do(err)
	r.u = u.ID
	kept := r.from("anilist", 7, "show", "Lamps", store.CatalogSeason{Number: 1, Title: "Lamps", ExternalIDs: map[string]any{"anilist": 7}})
	hand, err := r.st.AddEntry(t.Context(), r.u, store.NewEntry{Type: "show", Title: "Lamps", Seasons: 1})
	r.do(err)
	e, err := r.st.Entry(t.Context(), r.u, hand)
	r.do(err)
	r.pass(hand, store.PassInput{SeasonID: e.Seasons[0].ID, Status: "done"})
	lacks(t, "walked", r.get(r.page(kept, hand)), "data-poll")
	k, err := r.st.Entry(t.Context(), r.u, kept)
	r.do(err)
	r.do((&refresh.Refresher{Queue: &jobs.Queue{DB: d}}).Rewalk(t.Context(), k.Work.ID))
	page := r.get(r.page(kept, hand))
	contains(t, "walking", page, `data-poll="merge-body"`, "Finding the other seasons on AniList")
	lacks(t, "walking", page, "Which season is which?", `data-hook="confirm"`)
	w := r.req(http.MethodPost, "/entries/"+r.id(kept)+"/merge", form("from", r.id(hand), "season_"+r.id(e.Seasons[0].ID), "0", "kept_season", r.id(k.Seasons[0].ID)))
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || loc != r.page(kept, hand) {
		t.Errorf("sent meanwhile: %d %s", w.Code, loc)
	}
	if ps, err := r.st.Passes(t.Context(), r.u, hand); err != nil || len(ps) != 1 {
		t.Errorf("merged meanwhile: %+v, %v", ps, err)
	}

	// The one that goes waits too: its numbers aren't final.
	r.pass(kept, store.PassInput{SeasonID: k.Seasons[0].ID, Status: "done"})
	for i, source := range []string{"tmdb", "anilist"} {
		other := r.from(source, 20+i, "show", "Lamps", store.CatalogSeason{Number: 1, Title: "Season 1"})
		contains(t, "the other walking, into "+source+"'s", r.get(r.page(other, kept)), `data-poll="merge-body"`)
	}
}

// A season says its number, and the name it has of its own.
func TestSeasonName(t *testing.T) {
	t.Parallel()
	p := i18n.For("en")
	show := store.Work{Title: "Lamp", OriginalTitle: "Ranpu"}
	for title, want := range map[string]string{
		"Lamp": "S2", "Lamp Season 2": "S2", "Season 2": "S2", "Lamp: The Long Night": "S2 · The Long Night", "Ranpu - Haru": "S2 · Haru",
		"Lamplight": "S2 · Lamplight", "The Lamp": "S2 · The Lamp", "Lamp II": "S2 · II",
	} {
		if got := seasonName(p, store.Work{Title: title, SortIndex: 2}, show); got != want {
			t.Errorf("%s: %q, want %q", title, got, want)
		}
	}
	if got := seasonName(p, store.Work{Title: "Lamplight S2", SortIndex: 2, IsCustom: true}, show); got != "S2" {
		t.Errorf("by hand: %q", got)
	}
	if got := seasonName(p, store.Work{Title: "Lamp: Specials", IsCustom: true}, show); got != "Specials" {
		t.Errorf("with no number: %q", got)
	}
	if got := seasonName(p, store.Work{Title: "Lamp", SortIndex: 2}, store.Work{Title: "Lamp"}); got != "S2" {
		t.Errorf("with no other title: %q", got)
	}
}

// Unticked, a pass on both is two. Two presses at once merge once, and
// both lead back to Library health.
func TestEntryMergeTwice(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	kept, hand := r.from("tmdb", 101, "movie", "Northbound"), r.hand("movie", "Northbound")
	ours := r.pass(kept, store.PassInput{Status: "done", Finished: "2023"})
	both := r.pass(hand, store.PassInput{Status: "done", Finished: "2023"})
	body := r.sent(kept, hand, "pass", r.id(both), "with_"+r.id(both), r.id(ours))
	codes := make([]int, 4)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			codes[i] = r.req(http.MethodPost, "/entries/"+r.id(kept)+"/merge", body).Code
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
	show := store.Entry{Work: store.Work{Type: "game", Title: "Harbour"}, Seasons: []store.Work{{ID: 1, Title: "Harbour", SortIndex: 1}, {ID: 3, Title: "Harbour: Low Tide", SortIndex: 2}}}
	for name, tc := range map[string]struct {
		keep, from store.Pass
		said, kept string
	}{
		"the same day":               {store.Pass{Status: "done", Finished: "2023-09-17"}, store.Pass{Status: "done", Finished: "2023-09-17"}, "Played 17 Sep 2023", ""},
		"a finer day":                {store.Pass{Status: "done", Finished: "2023"}, store.Pass{Status: "done", Finished: "2023-09-17"}, "Played 17 Sep 2023 in one, 2023 in the other", ""},
		"no dates":                   {store.Pass{Status: "done"}, store.Pass{Status: "done"}, "Done", ""},
		"no date on one":             {store.Pass{Status: "dropped", Started: "2023"}, store.Pass{Status: "dropped"}, "Gave up · Started 2023 in one, no date in the other", ""},
		"a start on one":             {store.Pass{Status: "done", Started: "2023-02", Finished: "2023-05"}, store.Pass{Status: "done", Finished: "2023-05"}, "Played Feb 2023 – May 2023 in one, played May 2023 in the other", ""},
		"a start, an end":            {store.Pass{Status: "done", Started: "2023"}, store.Pass{Status: "done", Finished: "2023-05"}, "Played May 2023 in one, started 2023 in the other", ""},
		"paused on one":              {store.Pass{Status: "paused", Started: "2024"}, store.Pass{Status: "in_progress"}, "Paused · Started 2024 in one, in progress in the other", ""},
		"a season":                   {store.Pass{Status: "done", SeasonID: 1}, store.Pass{Status: "done", SeasonID: 2}, "S1 · Done", ""},
		"a season with a name":       {store.Pass{Status: "done", SeasonID: 3}, store.Pass{Status: "done", SeasonID: 2}, "S2 · Low Tide · Done", ""},
		"other hours":                {store.Pass{Status: "done", Hours: 5, Service: "gog"}, store.Pass{Status: "done", Hours: 60.5, Service: "steam", Platform: "Deck"}, "Done", "It keeps 5h · GOG, not 61h · Steam · Deck."},
		"a console it lacks":         {store.Pass{Status: "done", Service: "steam"}, store.Pass{Status: "done", Service: "steam", Platform: "Deck"}, "Done", ""},
		"a store that says more":     {store.Pass{Status: "done", Service: "steam", Platform: "Deck"}, store.Pass{Status: "done", Service: "steam"}, "Done", ""},
		"a console it has":           {store.Pass{Status: "done", Service: "steam", Platform: "Deck"}, store.Pass{Status: "done", Platform: "Deck"}, "Done", ""},
		"a store of another console": {store.Pass{Status: "done", Platform: "Deck"}, store.Pass{Status: "done", Service: "gog", Platform: "PC"}, "Done", "It keeps Deck, not GOG · PC."},
		"hours on one":               {store.Pass{Status: "done", Hours: 5}, store.Pass{Status: "done", Format: "digital"}, "Done", ""},
		"all it can say": {store.Pass{Status: "done", Platform: "A", Format: "cinema", Completion: "beaten", Progress: "B", Venue: "C", City: "D", Performers: "E"},
			store.Pass{Status: "done", Platform: "a", Format: "disc", Completion: "100%", Progress: "b", Venue: "c", City: "d", Performers: "e"}, "Done",
			"It keeps A · Cinema · Beaten · B · C · D · E, not a · Disc · 100% · b · c · d · e."},
	} {
		x := store.SamePass{Keep: tc.keep, From: tc.from}
		if got := sameSaid(p, show, x); got != tc.said {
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
	m.FromPasses[0].Finished, m.FromPasses[1].SeasonID, m.From.Seasons = "2024", 3, []store.Work{{ID: 3, Title: "Season 4", SortIndex: 4}}
	got := strings.Join(mergeLines(p, m), "\n")
	want := "Played 2024\nS4 · Done\nDone\nDone\nDone\nand 2 more\nYour score: 8\nAlso counted in 2018\nTags: c\nCollections: A, B\nOwned on Steam and GOG\n" +
		"Its place in your ranking of 2019 and 2020\nIts cover\nYour notes, after the ones already there:"
	if got != want {
		t.Errorf("lines\n%s\nwant\n%s", got, want)
	}
	m = store.EntriesMerge{From: m.From, FromPasses: m.FromPasses[:shownPasses], Notes: "x"}
	if got := mergeLines(p, m); len(got) != shownPasses+1 || got[shownPasses] != "Your notes:" {
		t.Errorf("lines %q", got)
	}
}

// Two games entered by hand that a store has as two stay two, and the
// page says so for good, whichever way round it was opened.
func TestEntryMergeTwoGames(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	a, b := r.hand("game", "Harbour"), r.hand("game", "Harbour")
	_, err := r.st.DB.ExecContext(t.Context(), `UPDATE works SET external_ids = json_object('steam', id) WHERE type = 'game'`)
	r.do(err)
	r.checkCatalan(r.page(a, b))
	for _, x := range [][2]int64{{a, b}, {b, a}} {
		page := r.get(r.page(x[0], x[1]))
		contains(t, "two games", page, "Each is its own game on Steam", `<form method="post" action="/health/dismiss"`, `name="check" value="twice"`,
			`name="a" value="`+r.id(x[0])+`"`, `name="b" value="`+r.id(x[1])+`"`)
		lacks(t, "two games", page, `data-hook="confirm"`, "What moves over", "Keep this one instead")
		if w := r.req(http.MethodPost, "/entries/"+r.id(x[0])+"/merge", form("from", r.id(x[1]))); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("sent anyway: %d", w.Code)
		}
		dismiss := form("from", r.id(x[1]), "check", "twice", "show", "twice", "a", r.id(x[0]), "b", r.id(x[1]))
		if loc := r.req(http.MethodPost, "/health/dismiss", dismiss).Header().Get("Location"); loc != "/health?show=twice" {
			t.Errorf("dismissed, back to %q", loc)
		}
		lacks(t, "dismissed", r.get("/health?show=twice"), "/merge?")
		r.post("/health/restore", form("check", "twice", "a", r.id(x[0]), "b", r.id(x[1])))
	}
}
