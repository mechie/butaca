package web

import (
	"net/http"
	"net/url"
	"slices"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/store"
)

// Library health: what in the user's library looks wrong, by check
// (store.HealthChecks), each item with a link to where it's fixed. The
// page only reads. All checks show their first few; ?show= one check,
// whole, growing as it's scrolled.

// healthShown is how many items of each check the page shows before
// "See all".
const healthShown = 3

// healthData is the health page: how many items each check found
// (Counts, Total all), and the items shown, all checks' first few or
// Show's, growing (Grow).
type healthData struct {
	Checks []string
	Counts map[string]int
	Total  int
	Show   string
	Shown  int // how many items of each check show under All
	Dates  []store.OddPass
	People []store.PeoplePair
	Twice  []twiceRow
	Covers []store.Entry
	Grow   growth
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
	g := s.growing(q)
	// win is the window of a check's items to read: all checks' first
	// few, or the shown check's batch (the others are only counted).
	win := func(check string) store.Window {
		if check == show {
			return g.window()
		}
		return store.Window{Limit: healthShown}
	}
	d := healthData{Checks: store.HealthChecks, Counts: map[string]int{}, Show: show, Shown: healthShown}
	params := url.Values{"show": {show}}

	dates, n, err := s.store.OddPasses(ctx, u, fuzzy.DayOf(s.today(r)), win(store.HealthDates))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Counts[store.HealthDates], d.Dates = n, dates

	people, err := s.store.LikelySamePeople(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Counts[store.HealthPeople] = len(people)
	d.People = healthFirst(people)

	pairs, err := s.store.LikelySameEntries(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Counts[store.HealthTwice] = len(pairs)
	for _, p := range healthFirst(pairs) {
		d.Twice = append(d.Twice, s.twiceRow(p))
	}

	// A cover is added on the entry's edit form, which takes one only
	// with images on.
	if s.Covers != nil {
		covers, n, err := s.store.CoverlessEntries(ctx, u, win(store.HealthCovers))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		d.Counts[store.HealthCovers], d.Covers = n, covers
	}

	for _, c := range d.Checks {
		d.Total += d.Counts[c]
	}
	if show != "" {
		// One check, whole: the others' items go, and the lists made in
		// Go are cut to the window.
		d.People, d.Twice = nil, nil
		switch show {
		case store.HealthPeople:
			d.People, d.Grow = rowsOf(s, people, g, "/health", params)
		case store.HealthTwice:
			var shown []store.EntryPair
			shown, d.Grow = rowsOf(s, pairs, g, "/health", params)
			for _, p := range shown {
				d.Twice = append(d.Twice, s.twiceRow(p))
			}
		default:
			d.Grow = s.grown(g, d.Counts[show], "/health", params)
		}
		if show != store.HealthDates {
			d.Dates = nil
		}
		if show != store.HealthCovers {
			d.Covers = nil
		}
	}
	s.render(w, r, http.StatusOK, "health", "more", "health.title", d)
}

// healthFirst is the first few of a check's items, as all checks show them.
func healthFirst[T any](all []T) []T { return all[:min(len(all), healthShown)] }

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
