package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
)

// lampsSource is AniList with a show of three seasons, "Lamps" (7).
type lampsSource struct{ listSource }

func (*lampsSource) Fetch(_ context.Context, typ, id string) (*provider.Work, error) {
	if typ != "show" || id != "7" {
		return nil, provider.ErrNotFound
	}
	return &provider.Work{Candidate: provider.Candidate{Source: "anilist", ID: id, Type: typ, Title: "Lamps", ReleaseDate: "2022-04-09"}, ExternalIDs: map[string]any{"anilist": 7},
		Seasons: []provider.Season{{Number: 1, Title: "Lamps", ReleaseDate: "2022-04-09"}, {Number: 2, Title: "Lamps: Part 2", ReleaseDate: "2022-10-08"},
			{Number: 3, Title: "Lamps: The Long Night", ReleaseDate: "2024-01-08"}}}, nil
}

// newMatchRig is a library with "Lamps" from TMDB, both its seasons watched,
// and a queue for what the app asks AniList later.
func newMatchRig(t *testing.T) (r mergeRig, show int64, seasons []store.Work) {
	t.Helper()
	r = newMergeRig(t)
	d := r.st.DB
	r.client = newApp(t, d, withSources(&fakeSource{}, &lampsSource{listSource{id: "anilist", types: []string{"show"}}}), func(c *Config) {
		c.Refresh = &refresh.Refresher{Shared: &store.Shared{DB: d}, Queue: &jobs.Queue{DB: d}, Log: slog.New(slog.DiscardHandler)}
	})
	season := func(n int, title string, date fuzzy.Date) store.CatalogSeason {
		return store.CatalogSeason{Number: n, Title: title, ReleaseDate: date}
	}
	show = r.from("tmdb", 1, "show", "Lamps", season(1, "Season 1", "2022-04-08"), season(2, "Season 2", "2024-01-07"))
	seasons = r.seasons(show)
	r.pass(show, store.PassInput{SeasonID: seasons[0].ID, Status: "done", Finished: "2022"})
	r.pass(show, store.PassInput{SeasonID: seasons[1].ID, Status: "done", Finished: "2024-03-04"})
	return r, show, seasons
}

func (r mergeRig) seasons(entry int64) []store.Work {
	r.t.Helper()
	e, err := r.st.Entry(r.t.Context(), r.u, entry)
	r.do(err)
	return e.Seasons
}

// on is the numbers of the seasons the entry's passes are on, oldest first.
func (r mergeRig) on(entry int64) (out []int) {
	r.t.Helper()
	ps, err := r.st.Passes(r.t.Context(), r.u, entry)
	r.do(err)
	for i := range ps {
		out = append(out, ps[len(ps)-1-i].SeasonIndex)
	}
	return out
}

// Picking AniList's show for one from TMDB asks which season is which
// first, each where it aired picked already, and moves what's logged there.
func TestRematchSeasons(t *testing.T) {
	t.Parallel()
	r, show, old := newMatchRig(t)
	entry := "/entries/" + r.id(show)
	step := entry + "/match/seasons"
	to := r.post(entry+"/match", form("source", "anilist", "work", "7"))
	if to != step+"?source=anilist&work=7" {
		t.Fatalf("picking went to %s", to)
	}
	page := r.get(to)
	r.checkCatalan(to)
	contains(t, "step", page, "<h1>Which season is which?</h1>", `href="`+entry+`/match"><svg`, ">Fix match<", "AniList, 2022", `data-hook="title">Lamps<`,
		`<span class="title">S1</span> <span class="meta">Watched 2022</span>`, `<select name="season_`+r.id(old[1].ID)+`" autocomplete`,
		">S2 · Part 2 (2022)</option>", ` selected>S1 (2022)</option>`, ` selected>S3 · The Long Night (2024)</option>`, `<option value="0">New season</option>`, "Match to this one")
	lacks(t, "step", page, "data-poll", "data-live", "be undone")
	if got := r.on(show); got[1] != 2 || r.seasons(show)[0].ID != old[0].ID {
		t.Fatalf("moved before asking: %v", got)
	}

	f := pageForm(page)
	f.Del("season_" + r.id(old[1].ID))
	w := r.req(http.MethodPost, step, f)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("with a season unsaid: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), "This has changed. Check it again.", ` selected>S3 · The Long Night (2024)</option>`)
	f = pageForm(page)
	f.Set("season_"+r.id(old[1].ID), "0")
	w = r.req(http.MethodPost, step, f)
	if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || loc != entry {
		t.Fatalf("sent: %d %s", w.Code, loc)
	}
	v := toastValues(t, w)
	if v.Get("m") != "toast.rematched" || v.Get("t") != "Lamps" || v.Get("e") == "" {
		t.Errorf("toast %v, want one with Undo", v)
	}
	if got := r.on(show); len(got) != 2 || got[0] != 1 || got[1] != 4 {
		t.Errorf("watches on %v", got)
	}
	contains(t, "history", r.get(entry+"/history"), "Season: Season 1 → Lamps")
	// Pressed twice, or gone back to, it's done.
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		path, body := step, f
		if method == http.MethodGet {
			path, body = to, nil
		}
		if w := r.req(method, path, body); w.Code != http.StatusSeeOther || w.Header().Get("Location") != entry {
			t.Errorf("%s once done: %d %s", method, w.Code, w.Header().Get("Location"))
		}
	}
	r.post(entry+"/undo", form("from", v.Get("f"), "to", v.Get("to")))
	if got := r.on(show); got[0] != 1 || got[1] != 2 || r.seasons(show)[0].ID != old[0].ID {
		t.Errorf("after Undo, watches on %v", got)
	}

	for _, q := range []string{"", "?source=anilist&work=8", "?source=nope&work=7", "?source=wikidata&work=7", "?work=7"} {
		if w := r.req(http.MethodGet, step+q, nil); w.Code != http.StatusNotFound {
			t.Errorf("%q: %d", q, w.Code)
		}
	}
}

