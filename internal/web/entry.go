package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

func (s *server) entry(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	data, err := s.entryPage(r, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "entry", "", "", data)
}

// entryData is an entry's page.
type entryData struct {
	Entry       store.Entry
	SeasonsOut  int // a show's seasons out, or started
	Row         store.Row
	Passes      []store.Pass
	Activity    []store.Activity
	Tags        []store.Tag
	Collections []store.Collection // the work's
	// The user's own, to put the entry in.
	MyCollections []string
	MyTags        []store.Tag
	// Recommendations and People, the names to pick from.
	Recommendations []store.Recommendation
	People          store.PeopleChoices
	Seasons         []season
	Whole           *wholeShow
	Walking         bool // a show's seasons are being fetched
	// A board game's plays: those shown, stats on all, and its players.
	Plays     []store.Play
	PlayStats playStats
	Outcomes  []string
	Players   []coPlayer
	AllPlays  bool // the page was asked for them all
	Source    *sourceLink
	AlsoOn    []sourceLink
	Genres    []genreLink
	// RefreshFrom is the provider a refresh asks, which last answered
	// on Fetched.
	RefreshFrom     string
	Rematch         bool // Fix match can move the entry (canRematch)
	Fetched         fuzzy.Date
	Description     string
	LongDescription bool
	Active          *store.Pass // the pass the top actions act on
	ActiveCount     int
	Finished        bool // whether starting now would be a repeat
	// Rate is the pass a finished title's Rate button scores; RateNow the
	// one whose score sheet is up already (a Rate badge led here).
	Rate    *store.Pass
	RateNow int64
	// The same for a board game, which has one score for all its plays.
	RateGame     bool
	Achievements *achievementsView
	Play         *playOffer // Steam play waiting for an answer
	PlayHistory  *playHistory
	Still        *store.StalledPass // a playthrough Steam hasn't seen played for months
	Owned        *ownedPicker       // a game's
}

