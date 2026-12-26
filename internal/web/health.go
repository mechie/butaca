package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/store"
)

// Library health: what in the user's library looks wrong, by check
// (store.HealthChecks), each item with a link to where it's fixed and a
// way to say it isn't a problem. The page reads the library; it writes
// only those dismissals. All checks show their first few; ?show= one
// check, whole, growing as it's scrolled. ?dismissed=1 lists what the
// user dismissed instead, to show it again.

// healthShown is how many items of each check the page shows before
// "See all".
const healthShown = 3

// healthData is the health page: how many open problems each check found
// (Counts, Total all) and how many the user dismissed (Gone, GoneTotal),
// and the items shown, all checks' first few or Show's, growing (Grow):
// the open ones, or with Dismissed the dismissed ones.
type healthData struct {
	Checks    []string
	Counts    map[string]int
	Total     int
	Gone      map[string]int
	GoneTotal int
	Dismissed bool
	Show      string
	Shown     int // how many items of each check show under All
	Dates     []store.OddPass
	People    []store.PeoplePair
	Twice     []twiceRow
	Covers    []store.Entry
	Unmarked  []store.UnmarkedGame
	Unlogged  []unloggedRow
	Steam     map[string][]store.HealthGame // by check
	Fill      int                           // playthroughs "Fill in all" would fill in
	Storeless []store.StorelessPass
	FillStore int // those of them "Fill in all" would
	Grow      growth
}

// unloggedRow is a game played on Steam with nothing logged, with the day
// it was last played.
type unloggedRow struct {
	store.UnloggedGame
	Played fuzzy.Date
}

// healthEntry is an entry a check found, with the provider its work
// comes from (Source, "" for one entered by hand).
type healthEntry struct {
	store.Entry
	Source string
}

// twiceRow is two entries that look like the same work, with where the
// pair is fixed: Fix match on the one entered by hand, or on the second
// of two from providers, whose search finds the other (picking it merges
// them); "" for two entered by hand.
type twiceRow struct {
	A, B healthEntry
	Fix  string
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	q := r.URL.Query()
	show := q.Get("show")
	if !slices.Contains(store.HealthChecks, show) {
		show = ""
	}
	gone := q.Get("dismissed") == "1"
	g := s.growing(q)
	// win is the window of a check's items to read: all checks' first
	// few, or the shown check's batch (the others are only counted).
	win := func(check string) store.Window {
		if check == show {
			return g.window()
		}
		return store.Window{Limit: healthShown}
	}
	d := healthData{Checks: store.HealthChecks, Counts: map[string]int{}, Gone: map[string]int{}, Dismissed: gone, Show: show,
		Shown: healthShown}
	count := func(check string, n store.HealthCount) {
		d.Counts[check], d.Gone[check] = n.Open, n.Dismissed
	}

	dates, n, err := s.store.OddPasses(ctx, u, fuzzy.DayOf(s.today(r)), gone, win(store.HealthDates))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	count(store.HealthDates, n)
	d.Dates = dates

	if d.People, n, err = s.store.LikelySamePeople(ctx, u, gone, win(store.HealthPeople)); err != nil {
		s.fail(w, r, err)
		return
	}
	count(store.HealthPeople, n)

	pairs, n, err := s.store.LikelySameEntries(ctx, u, gone, win(store.HealthTwice))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	count(store.HealthTwice, n)
	for _, p := range pairs {
		d.Twice = append(d.Twice, s.twiceRow(p))
	}

	// A cover is added on the entry's edit form, which takes one only
	// with images on.
	if s.Covers != nil {
		if d.Covers, n, err = s.store.CoverlessEntries(ctx, u, gone, win(store.HealthCovers)); err != nil {
			s.fail(w, r, err)
			return
		}
		count(store.HealthCovers, n)
	}

	if d.Unmarked, n, err = s.store.UnmarkedGames(ctx, u, gone, win(store.HealthUnmarked)); err != nil {
		s.fail(w, r, err)
		return
	}
	count(store.HealthUnmarked, n)

	unlogged, n, err := s.store.UnloggedGames(ctx, u, gone, win(store.HealthUnlogged))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	count(store.HealthUnlogged, n)
	for _, g := range unlogged {
		d.Unlogged = append(d.Unlogged, unloggedRow{g, s.localDay(r, g.LastPlayed)})
	}

	steam, err := s.store.SteamHealth(ctx, u, gone, win)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for check, n := range steam.Count {
		count(check, n)
	}
	d.Steam, d.Fill = steam.Games, steam.Fill

	if d.Storeless, n, d.FillStore, err = s.store.StorelessPasses(ctx, u, gone, win(store.HealthNoStore)); err != nil {
		s.fail(w, r, err)
		return
	}
	count(store.HealthNoStore, n)

	for _, c := range d.Checks {
		d.Total += d.Counts[c]
		d.GoneTotal += d.Gone[c]
	}
	shown := d.Counts
	if gone {
		shown = d.Gone
	}
	if shown[show] == 0 && g.From == 0 {
		// Nothing left in that check (its last one fixed or dismissed):
		// all checks, as they are. A batch app.js asks for stays in the
		// check, empty.
		show, d.Show = "", ""
	}
	if show != "" {
		// One check, whole: the others' items go.
		if show != store.HealthDates {
			d.Dates = nil
		}
		if show != store.HealthPeople {
			d.People = nil
		}
		if show != store.HealthTwice {
			d.Twice = nil
		}
		if show != store.HealthCovers {
			d.Covers = nil
		}
		if show != store.HealthUnmarked {
			d.Unmarked = nil
		}
		if show != store.HealthUnlogged {
			d.Unlogged = nil
		}
		if show != store.HealthNoStore {
			d.Storeless = nil
		}
		d.Steam = map[string][]store.HealthGame{show: d.Steam[show]}
		d.Grow = s.grown(g, shown[show], "/health", healthQuery(show, gone))
	}
	s.render(w, r, http.StatusOK, "health", "more", "health.title", d)
}