// While AniList is still being asked for the show's other seasons the step
// waits, and with nothing logged on a season by then there's nothing to ask.
func TestRematchSeasonsWalking(t *testing.T) {
	t.Parallel()
	r, show, _ := newMatchRig(t)
	entry := "/entries/" + r.id(show)
	to := r.post(entry+"/match", form("source", "anilist", "work", "7"))
	f := pageForm(r.get(to))
	m, err := r.st.RematchSeasonsPreview(t.Context(), r.u, show, "anilist", "7", nil)
	r.do(err)
	r.do((&refresh.Refresher{Queue: &jobs.Queue{DB: r.st.DB}}).Rewalk(t.Context(), m.Keep.Work.ID))
	page := r.get(to)
	contains(t, "walking", page, `data-poll="merge-body"`, "Finding the other seasons on AniList", `href="`+entry+`/match/seasons?source=anilist&amp;work=7" data-fallback`)
	lacks(t, "walking", page, "New season", "Match to this one")
	if w := r.req(http.MethodPost, entry+"/match/seasons", f); w.Code != http.StatusSeeOther || w.Header().Get("Location") != to {
		t.Errorf("sent meanwhile: %d %s", w.Code, w.Header().Get("Location"))
	}
	ps, err := r.st.Passes(t.Context(), r.u, show)
	r.do(err)
	for _, p := range ps {
		r.do(r.st.TrashPass(t.Context(), r.u, p.ID))
	}
	if w := r.req(http.MethodGet, to, nil); w.Code != http.StatusSeeOther || w.Header().Get("Location") != entry+"/match" {
		t.Errorf("nothing to ask: %d %s", w.Code, w.Header().Get("Location"))
	}
	w := r.req(http.MethodPost, entry+"/match", form("source", "anilist", "work", "7"))
	if v := toastValues(t, w); w.Header().Get("Location") != entry || v.Get("m") != "toast.rematched" {
		t.Errorf("nothing to ask, picked: %s %v", w.Header().Get("Location"), v)
	}
}

// Between two of TMDB's the numbers tell, so nothing is asked, and the
// history says a season changed even to one of the same name.
func TestRematchSeasonsByNumber(t *testing.T) {
	t.Parallel()
	r, show, _ := newMatchRig(t)
	entry := "/entries/" + r.id(show)
	if to := r.post(entry+"/match", form("source", "tmdb", "work", "201")); to != entry {
		t.Fatalf("picking went to %s", to)
	}
	if got := r.on(show); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Errorf("watches on %v", got)
	}
	contains(t, "history", r.get(entry+"/history"), "Season: Season 1<", "Season: Season 2<")
}

