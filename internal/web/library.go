package web

import (
	"cmp"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// filterTypes are the library filters that only make sense for some
// types, by query parameter. With types picked, the others are hidden
// (app.js) and ignored.
var filterTypes = map[string][]string{
	"finished":     {"movie", "show", "book", "comic", "game", "podcast", "live_event", "other"},
	"no_finish":    {"movie", "show", "book", "comic", "game", "podcast", "live_event", "other"},
	"format":       {"movie", "show", "book", "comic", "podcast", "live_event", "other"},
	"owned":        {"game"},
	"service":      {"game"},
	"platform":     {"game"},
	"hours_min":    {"game"},
	"no_hours":     {"game"},
	"completion":   {"game"},
	"city":         {"live_event"},
	"repeated":     {"movie", "show", "book", "comic", "game", "podcast", "live_event", "other"},
	"open_seasons": {"show"},
}

// filterFits reports whether the filter param applies to any of the
// types picked (to all, with none picked).
func filterFits(param string, picked []string) bool {
	picked = slices.DeleteFunc(slices.Clone(picked), func(t string) bool { return !slices.Contains(store.WorkTypes, t) })
	fits, ok := filterTypes[param]
	if !ok || len(picked) == 0 {
		return true
	}
	return slices.ContainsFunc(picked, func(t string) bool { return slices.Contains(fits, t) })
}

// forTypes is filterTypes[param] for a data-types attribute.
func forTypes(param string) string {
	return strings.Join(filterTypes[param], " ")
}

// libraryFilter reads the library's filters from the query string.
// Filters that don't fit the types picked are dropped, and so is the
// score range when only entries without a score are asked for.
func (s *server) libraryFilter(q url.Values) store.Filter {
	sort := q.Get("sort")
	if !slices.Contains(store.Sorts, sort) {
		sort = "score"
	}
	// Scores, dates and years read best newest/highest first.
	desc := !slices.Contains(store.SortsUp, sort)
	if d := q.Get("dir"); d == "asc" {
		desc = false
	} else if d == "desc" {
		desc = true
	}
	f := store.Filter{
		Types:        q["type"],
		Statuses:     q["status"],
		YearFrom:     formIntIn(q, "year_from", 1, 9999),
		YearTo:       formIntIn(q, "year_to", 1, 9999),
		FinishedFrom: formIntIn(q, "finished_from", 1, 9999),
		FinishedTo:   formIntIn(q, "finished_to", 1, 9999),
		NoFinish:     q.Get("no_finish") == "1",
		ScoreMin:     formIntIn(q, "score_min", 1, 10),
		ScoreMax:     formIntIn(q, "score_max", 1, 10),
		Scores:       scoreFilters[q.Get("unscored")],
		Format:       typedText(q.Get("format")),
		Owned:        slices.DeleteFunc(slices.Clone(q["owned"]), func(v string) bool { return v != store.None && !slices.Contains(store.Services, v) }),
		Service:      q.Get("service"),
		Platform:     typedText(q.Get("platform")),
		City:         typedText(q.Get("city")),
		HoursMin:     hoursMin(q.Get("hours_min")),
		NoHours:      q.Get("no_hours") == "1",
		Completion:   q.Get("completion"),
		TagID:        s.formID(q, "tag"),
		Recommender:  s.formID(q, "recommender"),
		Companion:    s.formID(q, "companion"),
		Genres:       q["genre"],
		HasNotes:     q.Get("notes") == "1",
		Repeated:     q.Get("repeated") == "1",
		OpenSeasons:  q.Get("open_seasons") == "1",
		Query:        q.Get("q"),
		Sort:         sort,
		Desc:         desc,
	}
	fits := func(param string) bool { return filterFits(param, f.Types) }
	if !fits("finished") {
		f.FinishedFrom, f.FinishedTo = 0, 0
	}
	if !fits("no_finish") {
		f.NoFinish = false
	}
	if !fits("format") {
		f.Format = ""
	}
	if !fits("owned") {
		f.Owned = nil
	}
	if !fits("service") || f.Service != store.None && !slices.Contains(store.Services, f.Service) {
		f.Service = ""
	}
	if !fits("platform") {
		f.Platform = ""
	}
	if !fits("hours_min") {
		f.HoursMin = 0
	}
	if !fits("no_hours") {
		f.NoHours = false
	}
	if !fits("completion") {
		f.Completion = ""
	}
	if !fits("city") {
		f.City = ""
	}
	if !fits("repeated") {
		f.Repeated = false
	}
	if !fits("open_seasons") {
		f.OpenSeasons = false
	}
	if f.Scores != "" {
		f.ScoreMin, f.ScoreMax = 0, 0
	}
	return f
}

// typedText is a filter's value for a field typed by hand, where "none",
// however it's written, is what None finds.
func typedText(v string) string {
	v = strings.TrimSpace(v)
	if strings.EqualFold(v, store.None) {
		return store.None
	}
	return v
}

// scoreFilters are the values of the library's unscored parameter.
var scoreFilters = map[string]store.ScoreFilter{"1": store.Unscored, "pending": store.PendingRating}

// viewParams are the library's query parameters a saved view keeps.
var viewParams = []string{"q", "type", "status", "year_from", "year_to", "finished_from", "finished_to", "no_finish",
	"score_min", "score_max", "unscored", "format", "owned", "service", "platform", "city", "hours_min", "no_hours", "completion",
	"tag", "recommender", "companion", "genre", "notes", "repeated", "open_seasons", "sort", "dir"}

// viewQuery is the canonical form of a library query: known parameters
// with a value, the default sort and order left out, keys sorted. Two
// queries showing the same view give the same string.
func (s *server) viewQuery(q url.Values) string {
	f := s.libraryFilter(q)
	out := url.Values{}
	for _, k := range viewParams {
		for _, v := range q[k] {
			if v = strings.TrimSpace(v); v != "" {
				out.Add(k, v)
			}
		}
	}
	out.Del("sort")
	out.Del("dir")
	if f.Sort != "score" {
		out.Set("sort", f.Sort)
	}
	if f.Desc == slices.Contains(store.SortsUp, f.Sort) {
		out.Set("dir", map[bool]string{true: "desc", false: "asc"}[f.Desc])
	}
	return out.Encode()
}

// savedView is a saved view as the library page shows it.
type savedView struct {
	store.SavedView
	URL     string
	Current bool // it's the view on screen
}

func (s *server) library(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	q := r.URL.Query()
	f := s.libraryFilter(q)
	counts, err := s.store.LibraryCounts(ctx, u, f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	// The filter sheet's "Show N titles", as the filters change.
	if q.Get("count") == "1" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte(reqCtx(ctx).printer.N("library.show", total))) // #nosec G705 -- plain text from the catalog and a number
		return
	}
	g := s.growing(q)
	f.Window = g.window()
	rows, err := s.store.Library(ctx, u, f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g = s.grown(g, total, "/library", libraryParams(q))
	saved, err := s.store.SavedViews(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	query := s.viewQuery(q)
	var views []savedView
	var current *savedView
	for _, v := range saved {
		views = append(views, savedView{SavedView: v, URL: "/library?" + v.Query, Current: v.Query == query})
		if v.Query == query {
			current = &views[len(views)-1]
		}
	}
	people, err := s.store.People(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tags, err := s.store.Tags(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	formats, err := s.store.Formats(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	services, err := s.store.UsedServices(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A saved view may filter by one no longer used: left out, the filter's
	// form would drop it.
	if f.Service != "" && f.Service != store.None && !slices.Contains(services, f.Service) {
		services = append(services, f.Service)
	}
	owned, err := s.store.OwnedServices(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	owned = slices.DeleteFunc(slices.Clone(store.Services), func(v string) bool { return !slices.Contains(owned, v) && !slices.Contains(f.Owned, v) })
	platforms, err := s.store.Platforms(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	cities, err := s.store.Cities(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	genres, err := s.store.Genres(ctx, u, f.Types)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// One choice for None and a typed "none" (typedText) or a blank.
	typed := func(vals []string) []string {
		return slices.DeleteFunc(vals, func(v string) bool { return v == "" || typedText(v) == store.None })
	}
	active := s.activeFilters(r, q, people, tags)
	// A filter on one status says it for every row.
	fixed := ""
	if len(f.Statuses) == 1 && slices.Contains(store.Statuses, f.Statuses[0]) {
		fixed = f.Statuses[0]
		for i := range rows {
			rows[i].Status = ""
		}
	}
	s.renderPage(w, r, http.StatusOK, "library", &page{Nav: "library", Title: "library.title", Form: q, Data: libraryData{
		Groups: groupRows(rows, f.Sort == "type", counts, g.From), Count: total, Grow: g, Ranked: f.Sort == "score" && f.Desc,
		Fixed: fixed, Filter: f, Types: store.WorkTypes, Statuses: append(slices.Clone(store.Statuses), "backlog"), People: people,
		Tags: tags, Genres: genreChoice(reqCtx(ctx).printer, genresByUse(reqCtx(ctx).printer, genres, f.Genres, peekGenres), f.Genres, peekGenres, "genre.more"), Formats: typed(formats), Owned: owned, Services: services, Platforms: typed(platforms), Cities: typed(cities), Completions: store.Completions,
		Sorts: sortLinks(q, f), Active: active, Views: views, Current: current, Query: query,
	}})
}

// peekGenres is how many of the library's most common genres its filter
// shows before the rest are opened.
const peekGenres = 6

// libraryData is the library: its rows by group, the filter and what it
// can be set to, the sorts and the saved views (Current, the one shown).
type libraryData struct {
	Groups                                            []rowGroup
	Count                                             int
	Grow                                              growth
	Ranked                                            bool
	Fixed                                             string // the one status filtered on, which rows then leave out
	Filter                                            store.Filter
	Types, Statuses                                   []string
	People                                            []store.PersonSummary
	Tags                                              []store.Tag
	Genres                                            genrePicker // in the library, the most common first
	Formats, Services, Platforms, Cities, Completions []string
	Owned                                             []string // the services games are owned on
	Sorts                                             []sortLink
	Active                                            []activeFilter
	Views                                             []savedView
	Current                                           *savedView
	Query                                             string
}

// backlogData is the backlog, of one Type or all: Grow of its Rows, and
// the strip's Counts by type with their Total.
type backlogData struct {
	Rows   []store.Row
	Type   string
	Counts []store.TypeCount
	Total  int
	Grow   growth
	Owned  map[int64][]string // the services its games are owned on, by entry
}

// libraryParams keeps the library's own parameters of q.
func libraryParams(q url.Values) url.Values {
	out := url.Values{}
	for _, k := range viewParams {
		if v, ok := q[k]; ok {
			out[k] = v
		}
	}
	return out
}

// rowGroup is a run of library rows: all of them, or one type's, with
// how many the type has in all. The first row is the library's Start-th.
type rowGroup struct {
	Type  string // "" when not grouped
	Rows  []store.Row
	Count int
	Start int
}

// groupRows splits rows by type when asked, counting each type as
// counts does; the first row is the library's from+1-th.
func groupRows(rows []store.Row, byType bool, counts map[string]int, from int) []rowGroup {
	if !byType {
		return []rowGroup{{Rows: rows, Start: from + 1}}
	}
	var out []rowGroup
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].Type != r.Type {
			out = append(out, rowGroup{Type: r.Type, Count: counts[r.Type]})
		}
		out[len(out)-1].Rows = append(out[len(out)-1].Rows, r)
	}
	return out
}

// sortLink is one choice of the library's Sort menu.
type sortLink struct {
	Sort    string
	Desc    bool
	URL     string
	Current bool
}

// sortLinks offers each order in its natural direction, and the current
// one flipped too.
func sortLinks(q url.Values, f store.Filter) []sortLink {
	q = libraryParams(q)
	var out []sortLink
	add := func(sort string, desc bool) {
		v := maps.Clone(q)
		v.Set("sort", sort)
		v.Set("dir", map[bool]string{true: "desc", false: "asc"}[desc])
		out = append(out, sortLink{Sort: sort, Desc: desc, URL: "/library?" + v.Encode(), Current: sort == f.Sort && desc == f.Desc})
	}
	for _, so := range store.Sorts {
		natural := !slices.Contains(store.SortsUp, so)
		add(so, natural)
		if so == f.Sort && so != "type" {
			add(so, !natural)
		}
	}
	return out
}

// activeFilter is a filter in force, as a chip that removes it.
type activeFilter struct {
	Label  string
	Remove string // the library without it
}

// activeFilters lists the filters q sets, each with its own removal.
func (s *server) activeFilters(r *http.Request, q url.Values, people []store.PersonSummary, tags []store.Tag) []activeFilter {
	p := reqCtx(r.Context()).printer
	q = libraryParams(q)
	var out []activeFilter
	without := func(keys ...string) string {
		v := maps.Clone(q)
		for _, k := range keys {
			v.Del(k)
		}
		return "/library?" + v.Encode()
	}
	withoutValue := func(key, val string) string {
		v := maps.Clone(q)
		v[key] = slices.DeleteFunc(slices.Clone(v[key]), func(x string) bool { return x == val })
		return "/library?" + v.Encode()
	}
	f := s.libraryFilter(q)
	for _, t := range q["type"] {
		if slices.Contains(store.WorkTypes, t) {
			out = append(out, activeFilter{p.T("type." + t), withoutValue("type", t)})
		}
	}
	for _, st := range q["status"] {
		switch {
		case st == "backlog":
			out = append(out, activeFilter{p.T("badge.backlog"), withoutValue("status", st)})
		case slices.Contains(store.Statuses, st):
			out = append(out, activeFilter{p.T("status." + st), withoutValue("status", st)})
		}
	}
	span := func(label string, from, to int, keys ...string) {
		if from == 0 && to == 0 {
			return
		}
		var v string
		switch {
		case from == to || to == 0:
			v = strconv.Itoa(from)
			if to == 0 {
				v += "–"
			}
		case from == 0:
			v = "–" + strconv.Itoa(to)
		default:
			v = strconv.Itoa(from) + "–" + strconv.Itoa(to)
		}
		out = append(out, activeFilter{p.T(label) + " " + v, without(keys...)})
	}
	span("library.consumed_in", f.YearFrom, f.YearTo, "year_from", "year_to")
	span("library.finished_in", f.FinishedFrom, f.FinishedTo, "finished_from", "finished_to")
	flag := func(on bool, label, key string) {
		if on {
			out = append(out, activeFilter{p.T(label), without(key)})
		}
	}
	flag(f.NoFinish, "library.no_finish", "no_finish")
	span("score.label", f.ScoreMin, f.ScoreMax, "score_min", "score_max")
	flag(f.Scores == store.Unscored, "library.unscored", "unscored")
	flag(f.Scores == store.PendingRating, "library.pending_rating", "unscored")
	person := func(id int64, label, key string) {
		for _, pe := range people {
			if pe.ID == id && id != 0 {
				out = append(out, activeFilter{p.T(label, pe.Name), without(key)})
			}
		}
	}
	person(f.Recommender, "library.chip_recommended", "recommender")
	person(f.Companion, "library.chip_with", "companion")
	for _, tg := range tags {
		if tg.ID == f.TagID && f.TagID != 0 {
			out = append(out, activeFilter{"#" + tg.Name, without("tag")})
		}
	}
	for _, g := range q["genre"] {
		if store.IsGenre(g) {
			out = append(out, activeFilter{p.T("genre." + g), withoutValue("genre", g)})
		}
	}
	if len(f.Owned) > 0 {
		out = append(out, activeFilter{ownedLabel(p, f.Owned), without("owned")})
	}
	flag(f.Service == store.None, "library.no_service", "service")
	if f.Service != "" && f.Service != store.None {
		out = append(out, activeFilter{serviceName(p, f.Service), without("service")})
	}
	for _, x := range []struct{ val, key, none string }{{f.Format, "format", "library.no_format"},
		{f.Platform, "platform", "library.no_platform"}, {f.City, "city", "library.no_city"}} {
		flag(x.val == store.None, x.none, x.key)
		if x.val != "" && x.val != store.None {
			out = append(out, activeFilter{x.val, without(x.key)})
		}
	}
	if f.HoursMin > 0 {
		out = append(out, activeFilter{p.T("library.chip_hours", p.Number(f.HoursMin)), without("hours_min")})
	}
	flag(f.NoHours, "library.no_hours", "no_hours")
	flag(f.Completion == store.None, "library.no_completion", "completion")
	if f.Completion != "" && slices.Contains(store.Completions, f.Completion) {
		out = append(out, activeFilter{p.T("completion." + f.Completion), without("completion")})
	}
	flag(f.HasNotes, "library.has_notes", "notes")
	flag(f.Repeated, "library.repeated", "repeated")
	flag(f.OpenSeasons, "library.open_seasons", "open_seasons")
	return out
}

func (s *server) viewSave(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.PostFormValue("query"))
	if err != nil {
		s.fail(w, r, &store.ValidationError{Field: "query", Msg: "error.required"})
		return
	}
	query := s.viewQuery(q)
	if _, err := s.store.SaveView(r.Context(), userID(r), r.PostFormValue("name"), query); err != nil {
		s.formError(w, r, err, "view_save", &page{Nav: "library", Data: viewSaveData{Query: query, Back: "/library?" + query}})
		return
	}
	seeOther(w, r, "/library?"+query)
}

// viewSaveData is the page of the form that saves the library's Query
// as a view, shown when saving it was refused.
type viewSaveData struct {
	Query, Back string
}

func (s *server) viewDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	v, err := s.store.SavedView(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.confirm(w, r, "confirm.delete_view", v.Name, "/library?"+v.Query)
}

func (s *server) viewDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	v, err := s.store.SavedView(r.Context(), userID(r), id)
	if err == nil {
		err = s.store.DeleteView(r.Context(), userID(r), id)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, "/library?"+v.Query)
}

func hoursMin(s string) float64 {
	h, err := i18n.ParseNumber(s)
	if err != nil || h < 0 {
		return 0
	}
	return h
}

func (s *server) backlog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	typ := q.Get("type")
	if !slices.Contains(store.WorkTypes, typ) {
		typ = ""
	}
	counts, err := s.store.BacklogCounts(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The strip lists the types with something waiting, and the one being
	// shown even once it's empty, so the page never loses its own tab.
	total, shown, found := 0, 0, typ == ""
	for _, c := range counts {
		total += c.Count
		if c.Type == typ {
			shown, found = c.Count, true
		}
	}
	if !found {
		counts = append(counts, store.TypeCount{Type: typ})
		slices.SortFunc(counts, func(a, b store.TypeCount) int {
			return cmp.Compare(slices.Index(store.WorkTypes, a.Type), slices.Index(store.WorkTypes, b.Type))
		})
	}
	if typ == "" {
		shown = total
	}
	params := url.Values{}
	if typ != "" {
		params.Set("type", typ)
	}
	g := s.growing(q)
	rows, err := s.store.Backlog(r.Context(), userID(r), typ, g.window())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var games []int64
	for _, row := range rows {
		if row.Type == "game" {
			games = append(games, row.EntryID)
		}
	}
	on, err := s.store.OwnedOf(r.Context(), userID(r), games)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	owned := map[int64][]string{}
	for id, o := range on {
		owned[id] = store.Stores(o)
	}
	s.render(w, r, http.StatusOK, "backlog", "backlog", "backlog.title", backlogData{
		Owned: owned,
		Rows:  rows, Type: typ, Counts: counts, Total: total, Grow: s.grown(g, shown, "/backlog", params),
	})
}