// healthQuery is the health page's query: one check's items (show, ""
// for all), dismissed or open.
func healthQuery(show string, dismissed bool) url.Values {
	q := url.Values{}
	if show != "" {
		q.Set("show", show)
	}
	if dismissed {
		q.Set("dismissed", "1")
	}
	return q
}

// healthDismiss records that a problem the page shows isn't one; the
// form names its check and subject (a, and b for a pair).
func (s *server) healthDismiss(w http.ResponseWriter, r *http.Request) {
	check, a, b := r.PostForm.Get("check"), s.formID(r.PostForm, "a"), s.formID(r.PostForm, "b")
	about, err := s.store.DismissHealth(r.Context(), userID(r), fuzzy.DayOf(s.today(r)), check, a, b)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setToast(w, toast{Msg: "toast.health_dismissed", Title: andList(reqCtx(r.Context()).printer, about)})
	s.healthBack(w, r)
}

// healthRestore shows a problem the user dismissed again.
func (s *server) healthRestore(w http.ResponseWriter, r *http.Request) {
	check, a, b := r.PostForm.Get("check"), s.formID(r.PostForm, "a"), s.formID(r.PostForm, "b")
	about, err := s.store.RestoreHealth(r.Context(), userID(r), fuzzy.DayOf(s.today(r)), check, a, b)
	if errors.Is(err, store.ErrNotFound) {
		// Shown again already (pressed twice, or from another tab): the
		// page as it is.
		s.healthBack(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(about) > 0 {
		s.setToast(w, toast{Msg: "toast.health_restored", Title: andList(reqCtx(r.Context()).printer, about)})
	}
	s.healthBack(w, r)
}

// healthBack goes back to the health page a form was sent from.
func (s *server) healthBack(w http.ResponseWriter, r *http.Request) {
	show := r.PostForm.Get("show")
	if !slices.Contains(store.HealthChecks, show) {
		show = ""
	}
	// As far as the list had grown, too.
	seeOther(w, r, s.growURL("/health", healthQuery(show, r.PostForm.Get("dismissed") == "1"), r.PostForm))
}

// healthEntryOf is e with the provider its work comes from.
func healthEntryOf(e store.Entry) healthEntry {
	h := healthEntry{Entry: e}
	if !e.Work.IsCustom {
		for _, p := range registry.Sources {
			if _, ok := e.Work.ExternalIDs[p.ID]; ok {
				h.Source = p.ID
				break
			}
		}
	}
	return h
}

func (s *server) twiceRow(p store.EntryPair) twiceRow {
	row := twiceRow{A: healthEntryOf(p.A), B: healthEntryOf(p.B)}
	switch {
	case p.A.Work.IsCustom && !p.B.Work.IsCustom:
		if s.canRematch(p.A.Work) {
			row.Fix = s.entryURL(p.A.ID) + "/match"
		}
	case !p.A.Work.IsCustom:
		row.Fix = s.entryURL(p.B.ID) + "/match"
	}
	return row
}