// AniList's shows each count their seasons from their own start, so between
// two of them it's asked too, with the one of the same number picked, or of
// the same name; also where the one picked is in the library.
func TestRematchSeasonsBetweenAniLists(t *testing.T) {
	t.Parallel()
	for name, had := range map[string]bool{"new": false, "in the library": true} {
		r, _, _ := newMatchRig(t)
		var kept int64
		if had {
			kept = r.from("anilist", 7, "show", "Lamps", store.CatalogSeason{Number: 1, Title: "Lamps"}, store.CatalogSeason{Number: 2, Title: "Lamps: Part 2"},
				store.CatalogSeason{Number: 3, Title: "Lamps: The Long Night"})
		}
		show := r.from("anilist", 9, "show", "Lanterns", store.CatalogSeason{Number: 1, Title: "Lanterns", ReleaseDate: "2024-01-08"}, store.CatalogSeason{Number: 2, Title: "Lanterns: The Long Night"})
		old := r.seasons(show)
		r.pass(show, store.PassInput{SeasonID: old[0].ID, Status: "done", Finished: "2024"})
		r.pass(show, store.PassInput{SeasonID: old[1].ID, Status: "done", Finished: "2025"})
		entry := "/entries/" + r.id(show)
		to, form2, goes := r.post(entry+"/match", form("source", "anilist", "work", "7")), entry+"/match/seasons", show
		if had {
			form2, goes = "/entries/"+r.id(kept)+"/merge", kept
		}
		if !strings.HasPrefix(to, form2+"?") {
			t.Fatalf("%s: picking went to %s", name, to)
		}
		page := r.get(to)
		r.checkCatalan(to)
		contains(t, name, page, "Which season is which?", ` selected>S1`, ` selected>S3 · The Long Night`)
		f := pageForm(page)
		f.Set("season_"+r.id(old[0].ID), f.Get("season_"+r.id(old[1].ID)))
		if got := r.post(form2, f); got != "/entries/"+r.id(goes) {
			t.Errorf("%s: sent: %s", name, got)
		}
		if got := r.on(goes); len(got) != 2 || got[0] != 3 || got[1] != 3 {
			t.Errorf("%s: watches on %v", name, got)
		}
	}
}

// A show of TMDB's that's AniList's in the library, by its link, merges into
// that one, which stays AniList's.
func TestRematchLinkedShow(t *testing.T) {
	t.Parallel()
	r, show, old := newMatchRig(t)
	had := r.from("anilist", 7, "show", "Lanterns", store.CatalogSeason{Number: 1, Title: "Lanterns", ReleaseDate: "2022-04-09"}, store.CatalogSeason{Number: 2, Title: "Part 2", ReleaseDate: "2024-01-08"})
	e, err := r.st.Entry(t.Context(), r.u, had)
	r.do(err)
	r.do((&store.Shared{DB: r.st.DB}).SetLinks(t.Context(), e.Work.ID, store.Links{"tmdb": {"201"}}))
	to := r.post("/entries/"+r.id(show)+"/match", form("source", "tmdb", "work", "201"))
	if to != "/entries/"+r.id(had)+"/merge?from="+r.id(show)+"&match=1" {
		t.Fatalf("picking went to %s", to)
	}
	page := r.get(to)
	contains(t, "merge page", page, "Which season is which?", `name="season_`+r.id(old[0].ID)+`"`)
	if got := r.post("/entries/"+r.id(had)+"/merge", pageForm(page)); got != "/entries/"+r.id(had) {
		t.Errorf("merging went to %s", got)
	}
	if got := r.on(had); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Errorf("watches on %v", got)
	}
	if e, err = r.st.Entry(t.Context(), r.u, had); err != nil || e.Work.ExternalIDs["anilist"] == nil || len(e.Seasons) != 2 {
		t.Errorf("kept %+v, %v", e, err)
	}
}

// What's missing when a show is picked may have been found by the time the
// step is drawn (AniList gives a show's first season, then the rest): it
// still asks, as nothing has moved, with the season of that number picked.
func TestRematchSeasonsFound(t *testing.T) {
	t.Parallel()
	r, _, _ := newMatchRig(t)
	show := r.from("anilist", 9, "show", "Lamps", store.CatalogSeason{Number: 4, Title: "The Short Day"})
	r.pass(show, store.PassInput{SeasonID: r.seasons(show)[0].ID, Status: "done", Finished: "2025"})
	entry := "/entries/" + r.id(show)
	to := r.post(entry+"/match", form("source", "anilist", "work", "7"))
	if to != entry+"/match/seasons?source=anilist&work=7" {
		t.Fatalf("picking went to %s", to)
	}
	contains(t, "without it", r.get(to), `<option value="0" selected>New season</option>`)
	m, err := r.st.RematchSeasonsPreview(t.Context(), r.u, show, "anilist", "7", nil)
	r.do(err)
	_, err = r.st.DB.ExecContext(t.Context(), `INSERT INTO works (type, title, parent_id, sort_index, external_ids, is_custom) VALUES ('show', 'Lamps S4', ?, 4, '{"anilist":10}', 0)`, m.Keep.Work.ID)
	r.do(err)
	page := r.get(to)
	contains(t, "with it", page, ` selected>S4`)
	if got := r.post(entry+"/match/seasons", pageForm(page)); got != entry {
		t.Errorf("sent: %s", got)
	}
	if e, err := r.st.Entry(t.Context(), r.u, show); err != nil || e.Work.ID != m.Keep.Work.ID || len(e.Seasons) != 4 {
		t.Errorf("on %+v, %v", e, err)
	}
	if got := r.on(show); len(got) != 1 || got[0] != 4 {
		t.Errorf("watches on %v", got)
	}
}

