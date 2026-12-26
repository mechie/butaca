package web

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// passData is the log sheet's and a pass's edit form's page. Pass is the
// pass being edited; OnIt a pass of the same season under way; Previous
// the pass before this one.
type passData struct {
	Entry                      store.Entry
	Statuses, Completions      []string
	People                     store.PeopleChoices
	Formats, Platforms, Cities []string
	Services                   []string // those used first, but for Owned
	Owned                      []string // where the user owns the game
	owned                      []store.Owned
	Recommenders               []string // the entry's, on the log sheet
	Start                      bool     // starting a pass rather than logging one
	Back                       string
	Pass, OnIt                 *store.Pass
	Previous                   *store.PreviousPass
	// From the Steam inbox: the start date comes from the first
	// achievement, and all of them (how many) are unlocked.
	Steam       int64 // the app; 0: not from there
	Inferred    bool
	AllUnlocked int
}

// finishData is the done sheet's page.
type finishData struct {
	Pass                 store.Pass
	Entry                store.Entry
	Back                 string
	People               store.PeopleChoices
	Completions, Formats []string
	Rating               store.Rating
}

func (s *server) passPage(r *http.Request, e store.Entry, title string) (*page, *passData, error) {
	ctx, u := r.Context(), userID(r)
	names, err := s.store.PeopleChoices(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	formats, err := s.store.FormatsOf(ctx, u, e.Work.Type)
	if err != nil {
		return nil, nil, err
	}
	used, err := s.store.UsedServices(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	platforms, err := s.store.Platforms(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	cities, err := s.store.Cities(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	d := &passData{
		Cities: cities,
		Entry:  e, Statuses: store.Statuses, Completions: store.Completions,
		People: names, Formats: suggestions(defaultFormats[e.Work.Type], formats),
		Platforms: platforms, Services: suggestions(used, store.Services),
	}
	if e.Work.Type == "game" {
		owned, err := s.store.OwnedOn(ctx, u, e.ID)
		if err != nil {
			return nil, nil, err
		}
		d.owned, d.Owned = owned, store.Stores(owned)
		d.Services = slices.DeleteFunc(d.Services, func(v string) bool { return slices.Contains(d.Owned, v) })
	}
	return &page{Title: title, Data: d}, d, nil
}

// logPage is the page of the sheet that logs a new pass, or starts one.
func (s *server) logPage(r *http.Request, e store.Entry, start bool) (*page, *passData, error) {
	title := "log.title"
	if start {
		title = "action.start"
	}
	p, d, err := s.passPage(r, e, title)
	if err != nil {
		return nil, nil, err
	}
	recs, err := s.store.Recommendations(r.Context(), userID(r), e.ID)
	if err == nil {
		var who []string
		for _, rec := range recs {
			who = append(who, cmp.Or(rec.PersonName, rec.FreeText))
		}
		d.Recommenders = who
		d.Start = start
		d.Back = queryBack(r, "")
		if b := r.PostFormValue("back"); localPath(b) {
			d.Back = b
		}
	}
	return p, d, err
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
	p, data, err := s.logPage(r, e, start)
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
	// On Steam from its inbox; started, where they own it.
	if r.URL.Query().Get("service") == store.ServiceSteam {
		f.Set("service", store.ServiceSteam)
	} else if on := startsOn(data.owned); start && on != "" {
		f.Set("service", on)
		if i := slices.Index(data.Owned, on); f.Get("platform") == "" && data.owned[i].Platform != "" {
			f.Set("platform", data.owned[i].Platform)
		}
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
	if err := s.fromSteam(r, f, data, d); err != nil {
		s.fail(w, r, err)
		return
	}
	if season := r.URL.Query().Get("season"); season != "" {
		f.Set("season", season)
	} else if len(e.Seasons) == 1 {
		f.Set("season", s.IDs.Encode(e.Seasons[0].ID))
	}
	passes, err := s.store.Passes(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !f.Has("season") && len(e.Seasons) > 1 {
		if next := nextSeason(seasonsOf(e.Seasons, passes, fuzzy.DayOf(s.today(r))), passes); next != 0 {
			f.Set("season", s.IDs.Encode(next))
		}
	}
	// A pass of the same season already under way: logging another
	// would be a second, so the sheet points at finishing that one.
	season := s.formID(f, "season")
	if i := slices.IndexFunc(passes, func(ps store.Pass) bool { return ps.Status == "in_progress" && ps.SeasonID == season }); i >= 0 {
		data.OnIt = &passes[i]
	}
	p.Form = f
	if err := s.previousPass(r, data, id, s.formID(f, "season"), 0, ""); err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, http.StatusOK, "pass_form", p)
}

// previousPass puts the pass before this one (passID, 0 for a new one)
// on the log sheet's page as Previous: the sheet names it rather than
// asking whether this is a repeat.
func (s *server) previousPass(r *http.Request, d *passData, entryID, seasonID, passID int64, date fuzzy.Date) error {
	prev, ok, err := s.store.PreviousPass(r.Context(), userID(r), entryID, seasonID, passID, date)
	if ok {
		d.Previous = &prev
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
	rating := formRating(f, "score")
	return store.PassInput{
		SeasonID: s.formID(f, "season"), Status: f.Get("status"), Ongoing: f.Get("ongoing") == "1",
		Started: started, Finished: finished, Score: rating.Score, ScoreDeclined: rating.Declined, Notes: f.Get("notes"),
		Format: formFormat(f), Service: f.Get("service"), Platform: f.Get("platform"), Completion: f.Get("completion"),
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
	p, d, err := s.logPage(r, e, start)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if start {
		r.PostForm.Set("status", "in_progress")
	}
	in, err := s.passInput(r.PostForm)
	var t toast
	if err == nil {
		t, err = s.undoToast(r, id, "", func() error {
			_, err := s.store.AddPass(ctx, u, id, in)
			return err
		})
	}
	if err == nil && strings.TrimSpace(r.PostForm.Get("recommender")) != "" {
		err = s.store.AddRecommendation(ctx, u, id, r.PostForm.Get("recommender"), "", "", "")
	}
	if err != nil {
		if perr := s.previousPass(r, d, id, in.SeasonID, 0, ""); perr != nil {
			s.fail(w, r, perr)
			return
		}
		if perr := s.stillFromSteam(r, d); perr != nil {
			s.fail(w, r, perr)
			return
		}
		s.formError(w, r, err, "pass_form", p)
		return
	}
	if e.Work.Type == "game" {
		if t.Msg, t.Title = nowOwned(reqCtx(ctx).printer, d.owned, in.Service, start); t.Msg != "" {
			s.setToast(w, t)
		}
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
	p, d, err := s.passPage(r, e, "pass.edit")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Form = filled(s.passValues(r, ps))
	d.Pass = &ps
	d.Back = queryBack(r, "")
	key := store.PassInput{Started: ps.Started, Finished: ps.Finished}
	if err := s.previousPass(r, d, ps.EntryID, ps.SeasonID, ps.ID, key.Key()); err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, http.StatusOK, "pass_form", p)
}

// passValues is ps as its edit form shows it.
func (s *server) passValues(r *http.Request, ps store.Pass) url.Values {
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
	setRating(f, "score", ps.Rating())
	if ps.Hours != 0 {
		f.Set("hours", reqCtx(r.Context()).printer.Number(ps.Hours))
	}
	for k, v := range map[string]string{"notes": ps.Notes, "format": ps.Format, "service": ps.Service, "platform": ps.Platform,
		"completion": ps.Completion, "progress": ps.Progress, "venue": ps.Venue, "city": ps.City, "performers": ps.Performers} {
		f.Set(k, v)
	}
	f.Set("companions", strings.Join(ps.Input().Companions, ", "))
	return f
}

func (s *server) passEdit(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	var ps store.Pass
	var p *page
	var d *passData
	var in store.PassInput
	err := s.shared.Together(ctx, func(ctx context.Context) (err error) {
		if ps, err = s.store.Pass(ctx, u, id); err != nil {
			return err
		}
		e, err := s.store.Entry(ctx, u, ps.EntryID)
		if err != nil {
			return err
		}
		if p, d, err = s.passPage(r.WithContext(ctx), e, "pass.edit"); err != nil {
			return err
		}
		now := s.passValues(r, ps)
		p.Form = passFields.merged(r.PostForm, now)
		if in, err = s.passInput(p.Form); err != nil {
			return err
		}
		in.KeepCompanions = p.Form.Get("companions") == now.Get("companions")
		in.Today = fuzzy.DayOf(s.today(r))
		return s.store.UpdatePass(ctx, u, id, in)
	})
	if err != nil {
		if p == nil {
			s.fail(w, r, err)
			return
		}
		d.Pass = &ps
		if b := r.PostFormValue("back"); localPath(b) {
			d.Back = b
		}
		if perr := s.previousPass(r, d, ps.EntryID, in.SeasonID, id, in.Key()); perr != nil {
			s.fail(w, r, perr)
			return
		}
		s.formError(w, r, err, "pass_form", p)
		return
	}
	redirect(w, r, s.entryURL(ps.EntryID))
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

// finishForm is the done sheet: when it ended, a few details and a
// score, as the pass has them. JavaScript shows it over the page it was
// opened from.
func (s *server) finishForm(w http.ResponseWriter, r *http.Request) {
	p, ps, err := s.finishPage(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Form = filled(s.finishValues(r, ps))
	p.Data.(*finishData).Rating = ps.Rating()
	s.renderPage(w, r, http.StatusOK, "finish", p)
}

// finishValues is what the done sheet shows of ps, finished today. No score
// is 0, as the sheet's buttons send it. finished_was is the date ps has,
// which the sheet doesn't show.
func (s *server) finishValues(r *http.Request, ps store.Pass) url.Values {
	now := s.passValues(r, ps)
	f := url.Values{"with": now["companions"], "score": {"0"},
		"finished": {string(fuzzy.DayOf(s.today(r)))}, "finished_was": {string(ps.Finished)}}
	for _, k := range []string{"score", "completion", "format", "hours", "notes"} {
		if now.Has(k) {
			f[k] = now[k]
		}
	}
	return f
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
	return &page{Data: &finishData{
		Pass: ps, Entry: e, Back: back, People: names,
		Completions: store.Completions, Formats: suggestions(defaultFormats["book"], formats),
	}}, ps, nil
}

// finish saves the done sheet: the pass as it is, with what the sheet
// shows as the sheet shows it, the way the pass's edit form saves. A
// field the request leaves out (the sheet's Enter, a test's short form)
// stays as it was, like one its user left alone (merged).
func (s *server) finish(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	var p *page
	var ps store.Pass
	var in store.PassInput
	var t toast
	err := s.shared.Together(ctx, func(ctx context.Context) (err error) {
		if p, ps, err = s.finishPage(r.WithContext(ctx)); err != nil {
			return err
		}
		now, was := s.finishValues(r, ps), filledWith(r.PostForm)
		for _, k := range []string{"finished", "finished_was"} { // as the sheet opened
			now.Del(k)
			if was.Has(k) {
				now[k] = was[k]
			}
		}
		p.Form = finishFields.merged(r.PostForm, now)
		if in, err = finishInput(p.Form, ps, s.today(r)); err != nil {
			return err
		}
		// Finished elsewhere since the sheet opened, the day it opened on
		// isn't a change.
		if was.Has("finished_was") && ps.Finished != "" && string(ps.Finished) != was.Get("finished_was") &&
			p.Form.Get("finished") == was.Get("finished") {
			in.Finished = ps.Finished
		}
		if in.KeepCompanions = !p.Form.Has("with") || p.Form.Get("with") == now.Get("with"); in.KeepCompanions {
			in.Companions = ps.Input().Companions
		}
		t, err = s.undoToast(r.WithContext(ctx), ps.EntryID, "toast.done", func() error { return s.store.UpdatePass(ctx, u, ps.ID, in) })
		return err
	})
	if err != nil {
		if p == nil {
			s.fail(w, r, err)
			return
		}
		p.Data.(*finishData).Rating = store.Rating{Score: in.Score, Declined: in.ScoreDeclined}
		s.formError(w, r, err, "finish", p)
		return
	}
	t.Summary = finishSummary(reqCtx(ctx).printer, ps, in)
	s.setToast(w, t)
	redirect(w, r, "/")
}

// finishInput is ps finished as the done sheet says.
func finishInput(f url.Values, ps store.Pass, today time.Time) (store.PassInput, error) {
	in := ps.Input()
	in.Status, in.Ongoing, in.Finished = "done", false, fuzzy.MonthOf(today)
	if f.Has("score") {
		rating := formRating(f, "score")
		in.Score, in.ScoreDeclined = rating.Score, rating.Declined
	}
	if f.Has("with") {
		in.Companions = store.SplitNames(f.Get("with"))
	}
	if f.Has("notes") {
		in.Notes = f.Get("notes")
	}
	if f.Has("completion") {
		in.Completion = f.Get("completion")
	}
	if f.Has("format") || f.Has("format_new") {
		in.Format = formFormat(f)
	}
	var err error
	if f.Has("finished") {
		if in.Finished, err = fuzzy.Parse(f.Get("finished")); err != nil || in.Finished == "" {
			return in, &store.ValidationError{Field: "finished", Msg: "error.date"}
		}
	}
	if f.Has("hours") {
		in.Hours, err = formHours(f, "hours")
	}
	return in, err
}

// finishSummary is what the done toast adds to the title: who it was
// with and the score, or that it has none by choice or no longer.
func finishSummary(p *i18n.Printer, was store.Pass, in store.PassInput) string {
	var parts []string
	if len(in.Companions) > 0 {
		parts = append(parts, p.T("toast.with", andList(p, in.Companions)))
	}
	switch {
	case in.Score != 0:
		parts = append(parts, strconv.Itoa(in.Score))
	case in.ScoreDeclined, was.Score != 0:
		parts = append(parts, p.T("toast.no_score"))
	}
	return strings.Join(parts, " · ")
}

// passStill leaves alone a pass the user is still on.
func (s *server) passStill(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		return s.store.StillOnPass(ctx, u, id, fuzzy.DayOf(s.today(r)))
	}); ok {
		redirect(w, r, "/")
	}
}

func (s *server) passStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		return s.store.SetPassStatus(ctx, u, id, r.PostFormValue("status"), fuzzy.DayOf(s.today(r)))
	}); ok {
		redirect(w, r, "/")
	}
}
