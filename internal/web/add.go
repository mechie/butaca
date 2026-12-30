package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/sharelink"
	"github.com/mechie/butaca/internal/store"
)

// mainSource is the provider that covers each type best. When it isn't
// set up (no key), the add page says so: a search then finds only what
// another provider happens to cover (anime films on AniList, say).
var mainSource = map[string]string{
	"movie": "tmdb", "show": "tmdb", "game": "igdb", "comic": "comicvine",
	"podcast": "podcastindex", "board_game": "bgg",
}

// resultsPerPage is how many search results the add page shows at once.
const resultsPerPage = 5

// addTypeCookie keeps the type last searched, for the next time Add opens.
const addTypeCookie = "addtype"

// addForm is step one of adding something: what it is. With a type and
// a query it searches that type's provider; adding by hand is always
// there too. Step two is the log sheet (or nothing, for the backlog).
func (s *server) addForm(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	typ := q.Get("type")
	if !slices.Contains(store.WorkTypes, typ) {
		typ = ""
	}
	query := strings.TrimSpace(q.Get("q"))
	if typ != "" {
		http.SetCookie(w, &http.Cookie{Name: addTypeCookie, Value: typ, Path: "/add", MaxAge: 365 * 24 * 3600,
			HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	} else if c, err := r.Cookie(addTypeCookie); err == nil && query == "" && slices.Contains(store.WorkTypes, c.Value) {
		typ = c.Value
	}
	form := url.Values{"type": {typ}, "title": {query}, "q": {query}}
	found := s.search(r, typ, query, q["src"], searchFirstWait)
	if main := mainSource[typ]; main != "" && s.source(main) == nil && found.Problem != "add.no_results" {
		// The line that says the main source is missing says it all.
		found.Problem, found.Failed = "", nil
	}
	local, err := s.store.Similar(r.Context(), userID(r), typ, query, 8)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	shared := sharelink.Find(q.Get("shared"), "")
	results := found.Results
	if shared == "" {
		// What's already listed under "In your library" isn't repeated.
		results = slices.DeleteFunc(slices.Clone(results), func(res result) bool {
			return slices.ContainsFunc(local, func(e store.Entry) bool { return e.ID == res.EntryID })
		})
	}
	data := addData{Types: store.WorkTypes, Sources: s.sourcesFor(typ), Choices: s.searchChoices(typ, found.picked()), Problem: found.Problem,
		Failed: found.Failed, Pending: found.Pending, Again: searchAgainURL(r), Genres: customGenres(r, nil)}
	// A phone screen's worth of results at a time. Searches are cached,
	// so another page costs no request.
	pageNo := max(formInt(q, "page"), 1)
	from := min((pageNo-1)*resultsPerPage, len(results))
	medals, err := s.store.Medals(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data.Medals = medals.Entries
	data.Results = slices.Clone(results[from:min(from+resultsPerPage, len(results))])
	for i, res := range data.Results {
		id, _ := strconv.ParseInt(res.ID, 10, 64)
		data.Results[i].Medal = medals.Entries[res.EntryID] || res.Source == "igdb" && medals.IGDB[id]
	}
	pageURL := func(n int) string {
		v := url.Values{"type": {typ}, "q": {query}}
		for _, src := range found.Sources {
			v.Add("src", src.ID())
		}
		if shared != "" {
			v.Set("shared", shared)
		}
		if n > 1 {
			v.Set("page", strconv.Itoa(n))
		}
		return "/add?" + v.Encode()
	}
	if from > 0 {
		data.Previous = pageURL(pageNo - 1)
	}
	if from+resultsPerPage < len(results) {
		data.Next = pageURL(pageNo + 1)
	}
	data.Total, data.From, data.To = len(results), from+1, min(from+resultsPerPage, len(results))
	var searched []string
	for _, src := range found.Sources {
		searched = append(searched, reqCtx(r.Context()).printer.T("provider."+src.ID()))
	}
	data.Searched = strings.Join(searched, ", ")
	data.Local = local
	data.Similar = local[:min(len(local), 3)]
	// Share mode (see share.go): keep the link and ask who recommended it.
	if shared != "" {
		form.Set("shared", shared)
		for _, k := range []string{"people", "free_text", "note"} {
			form.Set(k, q.Get(k)) // filled in already, when saving the share failed
		}
		names, err := s.store.PeopleChoices(r.Context(), userID(r))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		data.People = names
	}
	s.renderPage(w, r, http.StatusOK, "add", &page{Nav: "add", Title: "add.title", Form: form, Data: &data})
}

// addData is the Add page: a search's choices and results, and the
// by-hand form. Problem is a message ID; Manual opens the by-hand form.
type addData struct {
	Types           []string
	Sources         []provider.Source
	Choices         searchChoices
	Problem, Again  string
	Failed, Pending []string
	Results         []result
	Previous, Next  string      // the pages of results around this one
	Genres          genrePicker // the by-hand form's
	Total, From, To int
	Searched        string
	Local, Similar  []store.Entry
	Medals          map[int64]bool      // the entries taken to 100%
	People          store.PeopleChoices // when adding a shared link
	Manual          bool
}

// addLocalData is what Add finds in the library while a title is typed.
type addLocalData struct {
	Local, Similar []store.Entry
	Medals         map[int64]bool // the entries taken to 100%
}

// Where the add form sends you next.
const (
	afterBacklog = "backlog"
	afterStart   = "start"
	afterDone    = "done"
	afterNothing = "none"
)

func (s *server) add(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	f := r.PostForm
	data := &addData{Types: store.WorkTypes, Manual: true, Choices: s.searchChoices(f.Get("type"), nil), Genres: customGenres(r, f["genre"])}
	p := &page{Nav: "add", Title: "add.title", Data: data}
	if f.Get("shared") != "" {
		names, err := s.store.PeopleChoices(ctx, u)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		data.People = names
	}
	release, err := formDate(f, "release")
	if err != nil {
		s.formError(w, r, err, "add", p)
		return
	}
	then := f.Get("then")
	n := store.NewEntry{
		Type: f.Get("type"), Title: f.Get("title"), OriginalTitle: f.Get("original_title"),
		ReleaseDate: release, Seasons: formInt(f, "seasons"), Backlog: then == afterBacklog, Genres: f["genre"],
		ExternalIDs: sharedExternalIDs(f.Get("shared")),
	}
	var id int64
	err = s.shared.Together(ctx, func(ctx context.Context) (err error) {
		if id, err = s.store.AddEntry(ctx, u, n); err != nil {
			return err
		}
		return s.addRecommender(r.WithContext(ctx), id)
	})
	if err != nil {
		if similar, e := s.store.Similar(ctx, u, n.Type, n.Title, 3); e == nil {
			data.Similar = similar
		}
		s.formError(w, r, err, "add", p)
		return
	}
	if then == afterStart || then == afterDone {
		seeOther(w, r, s.sheetURL(id, then, nil))
		return
	}
	seeOther(w, r, s.entryURL(id))
}

// sheetURL is the sheet that then (afterStart or afterDone) opens on an
// entry: starting a pass, or logging one finished. q carries what's
// already known, such as a season or Steam's hours.
func (s *server) sheetURL(entryID int64, then string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	sheet := "/start"
	if then == afterDone {
		sheet = "/log"
		q.Set("status", "done")
	}
	if len(q) == 0 {
		return s.entryURL(entryID) + sheet
	}
	return s.entryURL(entryID) + sheet + "?" + q.Encode()
}

// addLocal is what Add finds in the library while a title is typed, as
// regions for app.js to put in place: the search's "In your library"
// and the by-hand form's "Similar in your library". It asks no provider.
func (s *server) addLocal(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	typ := q.Get("type")
	if !slices.Contains(store.WorkTypes, typ) {
		typ = ""
	}
	local, err := s.store.Similar(r.Context(), userID(r), typ, q.Get("q"), 8)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	similar := local
	if len(similar) > 3 {
		similar = similar[:3]
	}
	medals, err := s.store.Medals(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "add_local", "add", "add.title", addLocalData{Local: local, Similar: similar, Medals: medals.Entries})
}