// A show picked that the user has already goes to the page that merges the
// two, and from there back where it came from, or to the one kept.
func TestRematchShowInLibrary(t *testing.T) {
	t.Parallel()
	r, show, _ := newMatchRig(t)
	had := r.from("anilist", 7, "show", "Lanterns", store.CatalogSeason{Number: 1, Title: "Lanterns", ReleaseDate: "2022-04-09"}, store.CatalogSeason{Number: 2, Title: "Part 2", ReleaseDate: "2024-01-08"})
	r.pass(had, store.PassInput{SeasonID: r.seasons(had)[0].ID, Status: "done", Finished: "2022-05-06"})
	entry := "/entries/" + r.id(show)
	merge := "/entries/" + r.id(had) + "/merge?from=" + r.id(show)
	to := r.post(entry+"/match", form("source", "anilist", "work", "7"))
	if to != merge+"&match=1" {
		t.Fatalf("picking went to %s", to)
	}
	if w := r.req(http.MethodGet, merge, nil); w.Code != http.StatusNotFound {
		t.Errorf("as if Library health had found them: %d", w.Code)
	}
	if w := r.req(http.MethodGet, entry+"/match/seasons?source=anilist&work=7", nil); w.Header().Get("Location") != to {
		t.Errorf("its seasons step: %d %s", w.Code, w.Header().Get("Location"))
	}
	page := r.get(to)
	r.checkCatalan(to)
	contains(t, "merge page", page, `href="`+entry+`/match"><svg`, ">Fix match<", `href="`+entry+`/match" data-leave`, `name="match" value="1"`, "Which season is which?", "Logged twice?", "be undone")
	lacks(t, "merge page", page, "Keep this one instead", mergeHome)

	f := pageForm(page)
	f.Del("plan")
	w := r.req(http.MethodPost, "/entries/"+r.id(had)+"/merge", f)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("without its plan: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), `name="match" value="1"`, `href="`+entry+`/match" data-leave`)
	for _, name := range []string{"merged", "pressed twice"} {
		w = r.req(http.MethodPost, "/entries/"+r.id(had)+"/merge", pageForm(page))
		if loc := w.Header().Get("Location"); w.Code != http.StatusSeeOther || loc != "/entries/"+r.id(had) {
			t.Errorf("%s: %d %s", name, w.Code, loc)
		}
	}
	if got := r.on(had); len(got) != 2 || got[0]+got[1] != 3 {
		t.Errorf("watches on %v", got)
	}

	// By hand too; a film merges at once, as ever.
	hand := r.hand("show", "Lights")
	tmdb := r.from("tmdb", 201, "show", "Paper Moons")
	if to := r.post("/entries/"+r.id(hand)+"/match", form("source", "tmdb", "work", "201")); to != "/entries/"+r.id(tmdb)+"/merge?from="+r.id(hand)+"&match=1" {
		t.Errorf("by hand went to %s", to)
	}
}

// noWalk has the seasons walked only when asked.
type noWalk struct{ refresh.AniList }

// What the step adds to the catalog is queued as a show added is.
func TestRematchSeasonsQueuesWalk(t *testing.T) {
	t.Parallel()
	r, show, _ := newMatchRig(t)
	d := r.st.DB
	r.client = newApp(t, d, withSources(&fakeSource{}, &lampsSource{listSource{id: "anilist", types: []string{"show"}}}), func(c *Config) {
		c.Refresh = &refresh.Refresher{Shared: &store.Shared{DB: d}, Queue: &jobs.Queue{DB: d}, Log: slog.New(slog.DiscardHandler), AniList: noWalk{}}
	})
	pick := func() *httptest.ResponseRecorder {
		return r.req(http.MethodPost, "/entries/"+r.id(show)+"/match", form("source", "anilist", "work", "7"))
	}
	pick()
	queued := func() (n int) {
		r.do(d.QueryRowContext(t.Context(), `SELECT count(*) FROM jobs WHERE kind = ?`, refresh.KindWalk).Scan(&n))
		return n
	}
	if n := queued(); n != 1 {
		t.Fatalf("%d walks queued", n)
	}
	if _, err := d.ExecContext(t.Context(), `DELETE FROM jobs`); err != nil {
		t.Fatal(err)
	}
	if loc := pick().Header().Get("Location"); queued() != 0 || !strings.Contains(loc, "/match/seasons?") {
		t.Errorf("picked again: %d walks queued, to %s", queued(), loc)
	}
}