// entryPage gathers what an entry's page shows.
func (s *server) entryPage(r *http.Request, id int64) (*entryData, error) {
	ctx, u := r.Context(), userID(r)
	e, err := s.store.Entry(ctx, u, id)
	if err != nil {
		return nil, err
	}
	passes, err := s.store.Passes(ctx, u, id)
	if err != nil {
		return nil, err
	}
	activity, err := s.store.Activities(ctx, u, id)
	if err != nil {
		return nil, err
	}
	recs, err := s.store.Recommendations(ctx, u, id)
	if err != nil {
		return nil, err
	}
	tags, err := s.store.EntryTags(ctx, u, id)
	if err != nil {
		return nil, err
	}
	names, err := s.store.PeopleChoices(ctx, u)
	if err != nil {
		return nil, err
	}
	row, err := s.store.Row(ctx, u, id)
	if err != nil {
		return nil, err
	}
	var plays []store.Play
	if e.Work.Type == "board_game" {
		if plays, err = s.store.Plays(ctx, u, id); err != nil {
			return nil, err
		}
	}
	description, err := s.describe(r, e)
	if err != nil {
		return nil, err
	}
	collections, err := s.store.WorkCollections(ctx, u, e.Work.ID)
	if err != nil {
		return nil, err
	}
	walking := false
	if s.Refresh != nil && e.Work.Type == "show" && !e.Work.IsCustom {
		if walking, err = s.Refresh.Walking(ctx, e.Work.ID); err != nil {
			return nil, err
		}
	}
	mine, err := s.store.CollectionNames(ctx, u)
	if err != nil {
		return nil, err
	}
	myTags, err := s.store.Tags(ctx, u)
	if err != nil {
		return nil, err
	}
	var refreshFrom string
	var fetched fuzzy.Date
	if src := s.refreshSource(e.Work); src != nil {
		refreshFrom = src.ID()
		at, err := s.store.EntryFetched(ctx, u, id)
		if err != nil {
			return nil, err
		}
		if !at.IsZero() {
			fetched = fuzzy.DayOf(at)
		}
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
	// The title's Rate is the latest finish's; when those have no score by
	// choice, it's for a time given up, as the badge in Library counts.
	rate := slices.IndexFunc(passes, toRate)
	if rate < 0 {
		rate = slices.IndexFunc(passes, func(p store.Pass) bool { return p.Status == "dropped" && unscored(p) })
	}
	var toScore *store.Pass
	if row.Status == "done" && row.Score == 0 && rate >= 0 {
		toScore = &passes[rate]
	}
	var rateNow int64
	if q := r.URL.Query(); q.Has("rate") {
		asked := s.formID(q, "rate")
		if slices.ContainsFunc(passes, func(p store.Pass) bool { return p.ID == asked && toRate(p) }) {
			rateNow = asked
		} else if toScore != nil {
			rateNow = toScore.ID
		}
	}
	shown := plays
	if r.URL.Query().Get("plays") != "all" && len(shown) > playsShown {
		shown = shown[:playsShown]
	}
	var source *sourceLink
	if l, ok := sourceFor(e.Work); ok {
		source = &l
	}
	seasons := seasonsOf(e.Seasons, passes, fuzzy.DayOf(s.today(r)))
	var achievements *achievementsView
	var play *playOffer
	var still *store.StalledPass
	var owned *ownedPicker
	var history *playHistory
	if e.Work.Type == "game" {
		on, err := s.store.OwnedOn(ctx, u, id)
		if err != nil {
			return nil, err
		}
		platforms, err := s.store.Platforms(ctx, u)
		if err != nil {
			return nil, err
		}
		owned = ownedPickerOf(on, platforms)
		if history, err = s.playHistory(r, e, passes); err != nil {
			return nil, err
		}
		if achievements, err = s.achievements(r, id); err != nil {
			return nil, err
		}
		o, waits, err := s.store.SteamPlayOffer(ctx, u, id)
		if err != nil {
			return nil, err
		}
		if waits {
			v := s.playOfferOf(r, o, e)
			play = &v
		} else if x, ok, err := s.store.StillPlaying(ctx, u, id, s.today(r)); err != nil {
			return nil, err
		} else if ok {
			still = &x
		}
	}
	return &entryData{
		Achievements: achievements, Play: play, PlayHistory: history, Still: still, Owned: owned,
		RefreshFrom: refreshFrom, Fetched: fetched, Rematch: s.canRematch(e.Work),
		Collections: collections, MyCollections: mine, MyTags: myTags,
		Entry: e, Passes: passes, Activity: activity, Recommendations: recs, Tags: tags,
		Seasons: seasons, SeasonsOut: seasonsOut(seasons), Whole: wholeShowOf(passes), Walking: walking, People: names, Row: row,
		Plays: shown, PlayStats: statsOf(plays), Outcomes: store.Outcomes, Players: playersOf(plays), AllPlays: r.URL.Query().Get("plays") == "all", Source: source, AlsoOn: alsoOn(e.Work),
		Genres:      genreLinks(reqCtx(r.Context()).printer, e.Work.Genres),
		Description: description, LongDescription: longText(description), Active: active, ActiveCount: activeCount, Finished: finished,
		Rate: toScore, RateNow: rateNow, RateGame: r.URL.Query().Has("rate"),
	}, nil
}

// toRate says whether a pass is finished and its score still to be given.
func toRate(p store.Pass) bool {
	return p.Status == "done" && unscored(p)
}

func unscored(p store.Pass) bool { return p.Score == 0 && !p.ScoreDeclined }

func seasonsOut(seasons []season) int {
	n := 0
	for _, se := range seasons {
		if !se.Announced {
			n++
		}
	}
	return n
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

// entryEditData is an entry's edit form. Images says covers can be
// uploaded.
type entryEditData struct {
	Entry  store.Entry
	Types  []string
	Images bool
	Genres genrePicker // a custom work's
}

// editData is an entry's edit form showing picked as its genres.
func (s *server) editData(r *http.Request, e store.Entry, picked []string) entryEditData {
	d := entryEditData{Entry: e, Types: store.WorkTypes, Images: s.Covers != nil}
	if e.Work.IsCustom {
		d.Genres = customGenres(r, picked)
	}
	return d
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
	s.renderPage(w, r, http.StatusOK, "entry_edit", &page{Title: "entry.edit", Form: filled(entryValues(e)), Data: s.editData(r, e, e.Work.Genres)})
}

// entryValues is e as its edit form shows it.
func entryValues(e store.Entry) url.Values {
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
	setRating(f, "score", store.Rating{Score: e.Score, Declined: e.ScoreDeclined})
	dateForm(f, "release", e.Work.ReleaseDate)
	f["genre"] = e.Work.Genres
	return f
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
	p := &page{Title: "entry.edit"}
	var img imageChange
	if e.Work.IsCustom && s.Covers != nil {
		if img, err = imageForm(r); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	cover, imgErr := s.saveImage(img, covers.SaveFramed)
	var old string // the cover replaced
	err = s.shared.Together(ctx, func(ctx context.Context) error {
		if e, err = s.store.Entry(ctx, u, id); err != nil {
			return err
		}
		f := entryFields.merged(r.PostForm, entryValues(e))
		p.Form, p.Data = f, s.editData(r, e, f["genre"])
		if imgErr != nil {
			return imgErr
		}
		release, err := formDate(f, "release")
		if err != nil {
			return err
		}
		requeued, err := s.store.UpdateEntry(ctx, u, id, store.EntryEdit{
			Title: f.Get("title"), OriginalTitle: f.Get("original_title"), ReleaseDate: release,
			Notes: f.Get("notes"), Rating: formRating(f, "score"), Type: f.Get("type"), Genres: f["genre"],
		})
		if err == nil && requeued != nil && s.Matcher != nil {
			err = s.Matcher.QueueMatches(ctx, u, []store.QueuedMatch{*requeued})
		}
		if err == nil && !img.none() {
			old, err = s.store.SetCustomCover(ctx, u, id, cover)
		}
		return err
	})
	if err != nil {
		s.dropImage(cover)
		s.formError(w, r, err, "entry_edit", p)
		return
	}
	s.dropImage(old)
	seeOther(w, r, s.entryURL(id))
}

func (s *server) entryURL(id int64) string { return "/entries/" + s.IDs.Encode(id) }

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
	if _, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		return s.store.TrashEntry(ctx, u, id)
	}); ok {
		seeOther(w, r, "/library")
	}
}

