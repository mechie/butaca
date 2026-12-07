package web

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/sharelink"
	"github.com/mechie/butaca/internal/store"
)

func (s *server) home(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	typ := r.URL.Query().Get("type")
	if !slices.Contains(store.WorkTypes, typ) {
		typ = ""
	}
	types, err := s.store.HomeTypes(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// As on the backlog, the type shown keeps its tab even once empty.
	if typ != "" && !slices.Contains(types, typ) {
		types = append(types, typ)
		slices.SortFunc(types, func(a, b string) int {
			return cmp.Compare(slices.Index(store.WorkTypes, a), slices.Index(store.WorkTypes, b))
		})
	}
	inProgress, err := s.store.InProgress(ctx, u, typ)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// On All, In progress shows two rows of covers and links to the rest;
	// a type shows all of its own.
	more := 0
	if typ == "" && len(inProgress) > 6 {
		more = len(inProgress)
		inProgress = inProgress[:6]
	}
	upNext, err := s.store.Backlog(ctx, u, typ, 3)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	recent, err := s.store.Recent(ctx, u, typ, 6)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	matches, err := s.store.MatchCounts(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rateFilter := store.RateFilter{Type: typ, Unscored: true}
	unscored, err := s.store.RateQueue(ctx, u, rateFilter)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "home", "home", "", map[string]any{
		"Type": typ, "Types": types,
		"InProgress": inProgress, "AllInProgress": more, "UpNext": upNext, "Recent": recent, "ToReview": matches[store.MatchReview],
		"Unscored": unscored.Total, "RateURL": rateURL(rateFilter, "", ""),
	})
}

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
		// #nosec G124 -- a UI preference, not a credential; TLS ends at the tailnet proxy
		http.SetCookie(w, &http.Cookie{Name: addTypeCookie, Value: typ, Path: "/add", MaxAge: 365 * 24 * 3600,
			HttpOnly: true, SameSite: http.SameSiteStrictMode})
	} else if c, err := r.Cookie(addTypeCookie); err == nil && query == "" && slices.Contains(store.WorkTypes, c.Value) {
		typ = c.Value
	}
	form := url.Values{"type": {typ}, "title": {query}, "q": {query}}
	found := s.search(r, typ, query, q["src"])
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
	data := map[string]any{"Types": store.WorkTypes, "Sources": s.sourcesFor(typ), "Choices": s.searchChoices(typ, found.picked()), "Problem": found.Problem,
		"Failed": found.Failed, "Pending": found.Pending, "Again": searchAgainURL(r), "Pictures": s.Covers != nil}
	// A phone screen's worth of results at a time. Searches are cached,
	// so another page costs no request.
	pageNo := max(formInt(q, "page"), 1)
	from := min((pageNo-1)*resultsPerPage, len(results))
	data["Results"] = results[from:min(from+resultsPerPage, len(results))]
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
		data["Previous"] = pageURL(pageNo - 1)
	}
	if from+resultsPerPage < len(results) {
		data["Next"] = pageURL(pageNo + 1)
	}
	data["Total"], data["From"], data["To"] = len(results), from+1, min(from+resultsPerPage, len(results))
	var searched []string
	for _, src := range found.Sources {
		searched = append(searched, reqCtx(r.Context()).printer.T("provider."+src.ID()))
	}
	data["Searched"] = strings.Join(searched, ", ")
	data["Local"] = local
	data["Similar"] = local[:min(len(local), 3)]
	// Share mode (see share.go): keep the link and ask who recommended it.
	if shared != "" {
		form.Set("shared", shared)
		names, err := s.store.PeopleChoices(r.Context(), userID(r))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		data["People"] = names
	}
	s.renderPage(w, r, http.StatusOK, "add", &page{Nav: "add", Title: "add.title", Form: form, Data: data})
}

