package web

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// filterTypes are the library filters that only make sense for some
// types, by query parameter. With types picked, the others are hidden
// (app.js) and ignored.
var filterTypes = map[string][]string{
	"finished":     {"movie", "show", "book", "comic", "game", "podcast", "live_event", "other"},
	"format":       {"movie", "show", "book", "comic", "podcast", "live_event", "other"},
	"platform":     {"game"},
	"hours_min":    {"game"},
	"completion":   {"game"},
	"city":         {"live_event"},
	"repeated":     {"movie", "show", "book", "comic", "game", "podcast", "live_event", "other"},
	"open_seasons": {"show"},
}

// filterFits reports whether the filter param applies to any of the
// types picked (to all, with none picked).
func filterFits(param string, picked []string) bool {
	picked = slices.DeleteFunc(slices.Clone(picked), func(t string) bool { return !inList(t, store.WorkTypes) })
	fits, ok := filterTypes[param]
	if !ok || len(picked) == 0 {
		return true
	}
	return slices.ContainsFunc(picked, func(t string) bool { return inList(t, fits) })
}

// forTypes is filterTypes[param] for a data-types attribute.
func forTypes(param string) string {
	return strings.Join(filterTypes[param], " ")
}

// libraryFilter reads the library's filters from the query string.
// Filters that don't fit the types picked are dropped, and so is the
// score range when only unscored entries are asked for.
func (s *server) libraryFilter(q url.Values) store.Filter {
	sort := q.Get("sort")
	if !inList(sort, store.Sorts) {
		sort = "score"
	}
	// Scores, dates and years read best newest/highest first; titles A–Z.
	desc := sort != "title"
	if d := q.Get("dir"); d == "asc" {
		desc = false
	} else if d == "desc" {
		desc = true
	}
	f := store.Filter{
		Types:        q["type"],
		Statuses:     q["status"],
		YearFrom:     formInt(q, "year_from"),
		YearTo:       formInt(q, "year_to"),
		FinishedFrom: formInt(q, "finished_from"),
		FinishedTo:   formInt(q, "finished_to"),
		ScoreMin:     formInt(q, "score_min"),
		ScoreMax:     formInt(q, "score_max"),
		Unscored:     q.Get("unscored") == "1",
		Format:       strings.TrimSpace(q.Get("format")),
		Platform:     strings.TrimSpace(q.Get("platform")),
		City:         strings.TrimSpace(q.Get("city")),
		HoursMin:     hoursMin(q.Get("hours_min")),
		Completion:   q.Get("completion"),
		TagID:        s.formID(q, "tag"),
		Recommender:  s.formID(q, "recommender"),
		Companion:    s.formID(q, "companion"),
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
	if !fits("format") {
		f.Format = ""
	}
	if !fits("platform") {
		f.Platform = ""
	}
	if !fits("hours_min") {
		f.HoursMin = 0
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
	if f.Unscored {
		f.ScoreMin, f.ScoreMax = 0, 0
	}
	return f
}

// viewParams are the library's query parameters a saved view keeps.
var viewParams = []string{"q", "type", "status", "year_from", "year_to", "finished_from", "finished_to",
	"score_min", "score_max", "unscored", "format", "platform", "city", "hours_min", "completion",
	"tag", "recommender", "companion", "notes", "repeated", "open_seasons", "sort", "dir"}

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
	if f.Desc != (f.Sort != "title") {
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
	rows, err := s.store.Library(ctx, u, f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The filter sheet's "Show N titles", as the filters change.
	if q.Get("count") == "1" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte(reqCtx(ctx).printer.N("library.show", len(rows)))) // #nosec G705 -- plain text from the catalog and a number
		return
	}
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
	active := s.activeFilters(r, q, people, tags)
	s.renderPage(w, r, http.StatusOK, "library", &page{Nav: "library", Title: "library.title", Form: q, Data: map[string]any{
		"Groups": groupRows(rows, f.Sort == "type"), "Count": len(rows), "Ranked": f.Sort == "score" && f.Desc,
		"Filter": f, "Types": store.WorkTypes, "Statuses": append(slices.Clone(store.Statuses), "backlog"), "People": people,
		"Tags": tags, "Formats": formats, "Platforms": platforms, "Cities": cities, "Completions": store.Completions,
		"Sorts": sortLinks(q, f), "Active": active, "Views": views, "Current": current, "Query": query,
	}})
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

// rowGroup is a run of library rows: all of them, or one type's.
type rowGroup struct {
	Type string // "" when not grouped
	Rows []store.Row
}

func groupRows(rows []store.Row, byType bool) []rowGroup {
	if !byType {
		return []rowGroup{{Rows: rows}}
	}
	var out []rowGroup
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].Type != r.Type {
			out = append(out, rowGroup{Type: r.Type})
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
		natural := so != "title"
		add(so, natural)
		if so == f.Sort && f.Desc != natural && so != "type" {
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
		if inList(t, store.WorkTypes) {
			out = append(out, activeFilter{p.T("type." + t), withoutValue("type", t)})
		}
	}
	for _, st := range q["status"] {
		switch {
		case st == "backlog":
			out = append(out, activeFilter{p.T("badge.backlog"), withoutValue("status", st)})
		case inList(st, store.Statuses):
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
	span("score.label", f.ScoreMin, f.ScoreMax, "score_min", "score_max")
	flag := func(on bool, label, key string) {
		if on {
			out = append(out, activeFilter{p.T(label), without(key)})
		}
	}
	flag(f.Unscored, "library.unscored_chip", "unscored")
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
	for _, x := range []struct{ val, key string }{{f.Format, "format"}, {f.Platform, "platform"}, {f.City, "city"}} {
		if x.val != "" {
			out = append(out, activeFilter{x.val, without(x.key)})
		}
	}
	if f.HoursMin > 0 {
		out = append(out, activeFilter{p.T("library.chip_hours", p.Number(f.HoursMin)), without("hours_min")})
	}
	if f.Completion != "" && inList(f.Completion, store.Completions) {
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
		var v *store.ValidationError
		if !errors.As(err, &v) {
			s.fail(w, r, err)
			return
		}
		s.render(w, r, http.StatusUnprocessableEntity, "message", "library", "views.title",
			map[string]any{"Message": v.Msg, "Back": "/library?" + query})
		return
	}
	seeOther(w, r, "/library?"+query)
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

// group splits rows (sorted by type) into one list per type.
type group struct {
	Type string
	Rows []store.Row
}

func groupByType(rows []store.Row) []group {
	var out []group
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].Type != r.Type {
			out = append(out, group{Type: r.Type})
		}
		out[len(out)-1].Rows = append(out[len(out)-1].Rows, r)
	}
	return out
}

func (s *server) year(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	year := s.today(r).Year()
	if v := r.PathValue("year"); v != "" {
		y, err := strconv.Atoi(v)
		if err != nil || y < 1000 || y > 2999 {
			s.notFound(w, r)
			return
		}
		year = y
	}
	rows, err := s.store.Year(ctx, u, year)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	years, err := s.store.Years(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !inInts(year, years) {
		years = append(years, year)
	}
	plays, err := s.store.YearPlays(ctx, u, year)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ranks, err := s.store.YearRanks(ctx, u, year)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	groups := groupByType(rows)
	q := r.URL.Query()
	sort := "score"
	if q.Get("sort") == "rank" {
		sort = "rank"
		sortByRank(groups, ranks)
	}
	// One type at a time, as on the backlog: a strip of the year's types
	// with their counts, keeping the tab of the one shown even if empty.
	typ := q.Get("type")
	if !inList(typ, store.WorkTypes) {
		typ = ""
	}
	link := func(year int, typ, sort string) string {
		v := url.Values{}
		if typ != "" {
			v.Set("type", typ)
		}
		if sort != "score" {
			v.Set("sort", sort)
		}
		if len(v) == 0 {
			return fmt.Sprintf("/year/%d", year)
		}
		return fmt.Sprintf("/year/%d?%s", year, v.Encode())
	}
	types := []yearTab{{URL: link(year, "", sort), Current: typ == "", N: len(rows)}}
	shown, count := groups, len(rows)
	if typ != "" {
		shown, count = nil, 0
	}
	for _, g := range groups {
		types = append(types, yearTab{Type: g.Type, URL: link(year, g.Type, sort), Current: g.Type == typ, N: len(g.Rows)})
		if g.Type == typ {
			shown, count = []group{g}, len(g.Rows)
		}
	}
	if typ != "" && count == 0 {
		i := 1
		for i < len(types) && slices.Index(store.WorkTypes, types[i].Type) < slices.Index(store.WorkTypes, typ) {
			i++
		}
		types = slices.Insert(types, i, yearTab{Type: typ, URL: link(year, typ, sort), Current: true})
	}
	yearLinks := make([]yearTab, len(years))
	for i, y := range years {
		yearLinks[i] = yearTab{URL: link(y, typ, sort), Current: y == year, N: y}
	}
	s.render(w, r, http.StatusOK, "year", "stats", "", map[string]any{
		"Year": year, "Groups": shown, "Years": yearLinks, "Count": count, "Plays": plays,
		"Ranks": ranks, "Sort": sort, "Types": types,
		"ByScore": link(year, typ, "score"), "ByRank": link(year, typ, "rank"),
	})
}

// yearTab is a tab of the year page's strips: a type (Type "" for all)
// or a year (N), with its link.
type yearTab struct {
	Type    string
	URL     string
	Current bool
	N       int
}

func inInts(v int, list []int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *server) backlog(w http.ResponseWriter, r *http.Request) {
	typ := r.URL.Query().Get("type")
	if !inList(typ, store.WorkTypes) {
		typ = ""
	}
	rows, err := s.store.Backlog(r.Context(), userID(r), typ, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	counts, err := s.store.BacklogCounts(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The strip lists the types with something waiting, and the one being
	// shown even once it's empty, so the page never loses its own tab.
	total, found := 0, typ == ""
	for _, c := range counts {
		total += c.Count
		found = found || c.Type == typ
	}
	if !found {
		counts = append(counts, store.TypeCount{Type: typ})
		slices.SortFunc(counts, func(a, b store.TypeCount) int {
			return cmp.Compare(slices.Index(store.WorkTypes, a.Type), slices.Index(store.WorkTypes, b.Type))
		})
	}
	s.render(w, r, http.StatusOK, "backlog", "backlog", "backlog.title", map[string]any{
		"Rows": rows, "Type": typ, "Counts": counts, "Total": total,
	})
}

func (s *server) people(w http.ResponseWriter, r *http.Request) {
	people, err := s.store.People(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "people", "more", "people.title", map[string]any{"People": people})
}

func (s *server) personAdd(w http.ResponseWriter, r *http.Request) {
	id, err := s.store.AddPerson(r.Context(), userID(r), r.PostForm.Get("name"))
	if err != nil {
		people, perr := s.store.People(r.Context(), userID(r))
		if perr != nil {
			s.fail(w, r, perr)
			return
		}
		s.formError(w, r, err, "people", &page{Nav: "more", Title: "people.title", Data: map[string]any{"People": people}})
		return
	}
	seeOther(w, r, s.personURL(id))
}

func (s *server) personURL(id int64) string { return "/people/" + s.IDs.Encode(id) }

func (s *server) personPage(r *http.Request, id int64) (*page, error) {
	ctx, u := r.Context(), userID(r)
	p, err := s.store.Person(ctx, u, id)
	if err != nil {
		return nil, err
	}
	rec, together, err := s.store.PersonEntries(ctx, u, id)
	if err != nil {
		return nil, err
	}
	people, err := s.store.People(ctx, u)
	if err != nil {
		return nil, err
	}
	// Average score of what they recommended, over scored entries.
	var sum, n int
	for _, row := range rec {
		if row.Score != 0 {
			sum += row.Score
			n++
		}
	}
	var avg float64
	if n > 0 {
		avg = float64(sum) / float64(n)
	}
	f := url.Values{}
	f.Set("name", p.Name)
	f.Set("notes", p.Notes)
	f.Set("aliases", strings.Join(p.Aliases, ", "))
	return &page{Nav: "more", Form: f, Data: map[string]any{
		"Person": p, "Recommended": rec, "Together": together, "Average": avg, "Scored": n, "People": people,
		"Editing": r.URL.Query().Get("edit") != "",
	}}, nil
}

func (s *server) person(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	p, err := s.personPage(r, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, http.StatusOK, "person", p)
}

func (s *server) personEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	f := r.PostForm
	err := s.store.UpdatePerson(r.Context(), userID(r), id, f.Get("name"), f.Get("notes"), splitList(f.Get("aliases")))
	if err != nil {
		p, perr := s.personPage(r, id)
		if perr != nil {
			s.fail(w, r, perr)
			return
		}
		p.Form = f
		p.Data["Editing"] = true
		s.formError(w, r, err, "person", p)
		return
	}
	seeOther(w, r, s.personURL(id))
}

// splitList splits a comma-separated field.
func splitList(s string) []string {
	var out []string
	for v := range strings.SplitSeq(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (s *server) personMerge(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	// Merge the chosen duplicate into this person.
	from := s.formID(r.PostForm, "from")
	if err := s.store.MergePeople(r.Context(), userID(r), id, from); err != nil {
		p, perr := s.personPage(r, id)
		if perr != nil {
			s.fail(w, r, perr)
			return
		}
		s.formError(w, r, err, "person", p)
		return
	}
	seeOther(w, r, s.personURL(id))
}

func (s *server) personDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	p, err := s.store.Person(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.confirm(w, r, "confirm.delete_person", p.Name, s.personURL(id))
}

func (s *server) personDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.TrashPerson(r.Context(), userID(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, "/people")
}

func (s *server) trash(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.Trash(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "trash", "more", "trash.title", map[string]any{"Items": items})
}

func (s *server) restore(w http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	if err := s.store.Restore(r.Context(), userID(r), f.Get("kind"), s.formID(f, "id")); err != nil {
		items, terr := s.store.Trash(r.Context(), userID(r))
		if terr != nil {
			s.fail(w, r, terr)
			return
		}
		s.formError(w, r, err, "trash", &page{Nav: "more", Title: "trash.title", Data: map[string]any{"Items": items}})
		return
	}
	seeOther(w, r, "/trash")
}

func (s *server) settings(w http.ResponseWriter, r *http.Request) {
	s.renderSettings(w, r, http.StatusOK, "", "")
}

// renderSettings draws the settings page, with a message ID and the
// field it's about when a form on it was refused.
func (s *server) renderSettings(w http.ResponseWriter, r *http.Request, code int, problem, field string) {
	type credit struct {
		provider.Status
		providerInfo
	}
	var status []credit
	for _, src := range s.Sources {
		st := credit{Status: provider.Status{Name: src.ID()}, providerInfo: providers[src.ID()]}
		if c, ok := src.(interface{ Status() provider.Status }); ok {
			st.BrokenUntil = c.Status().BrokenUntil
		}
		status = append(status, st)
	}
	if s.Wikidata != nil {
		status = append(status, credit{Status: s.Wikidata.Status(), providerInfo: providers["wikidata"]})
	}
	pr := reqCtx(r.Context()).printer
	slices.SortFunc(status, func(a, b credit) int {
		return strings.Compare(strings.ToLower(pr.T("provider."+a.Name)), strings.ToLower(pr.T("provider."+b.Name)))
	})
	steam, err := s.steamSettings(r.Context(), r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	remote, err := s.remoteSettings(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := &page{Nav: "more", Title: "settings.title", Field: field, Data: map[string]any{
		"Locales": i18n.Locales(), "Providers": status, "Steam": steam,
		"Remote": remote,
	}}
	if problem != "" {
		p.Error = reqCtx(r.Context()).printer.T(problem)
	}
	s.renderPage(w, r, code, "settings", p)
}

func (s *server) settingsSave(w http.ResponseWriter, r *http.Request) {
	locale := r.PostForm.Get("locale")
	if locale != "" && !i18n.Supported(locale) {
		locale = ""
	}
	if err := s.store.SetLocale(r.Context(), userID(r), locale); err != nil {
		s.fail(w, r, err)
		return
	}
	if r.PostForm.Has("theme") {
		if err := s.store.SetTheme(r.Context(), userID(r), r.PostForm.Get("theme")); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	seeOther(w, r, "/settings")
}