func (s *server) entryBacklog(w http.ResponseWriter, r *http.Request) {
	if id, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		return s.store.SetBacklog(ctx, u, id, r.PostFormValue("on") == "1")
	}); ok {
		seeOther(w, r, s.grownBack(r, s.entryURL(id)))
	}
}

func (s *server) entryMove(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	var err error
	if b := r.PostFormValue("before"); b != "" { // which parses r.PostForm too
		// A drag and drop (app.js): above that entry.
		before, ok := s.IDs.Decode(b)
		if !ok {
			s.notFound(w, r)
			return
		}
		err = s.store.PlaceBacklog(r.Context(), userID(r), id, before)
	} else if a := r.PostFormValue("after"); a != "" {
		// Dropped under the last row of a backlog that shows only its
		// first rows: below that entry, not at the very bottom.
		after, ok := s.IDs.Decode(a)
		if !ok {
			s.notFound(w, r)
			return
		}
		err = s.store.PlaceBacklogAfter(r.Context(), userID(r), id, after)
	} else {
		// Up and down step over the rows the page shows (its filters).
		f := s.backlogFilter(r, r.PostForm)
		err = s.withUndo(w, r, id, "toast.moved", func(ctx context.Context) error {
			return s.store.MoveBacklog(ctx, userID(r), id, f, r.PostFormValue("move"))
		})
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, s.grownBack(r, "/backlog"))
}

func (s *server) entryScore(w http.ResponseWriter, r *http.Request) {
	if id, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		return s.store.RateEntry(ctx, u, id, formRating(r.PostForm, "score"))
	}); ok {
		redirect(w, r, s.entryURL(id))
	}
}

func (s *server) entryAddSeason(w http.ResponseWriter, r *http.Request) {
	if id, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		return s.store.AddSeason(ctx, u, id)
	}); ok {
		redirect(w, r, s.entryURL(id))
	}
}

func (s *server) entryRemoveSeason(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	season, ok2 := s.pathID(r, "season")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.RemoveSeason(ctx, u, id, season); err != nil {
		s.fail(w, r, err)
		return
	}
	for _, se := range e.Seasons {
		if se.ID == season {
			s.setToast(w, toast{Msg: "toast.removed", Title: se.Title})
		}
	}
	redirect(w, r, s.entryURL(id))
}