// cover serves a cover the user may see; any other name is not found, so
// covers can't be walked to learn what other users have.
func (s *server) cover(w http.ResponseWriter, r *http.Request) {
	if s.Covers == nil {
		s.notFound(w, r)
		return
	}
	ok, err := s.store.CoverVisible(r.Context(), userID(r), covers.CoverOf(r.PathValue("name")))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	s.Covers.ServeHTTP(w, r)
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
	p := &page{Nav: "add", Title: "add.title", Data: map[string]any{"Types": store.WorkTypes, "Manual": true,
		"Choices": s.searchChoices(f.Get("type"), nil)}}
	release, err := formDate(f, "release")
	if err != nil {
		s.formError(w, r, err, "add", p)
		return
	}
	then := f.Get("then")
	n := store.NewEntry{
		Type: f.Get("type"), Title: f.Get("title"), OriginalTitle: f.Get("original_title"),
		ReleaseDate: release, Seasons: formInt(f, "seasons"), Backlog: then == afterBacklog,
		ExternalIDs: sharedExternalIDs(f.Get("shared")),
	}
	id, err := s.store.AddEntry(ctx, u, n)
	if err != nil {
		if similar, e := s.store.Similar(ctx, u, n.Type, n.Title, 3); e == nil {
			p.Data["Similar"] = similar
		}
		s.formError(w, r, err, "add", p)
		return
	}
	if err := s.addRecommender(r, id); err != nil {
		s.fail(w, r, err)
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
	s.render(w, r, http.StatusOK, "add_local", "add", "add.title", map[string]any{"Local": local, "Similar": similar})
}

func (s *server) entry(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	passes, err := s.store.Passes(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	activity, err := s.store.Activities(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	recs, err := s.store.Recommendations(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tags, err := s.store.EntryTags(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	names, err := s.store.PeopleChoices(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	seasons := seasonsOf(e.Seasons, passes, fuzzy.DayOf(s.today(r)))
	row, err := s.store.Row(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The top actions act on the current pass: the newest in progress,
	// else the newest paused (passes come newest first). Finished says
	// whether starting now would be a repeat.
	var active *store.Pass
	activeCount, finished := 0, false
	for i := range passes {
		switch passes[i].Status {
		case "in_progress", "paused":
			activeCount++
			if active == nil || active.Status == "paused" && passes[i].Status == "in_progress" {
				active = &passes[i]
			}
		case "done":
			finished = true
		}
	}
	var plays []store.Play
	if e.Work.Type == "board_game" {
		if plays, err = s.store.Plays(ctx, u, id); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	shown := plays
	if r.URL.Query().Get("plays") != "all" && len(shown) > playsShown {
		shown = shown[:playsShown]
	}
	playStats := statsOf(plays)
	var source *sourceLink
	if l, ok := sourceFor(e.Work); ok {
		source = &l
	}
	description, err := s.describe(r, e)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	collections, err := s.store.WorkCollections(ctx, u, e.Work.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	walking := false
	if s.Refresh != nil && e.Work.Type == "show" && !e.Work.IsCustom {
		if walking, err = s.Refresh.Walking(ctx, e.Work.ID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	mine, err := s.store.Collections(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var refreshFrom string
	var fetched fuzzy.Date
	if src := s.refreshSource(e.Work); src != nil {
		refreshFrom = src.ID()
		at, err := s.store.EntryFetched(ctx, u, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !at.IsZero() {
			fetched = fuzzy.DayOf(at)
		}
	}
	s.render(w, r, http.StatusOK, "entry", "", "", map[string]any{
		"RefreshFrom": refreshFrom, "Fetched": fetched,
		"Collections": collections, "MyCollections": mine,
		"Entry": e, "Passes": passes, "Activity": activity, "Recommendations": recs, "Tags": tags,
		"Seasons": seasons, "Whole": wholeShowOf(passes), "Walking": walking, "People": names, "Row": row,
		"Plays": shown, "PlayStats": playStats, "Outcomes": store.Outcomes, "Players": playersOf(plays), "Source": source, "AlsoOn": alsoOn(e.Work),
		"Description": description, "LongDescription": longText(description), "Active": active, "ActiveCount": activeCount, "Finished": finished,
	})
}

// playsShown is how many of a board game's plays its page lists before
// "All N plays".
const playsShown = 3

type season struct {
	store.Work
	Pass      *store.Pass // the latest on it
	Score     int         // the latest scored pass's
	Rewatches int         // watches after the first
	Announced bool        // not out yet, and not started
	Removable bool
}

// Watching says the season's latest pass is one to mark done: under way
// or paused, and not still coming out.
func (s season) Watching() bool {
	return s.Pass != nil && (s.Pass.Status == "in_progress" || s.Pass.Status == "paused") && !s.Pass.Ongoing
}

// seasonsOf sums up each season's passes (newest first, as the store
// lists them). The earliest, when marked as a repeat, stands for a watch
// before it that isn't recorded.
func seasonsOf(works []store.Work, passes []store.Pass, today fuzzy.Date) []season {
	seasons := make([]season, 0, len(works))
	for _, w := range works {
		se := season{Work: w}
		watches := 0
		var first *store.Pass
		for i := range passes {
			p := &passes[i]
			if p.SeasonID != w.ID {
				continue
			}
			if se.Pass == nil {
				se.Pass = p
			}
			if se.Score == 0 {
				se.Score = p.Score
			}
			if p.Status != "dropped" {
				watches++
			}
			first = p
		}
		if first != nil && first.IsRepeat {
			watches++
		}
		se.Rewatches = max(watches-1, 0)
		se.Announced = se.Pass == nil && (w.Unreleased || today.Before(w.ReleaseDate))
		seasons = append(seasons, se)
	}
	if n := len(seasons); n > 0 {
		last := &seasons[n-1]
		last.Removable = last.IsCustom && last.Pass == nil
	}
	return seasons
}

// nextSeason is the season the log sheet starts on: the first one out
// and not started, unless the show has only ever been watched whole
// (0, the whole show).
func nextSeason(seasons []season, passes []store.Pass) int64 {
	whole := len(passes) > 0
	for _, p := range passes {
		whole = whole && p.SeasonID == 0
	}
	if whole {
		return 0
	}
	for _, se := range seasons {
		if se.Pass == nil && !se.Announced {
			return se.ID
		}
	}
	return 0
}

type playStats struct {
	Plays, Won, Decided int
	With                string // who it's most played with
}

func statsOf(plays []store.Play) playStats {
	st := playStats{Plays: len(plays)}
	times := map[string]int{}
	for _, p := range plays {
		if p.Outcome != "unfinished" {
			st.Decided++
			if p.Won() {
				st.Won++
			}
		}
		for _, pl := range p.Players {
			if !pl.Self {
				times[pl.Name]++
			}
		}
	}
	best := 0
	for name, n := range times {
		if n > best || n == best && name < st.With {
			st.With, best = name, n
		}
	}
	return st
}

// coPlayer is someone a board game was played with, offered as a row
// of the play sheet; Last says they played the latest play.
type coPlayer struct {
	ID   int64
	Name string
	Last bool
}

// playersOf lists who a game was played with, most often first.
func playersOf(plays []store.Play) []coPlayer {
	times := map[int64]int{}
	var out []coPlayer
	for i, p := range plays {
		for _, pl := range p.Players {
			if pl.Self {
				continue
			}
			if times[pl.PersonID] == 0 {
				out = append(out, coPlayer{ID: pl.PersonID, Name: pl.Name, Last: i == 0})
			}
			times[pl.PersonID]++
		}
	}
	slices.SortStableFunc(out, func(a, b coPlayer) int { return times[b.ID] - times[a.ID] })
	return out
}

func (s *server) entryEditForm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := url.Values{}
	// A provider work's title is read-only (saving ignores it), so it
	// shows in the viewer's language; a custom work has only its own.
	f.Set("title", e.Work.Title)
	if !e.Work.IsCustom {
		f.Set("title", e.Work.Shown())
	}
	f.Set("original_title", e.Work.OriginalTitle)
	f.Set("notes", e.Notes)
	f.Set("type", e.Work.Type)
	if e.Score != 0 {
		f.Set("score", strconv.Itoa(e.Score))
	}
	dateForm(f, "release", e.Work.ReleaseDate)
	s.renderPage(w, r, http.StatusOK, "entry_edit", &page{Title: "entry.edit", Form: f, Data: map[string]any{"Entry": e, "Types": store.WorkTypes, "Images": s.Covers != nil}})
}

func (s *server) entryEdit(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := r.PostForm
	p := &page{Title: "entry.edit", Data: map[string]any{"Entry": e, "Types": store.WorkTypes, "Images": s.Covers != nil}}
	release, err := formDate(f, "release")
	if err != nil {
		s.formError(w, r, err, "entry_edit", p)
		return
	}
	var img imageChange
	if e.Work.IsCustom && s.Covers != nil {
		if img, err = imageForm(r); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	cover, err := s.saveImage(img, covers.SaveFramed)
	if err != nil {
		s.formError(w, r, err, "entry_edit", p)
		return
	}
	requeued, err := s.store.UpdateEntry(ctx, u, id, store.EntryEdit{
		Title: f.Get("title"), OriginalTitle: f.Get("original_title"), ReleaseDate: release,
		Notes: f.Get("notes"), Score: formInt(f, "score"), Type: f.Get("type"),
	})
	if err != nil {
		s.dropImage(cover)
		s.formError(w, r, err, "entry_edit", p)
		return
	}
	if !img.none() {
		old, err := s.store.SetCustomCover(ctx, u, id, cover)
		if err != nil {
			s.dropImage(cover)
			s.fail(w, r, err)
			return
		}
		s.dropImage(old)
	}
	if requeued != nil && s.Matcher != nil {
		// A failure leaves it pending: the review page's button queues it.
		if err := s.Matcher.QueueMatches(ctx, u, []store.QueuedMatch{*requeued}); err != nil {
			s.Log.Error("queueing a retyped work's match", "match", requeued.ID, "err", err)
		}
	}
	seeOther(w, r, s.entryURL(id))
}

func (s *server) entryURL(id int64) string { return "/entries/" + s.IDs.Encode(id) }

// confirm renders a confirmation page whose button posts to the same URL.
func (s *server) confirm(w http.ResponseWriter, r *http.Request, msg, label, back string) {
	gone := ""
	if r.URL.Path == back+"/delete" {
		gone = back // the page itself goes
	}
	s.render(w, r, http.StatusOK, "confirm", "", "confirm.title", map[string]any{
		"Message": msg, "Label": label, "Action": r.URL.Path, "Back": back, "Gone": gone,
	})
}

func (s *server) entryDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.confirm(w, r, "confirm.delete_entry", e.Work.Shown(), s.entryURL(id))
}

func (s *server) entryDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.TrashEntry(r.Context(), userID(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, "/library")
}

func (s *server) entryBacklog(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.SetBacklog(r.Context(), userID(r), id, r.PostFormValue("on") == "1"); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

func (s *server) entryMove(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	var err error
	if r.PostFormValue("before") != "" {
		// A drag and drop (app.js): above that entry.
		err = s.store.PlaceBacklog(r.Context(), userID(r), id, s.formID(r.PostForm, "before"))
	} else {
		// Up and down step over the rows the page shows: one type's, or all.
		typ := r.PostFormValue("type")
		if !slices.Contains(store.WorkTypes, typ) {
			typ = ""
		}
		err = s.withUndo(w, r, id, "toast.moved", func() error {
			return s.store.MoveBacklog(r.Context(), userID(r), id, typ, r.PostFormValue("move"))
		})
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.PostFormValue("js") == "1" {
		// app.js has already moved the row; no page to draw.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	redirect(w, r, "/backlog")
}

func (s *server) entryScore(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.SetEntryScore(r.Context(), userID(r), id, formInt(r.PostForm, "score")); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

func (s *server) entryAddSeason(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.AddSeason(r.Context(), userID(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

func (s *server) entryRemoveSeason(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	season, ok2 := s.pathID(r, "season")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	if err := s.store.RemoveSeason(r.Context(), userID(r), id, season); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

func (s *server) passPage(r *http.Request, e store.Entry, title string) (*page, error) {
	ctx, u := r.Context(), userID(r)
	names, err := s.store.PeopleChoices(ctx, u)
	if err != nil {
		return nil, err
	}
	formats, err := s.store.FormatsOf(ctx, u, e.Work.Type)
	if err != nil {
		return nil, err
	}
	platforms, err := s.store.Platforms(ctx, u)
	if err != nil {
		return nil, err
	}
	cities, err := s.store.Cities(ctx, u)
	if err != nil {
		return nil, err
	}
	return &page{Title: title, Data: map[string]any{
		"Cities": cities,
		"Entry":  e, "Statuses": store.Statuses, "Completions": store.Completions,
		"People": names, "Formats": suggestions(defaultFormats[e.Work.Type], formats),
		"Platforms": platforms,
	}}, nil
}

// logPage is the page of the sheet that logs a new pass, or starts one.
func (s *server) logPage(r *http.Request, e store.Entry, start bool) (*page, error) {
	title := "log.title"
	if start {
		title = "action.start"
	}
	p, err := s.passPage(r, e, title)
	if err == nil {
		p.Data["Start"] = start
		p.Data["Back"] = queryBack(r, "")
		if b := r.PostFormValue("back"); localPath(b) {
			p.Data["Back"] = b
		}
	}
	return p, err
}

// defaultFormats are offered on the log sheet before the user has typed
// any; they are stored as typed.
var defaultFormats = map[string][]string{
	"book":       {"print", "ebook", "audio"},
	"comic":      {"print", "digital"},
	"movie":      {"cinema", "streaming", "tv", "disc"},
	"show":       {"streaming", "tv", "disc"},
	"live_event": {"theatre", "concert", "festival"},
}

// knownFormat says whether f is one of defaultFormats, which have names
// in the catalogs (format.*); others show as typed.
func knownFormat(f string) bool {
	for _, fs := range defaultFormats {
		if slices.Contains(fs, f) {
			return true
		}
	}
	return false
}

func suggestions(defaults, used []string) []string {
	out := append([]string{}, defaults...)
	for _, u := range used {
		if !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

func (s *server) logForm(w http.ResponseWriter, r *http.Request)   { s.logSheet(w, r, false) }
func (s *server) startForm(w http.ResponseWriter, r *http.Request) { s.logSheet(w, r, true) }

// logSheet is the sheet that logs a new pass, or just the part of it
// that starting one needs. A live event is never started: it's logged,
// on one date.
func (s *server) logSheet(w http.ResponseWriter, r *http.Request, start bool) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	live := e.Work.Type == "live_event"
	start = start && !live
	p, err := s.logPage(r, e, start)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Defaults: today (or a date known elsewhere, such as the Steam
	// inbox's last played), as a start or a finish depending on why the
	// sheet was opened.
	f := url.Values{}
	status := r.URL.Query().Get("status")
	switch {
	case live:
		status = "done"
	case start || !slices.Contains(store.Statuses, status):
		status = "in_progress"
	}
	f.Set("status", status)
	// Hours and platform known elsewhere (the Steam inbox) come in the query.
	if h, err := strconv.ParseFloat(r.URL.Query().Get("hours"), 64); err == nil && h > 0 && h < 1e6 {
		f.Set("hours", reqCtx(r.Context()).printer.Number(h))
	}
	if p := strings.TrimSpace(r.URL.Query().Get("platform")); p != "" && len(p) <= 40 {
		f.Set("platform", p)
	}
	date := "started"
	if status == "done" || status == "dropped" {
		date = "finished"
	}
	today := fuzzy.DayOf(s.today(r))
	d, err := fuzzy.Parse(r.URL.Query().Get("date"))
	if err != nil || d == "" || today.Before(d) {
		d = today
	}
	if d == today {
		f.Set(date+"_today", "1")
	}
	dateForm(f, date, d)
	if season := r.URL.Query().Get("season"); season != "" {
		f.Set("season", season)
	} else if len(e.Seasons) == 1 {
		f.Set("season", s.IDs.Encode(e.Seasons[0].ID))
	} else if len(e.Seasons) > 0 {
		passes, err := s.store.Passes(r.Context(), userID(r), id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if next := nextSeason(seasonsOf(e.Seasons, passes, fuzzy.DayOf(s.today(r))), passes); next != 0 {
			f.Set("season", s.IDs.Encode(next))
		}
	}
	p.Form = f
	if err := s.previousPass(r, p, id, s.formID(f, "season"), 0, ""); err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, http.StatusOK, "pass_form", p)
}

// previousPass puts the pass before this one (passID, 0 for a new one)
// on the log sheet's page as Previous: the sheet names it rather than
// asking whether this is a repeat.
func (s *server) previousPass(r *http.Request, p *page, entryID, seasonID, passID int64, date fuzzy.Date) error {
	prev, ok, err := s.store.PreviousPass(r.Context(), userID(r), entryID, seasonID, passID, date)
	if ok {
		p.Data["Previous"] = prev
	}
	return err
}

// passInput reads the log sheet. A date's Today switch only fills and
// greys its picker: what the picker shows is what's saved.
func (s *server) passInput(f url.Values) (store.PassInput, error) {
	started, err := formDate(f, "started")
	if err != nil {
		return store.PassInput{}, err
	}
	finished, err := formDate(f, "finished")
	if err != nil {
		return store.PassInput{}, err
	}
	hours, err := formHours(f, "hours")
	if err != nil {
		return store.PassInput{}, err
	}
	return store.PassInput{
		SeasonID: s.formID(f, "season"), Status: f.Get("status"), Ongoing: f.Get("ongoing") == "1",
		Started: started, Finished: finished, Score: formInt(f, "score"), Notes: f.Get("notes"),
		Format: formFormat(f), Platform: f.Get("platform"), Completion: f.Get("completion"),
		Hours: hours, Progress: f.Get("progress"), IsRepeat: f.Get("is_repeat") == "1",
		Venue: f.Get("venue"), City: f.Get("city"), Performers: f.Get("performers"),
		Companions: store.SplitNames(f.Get("companions")),
	}, nil
}

// formFormat is the format picked from the chips, or a new one typed
// beside them.
func formFormat(f url.Values) string {
	if v := strings.TrimSpace(f.Get("format_new")); v != "" {
		return v
	}
	return f.Get("format")
}

func (s *server) log(w http.ResponseWriter, r *http.Request)   { s.logPass(w, r, false) }
func (s *server) start(w http.ResponseWriter, r *http.Request) { s.logPass(w, r, true) }

func (s *server) logPass(w http.ResponseWriter, r *http.Request, start bool) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	start = start && e.Work.Type != "live_event"
	p, err := s.logPage(r, e, start)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if start {
		r.PostForm.Set("status", "in_progress")
	}
	in, err := s.passInput(r.PostForm)
	if err == nil {
		_, err = s.store.AddPass(ctx, u, id, in)
	}
	if err == nil && strings.TrimSpace(r.PostForm.Get("recommender")) != "" {
		err = s.store.AddRecommendation(ctx, u, id, r.PostForm.Get("recommender"), "", "", "")
	}
	if err != nil {
		if perr := s.previousPass(r, p, id, in.SeasonID, 0, ""); perr != nil {
			s.fail(w, r, perr)
			return
		}
		s.formError(w, r, err, "pass_form", p)
		return
	}
	redirect(w, r, s.entryURL(id))
}

func (s *server) passEditForm(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ps, err := s.store.Pass(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.store.Entry(ctx, u, ps.EntryID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p, err := s.passPage(r, e, "pass.edit")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := url.Values{}
	f.Set("status", ps.Status)
	if ps.Ongoing {
		f.Set("ongoing", "1")
	}
	if ps.IsRepeat {
		f.Set("is_repeat", "1")
	}
	if ps.SeasonID != 0 {
		f.Set("season", s.IDs.Encode(ps.SeasonID))
	}
	dateForm(f, "started", ps.Started)
	dateForm(f, "finished", ps.Finished)
	if ps.Score != 0 {
		f.Set("score", strconv.Itoa(ps.Score))
	}
	if ps.Hours != 0 {
		f.Set("hours", reqCtx(ctx).printer.Number(ps.Hours))
	}
	for k, v := range map[string]string{"notes": ps.Notes, "format": ps.Format, "platform": ps.Platform,
		"completion": ps.Completion, "progress": ps.Progress, "venue": ps.Venue, "city": ps.City, "performers": ps.Performers} {
		f.Set(k, v)
	}
	var names []string
	for _, c := range ps.Companions {
		names = append(names, c.Name)
	}
	f.Set("companions", strings.Join(names, ", "))
	p.Form = f
	p.Data["Pass"] = ps
	key := store.PassInput{Started: ps.Started, Finished: ps.Finished}
	if err := s.previousPass(r, p, ps.EntryID, ps.SeasonID, ps.ID, key.Key()); err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, http.StatusOK, "pass_form", p)
}

func (s *server) passEdit(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ps, err := s.store.Pass(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.store.Entry(ctx, u, ps.EntryID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p, err := s.passPage(r, e, "pass.edit")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Data["Pass"] = ps
	in, err := s.passInput(r.PostForm)
	if err == nil {
		err = s.store.UpdatePass(ctx, u, id, in)
	}
	if err != nil {
		if perr := s.previousPass(r, p, ps.EntryID, in.SeasonID, id, in.Key()); perr != nil {
			s.fail(w, r, perr)
			return
		}
		s.formError(w, r, err, "pass_form", p)
		return
	}
	seeOther(w, r, s.entryURL(ps.EntryID))
}

func (s *server) passDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ps, err := s.store.Pass(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := s.store.Entry(r.Context(), userID(r), ps.EntryID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.confirm(w, r, "confirm.delete_pass", e.Work.Shown(), s.entryURL(e.ID))
}

func (s *server) passDelete(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ps, err := s.store.Pass(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.TrashPass(ctx, u, id); err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, s.entryURL(ps.EntryID))
}

// finishForm is the done sheet: when it ended, a few optional details
// and a score. JavaScript shows it over the page it was opened from.
func (s *server) finishForm(w http.ResponseWriter, r *http.Request) {
	p, ps, err := s.finishPage(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := url.Values{}
	f.Set("finished", string(fuzzy.DayOf(s.today(r))))
	if ps.Hours != 0 {
		f.Set("hours", reqCtx(r.Context()).printer.Number(ps.Hours))
	}
	f.Set("completion", ps.Completion)
	f.Set("format", ps.Format)
	f.Set("notes", ps.Notes)
	p.Form = f
	s.renderPage(w, r, http.StatusOK, "finish", p)
}

// finishPage is the done sheet's page for the pass in the path, with its
// form left to fill.
func (s *server) finishPage(r *http.Request) (*page, store.Pass, error) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		return nil, store.Pass{}, store.ErrNotFound
	}
	ps, err := s.store.Pass(ctx, u, id)
	if err != nil {
		return nil, ps, err
	}
	e, err := s.store.Entry(ctx, u, ps.EntryID)
	if err != nil {
		return nil, ps, err
	}
	names, err := s.store.PeopleChoices(ctx, u)
	if err != nil {
		return nil, ps, err
	}
	var formats []string
	if ps.Format != "" {
		formats = []string{ps.Format}
	}
	back := queryBack(r, "")
	if b := r.PostFormValue("back"); localPath(b) {
		back = b
	}
	return &page{Data: map[string]any{
		"Pass": ps, "Entry": e, "Back": back, "People": names,
		"Completions": store.Completions, "Formats": suggestions(defaultFormats["book"], formats),
	}}, ps, nil
}

func (s *server) finish(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	p, ps, err := s.finishPage(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := r.PostForm
	in := store.Finish{
		Finished:   fuzzy.MonthOf(s.today(r)),
		Score:      formInt(f, "score"),
		Completion: f.Get("completion"),
		Format:     strings.TrimSpace(f.Get("format")),
		Companions: store.SplitNames(f.Get("with")),
	}
	if f.Has("notes") {
		notes := f.Get("notes")
		in.Notes = &notes
	}
	d, err := fuzzy.Parse(f.Get("finished"))
	if err != nil {
		err = &store.ValidationError{Field: "finished", Msg: "error.date"}
	} else if d != "" {
		in.Finished = d
	}
	if err == nil {
		in.Hours, err = formHours(f, "hours")
	}
	if err == nil {
		err = s.withUndo(w, r, ps.EntryID, "toast.done", func() error { return s.store.FinishPass(ctx, u, ps.ID, in) })
	}
	if err != nil {
		p.Form = f
		s.formError(w, r, err, "finish", p)
		return
	}
	redirect(w, r, "/")
}

func (s *server) passStatus(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.SetPassStatus(ctx, u, id, r.PostFormValue("status")); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, "/")
}

// entryStill records "still on it this year" as an activity row.
func (s *server) entryStill(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	year := fuzzy.Date(strconv.Itoa(s.today(r).Year()))
	if err := s.store.AddActivity(r.Context(), userID(r), id, year, "", true); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, "/")
}

func (s *server) entryActivity(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	date, err := formDate(r.PostForm, "date")
	if err == nil {
		err = s.store.AddActivity(r.Context(), userID(r), id, date, r.PostForm.Get("note"), false)
	}
	if err != nil {
		s.entryFormError(w, r, id, err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

// entryFormError reports a validation error from one of the item page's
// small forms by showing the page again with the message.
func (s *server) entryFormError(w http.ResponseWriter, r *http.Request, id int64, err error) {
	var v *store.ValidationError
	if !errors.As(err, &v) {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusUnprocessableEntity, "message", "", "error.title", map[string]any{
		"Message": v.Msg, "Back": s.entryURL(id),
	})
}

func (s *server) entryRecommend(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	f := r.PostForm
	date, err := formDate(f, "date")
	if err == nil {
		err = s.store.AddRecommendation(r.Context(), userID(r), id, recommenders(f), f.Get("free_text"), f.Get("note"), date)
	}
	if err != nil {
		s.entryFormError(w, r, id, err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

func (s *server) entryTag(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.AddTag(r.Context(), userID(r), id, r.PostFormValue("tag")); err != nil {
		s.entryFormError(w, r, id, err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

func (s *server) entryUntag(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	tag, ok2 := s.pathID(r, "tag")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	if err := s.store.RemoveTag(r.Context(), userID(r), id, tag); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

func (s *server) entryHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	changes, err := s.store.History(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "history", "", "history.title", map[string]any{"Entry": e, "Days": historyDays(reqCtx(r.Context()).printer, s.today(r), changes)})
}

func (s *server) undoConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	change, ok2 := s.pathID(r, "change")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	changes, err := s.store.History(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	i := slices.IndexFunc(changes, func(c store.Change) bool { return c.ID == change && c.Undoable })
	if i < 0 {
		s.notFound(w, r)
		return
	}
	c, pr := changes[i], reqCtx(r.Context()).printer
	s.render(w, r, http.StatusOK, "confirm", "", "confirm.title", map[string]any{
		"Message": "confirm.undo", "Label": describeChange(pr, c).Text,
		"Action": r.URL.Path, "Back": s.entryURL(id) + "/history",
		"Button": "history.undo",
	})
}

func (s *server) undo(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	change, ok2 := s.pathID(r, "change")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	if err := s.store.UndoChange(r.Context(), userID(r), id, change); err != nil {
		s.undoFailed(w, r, id, err)
		return
	}
	seeOther(w, r, s.entryURL(id)+"/history")
}

// undoFailed shows the entry's history with why an undo was refused.
func (s *server) undoFailed(w http.ResponseWriter, r *http.Request, id int64, err error) {
	e, eerr := s.store.Entry(r.Context(), userID(r), id)
	changes, herr := s.store.History(r.Context(), userID(r), id)
	if eerr != nil || herr != nil {
		s.fail(w, r, err)
		return
	}
	s.formError(w, r, err, "history", &page{Title: "history.title", Data: map[string]any{"Entry": e, "Days": historyDays(reqCtx(r.Context()).printer, s.today(r), changes)}})
}

// childDeleteConfirm asks before trashing one of an entry's activity
// rows, recommendations or plays; Cancel goes back to the entry.
func (s *server) childDeleteConfirm(w http.ResponseWriter, r *http.Request, kind, msg string) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	entryID, err := s.store.EntryOf(r.Context(), userID(r), kind, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.confirm(w, r, msg, "", queryBack(r, s.entryURL(entryID)))
}

func (s *server) activityDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	s.childDeleteConfirm(w, r, "activity", "confirm.delete_activity")
}

func (s *server) activityDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.TrashActivity(r.Context(), userID(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, "/")
}

func (s *server) recommendationDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	s.childDeleteConfirm(w, r, "recommendation", "confirm.delete_recommendation")
}

func (s *server) recommendationDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.TrashRecommendation(r.Context(), userID(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, "/")
}

func (s *server) playAdd(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	// Known players come as rows (player, winner), anyone else typed in
	// players, with others_won for whether they won.
	f := r.PostForm
	date, err := fuzzy.Parse(f.Get("date"))
	myScore, scoreErr := 0, error(nil)
	if v := strings.TrimSpace(f.Get("my_score")); v != "" {
		myScore, scoreErr = strconv.Atoi(v)
	}
	switch {
	case err != nil:
		err = &store.ValidationError{Field: "date", Msg: "error.date"}
	case scoreErr != nil:
		err = &store.ValidationError{Field: "my_score", Msg: "error.my_score"}
	default:
		typed := store.SplitNames(f.Get("players"))
		winners := slices.Clone(f["winner"])
		if f.Get("others_won") == "1" {
			winners = append(winners, typed...)
		}
		err = s.withUndo(w, r, id, "toast.played", func() error {
			_, err := s.store.AddPlay(r.Context(), userID(r), id, store.PlayInput{
				Date: date, Outcome: f.Get("outcome"), Played: f.Get("played") == "1", IWon: f.Get("won") == "1",
				MyScore: myScore, Others: append(slices.Clone(f["player"]), typed...),
				Winners: winners, Notes: f.Get("notes"),
			})
			return err
		})
	}
	if err != nil {
		s.entryFormError(w, r, id, err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

func (s *server) playDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	s.childDeleteConfirm(w, r, "play", "confirm.delete_play")
}

func (s *server) playDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	entryID, err := s.store.TrashPlay(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, s.entryURL(entryID))
}