// entryStill records "still on it this year" as an activity row, and
// says when the year already counted.
func (s *server) entryStill(w http.ResponseWriter, r *http.Request) {
	u := userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	year := s.today(r).Year()
	t, err := s.undoToast(r, id, "toast.still", func(ctx context.Context) error {
		return s.store.AddActivity(ctx, u, id, fuzzy.Date(strconv.Itoa(year)), "", true)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if t.Entry == 0 {
		t.Msg = "toast.still_counted"
	}
	t.Summary = strconv.Itoa(year)
	s.setToast(w, t)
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
		s.entryFormError(w, r, id, "activity", err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

// entryFormData is the page of one of an entry's small forms, the one
// posting to its page's path plus Kind.
type entryFormData struct {
	*entryData
	Kind string
}

// entryForms are the titles of an entry's small forms' pages, by Kind.
var entryForms = map[string]string{
	"activity":        "activity.title",
	"collections":     "collections.add",
	"owned":           "owned.title",
	"plays":           "plays.add",
	"recommendations": "recommendations.title",
	"tags":            "tags.add",
}

// entryFormError answers one of an entry's small forms that was refused
// with that form on a page of its own, filled with what was sent and
// saying why.
func (s *server) entryFormError(w http.ResponseWriter, r *http.Request, id int64, kind string, err error) {
	if !errors.As(err, new(*store.ValidationError)) {
		s.fail(w, r, err)
		return
	}
	d, derr := s.entryPage(r, id)
	if derr != nil {
		s.fail(w, r, derr)
		return
	}
	if kind == "owned" && d.Owned != nil {
		d.Owned = d.Owned.sent(r.PostForm)
	}
	s.formError(w, r, err, "entry_form", &page{Title: entryForms[kind], Data: entryFormData{d, kind}})
}

func (s *server) entryRecommend(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u, f := r.Context(), userID(r), r.PostForm
	before, err := s.store.Recommendations(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	date, err := formDate(f, "date")
	if err == nil {
		err = s.store.AddRecommendation(ctx, u, id, recommenders(f), f.Get("free_text"), f.Get("note"), date)
	}
	if err != nil {
		s.entryFormError(w, r, id, "recommendations", err)
		return
	}
	// Who's there already is skipped: say so when that was everyone.
	after, err := s.store.Recommendations(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(after) == len(before) {
		var who []string
		for _, rec := range after {
			who = append(who, cmp.Or(rec.PersonName, rec.FreeText))
		}
		s.setToast(w, toast{Msg: "toast.recommended_already", Title: andList(reqCtx(ctx).printer, who)})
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
		s.entryFormError(w, r, id, "tags", err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

func (s *server) entryUntag(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	tag, ok2 := s.pathID(r, "tag")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	tags, err := s.store.EntryTags(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	t, err := s.undoToast(r, id, "toast.untagged", func(ctx context.Context) error { return s.store.RemoveTag(ctx, u, id, tag) })
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, tg := range tags {
		if tg.ID == tag {
			t.Title = tg.Name
		}
	}
	s.setToast(w, t)
	redirect(w, r, s.entryURL(id))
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
	s.childDelete(w, r, "activity", s.store.TrashActivity)
}

func (s *server) recommendationDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	s.childDeleteConfirm(w, r, "recommendation", "confirm.delete_recommendation")
}

func (s *server) recommendationDelete(w http.ResponseWriter, r *http.Request) {
	s.childDelete(w, r, "recommendation", s.store.TrashRecommendation)
}

// childDelete trashes one of an entry's activities or recommendations,
// then goes back where the form says, else to the entry.
func (s *server) childDelete(w http.ResponseWriter, r *http.Request, kind string, trash func(ctx context.Context, u, id int64) error) {
	var entryID int64
	if _, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		var err error
		if entryID, err = s.store.EntryOf(ctx, u, kind, id); err != nil {
			return err
		}
		return trash(ctx, u, id)
	}); ok {
		redirect(w, r, s.entryURL(entryID))
	}
}
