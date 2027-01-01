package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/kit/oauth"
)

// What an assistant connected with write access did, listed under its
// connection with Undo for each action (decision "Assistants may write,
// when the user allows it").

// connectionData is a connection's page: what it is, and its actions by
// day, newest first.
type connectionData struct {
	Grant grantRow
	Days  []actionDay
	Grow  growth
}

// actionDay is a day's actions; Key (its date) joins a day that a
// growing list's batches split.
type actionDay struct {
	Key, Label string
	Actions    []actionLine
}

// actionLine is one action told in words: its headline, what it changed,
// and whether it was undone.
type actionLine struct {
	ID      int64
	Time    string // the time of day with its zone, as shown
	At      string // RFC 3339
	Text    string
	Details []string
	Undone  string // who undid it (assist.undone_by_*); "" if it wasn't
	Refused bool   // not undone, and its Undo would be refused: none shown
}

// maxActionTitles is how many of the entries an action touched it names.
const maxActionTitles = 3

func (s *server) connection(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	g, err := s.grants.Get(r.Context(), userID(r), id)
	if errors.Is(err, oauth.ErrNotFound) || err == nil && !g.Write {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data, err := s.connectionPage(r, g, r.URL.Query())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "connection", "more", "", data)
}

// connectionPage is g's page as q asks to show it.
func (s *server) connectionPage(r *http.Request, g oauth.GrantInfo, q url.Values) (connectionData, error) {
	ctx := r.Context()
	data := connectionData{Grant: s.grantRow(r, g)}
	grow := s.growing(q)
	actions, total, err := s.store.Actions(ctx, userID(r), g.ID, grow.window())
	if err != nil {
		return data, err
	}
	data.Grow = s.grown(grow, total, "/settings/connections/"+s.IDs.Encode(g.ID), nil)
	p, now := reqCtx(ctx).printer, s.today(r)
	for _, a := range actions {
		at, err := time.Parse(time.RFC3339, a.At)
		if err != nil {
			continue
		}
		line, err := s.actionLine(r, p, a)
		if err != nil {
			return data, err
		}
		at = at.In(now.Location())
		line.Time, line.At = at.Format("15:04 MST"), at.Format(time.RFC3339)
		key := at.Format(time.DateOnly)
		if len(data.Days) == 0 || data.Days[len(data.Days)-1].Key != key {
			data.Days = append(data.Days, actionDay{Key: key, Label: dayLabel(p, now, at)})
		}
		d := &data.Days[len(data.Days)-1]
		d.Actions = append(d.Actions, line)
	}
	return data, nil
}

// actionLine tells an action: its headline, and either what it changed
// in its one entry, as the entry's history would, or the titles it
// touched.
func (s *server) actionLine(r *http.Request, p *i18n.Printer, a store.Action) (actionLine, error) {
	l := actionLine{ID: a.ID, Text: actionText(p, a)}
	if a.Undone() {
		l.Undone = "assist.undone_by_" + a.UndoneBy
	}
	entries, err := s.store.ActionEntries(r.Context(), userID(r), a)
	if err != nil {
		return l, err
	}
	if !a.Undone() {
		if l.Refused, err = s.store.UndoRefused(r.Context(), userID(r), a, entries); err != nil {
			return l, err
		}
	}
	if len(entries) == 1 {
		// Oldest first, each change by its details, or by its headline
		// when that says it all ("With Alex", "Moved to the Trash"); a
		// recommendation by both, as only the headline says whose it is.
		// The work's own fields are the catalog's, not the action's.
		for _, c := range slices.Backward(entries[0].Changes) {
			if c.Table == "works" || !c.Shown() {
				continue
			}
			h := describeChange(p, c)
			if len(h.Details) == 0 || c.Table == "recommendations" {
				l.Details = append(l.Details, h.Text)
			}
			l.Details = append(l.Details, h.Details...)
		}
		if w := entries[0].Waiting; w > 0 && !a.Undone() {
			l.Details = append(l.Details, p.N("assist.waiting_review", w))
		}
		return l, nil
	}
	waiting := 0
	for i, e := range entries {
		waiting += e.Waiting
		if i < maxActionTitles {
			l.Details = append(l.Details, e.Title)
		}
	}
	if more := len(entries) - maxActionTitles; more > 0 {
		l.Details = append(l.Details, p.N("assist.more_titles", more))
	}
	if waiting > 0 && !a.Undone() {
		l.Details = append(l.Details, p.N("assist.waiting_review", waiting))
	}
	return l, nil
}

// actionText is an action's headline: what its tool did, to what.
func actionText(p *i18n.Printer, a store.Action) string {
	if a.Tool == "import_works" {
		return p.N("assist.action.import_works", a.Count)
	}
	if a.Tool == "set_owned" {
		id := "assist.action.set_owned"
		if serviceLogos[a.Subject].name == "" {
			id = "assist.action.set_owned_as" // a physical copy, or another store
		}
		return p.N(id, a.Count, serviceName(p, a.Subject))
	}
	return p.T("assist.action."+a.Tool, a.Subject)
}

// actionOf returns the user's action in the path and its connection's
// row, or answers 404.
func (s *server) actionOf(w http.ResponseWriter, r *http.Request) (store.Action, oauth.GrantInfo, bool) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return store.Action{}, oauth.GrantInfo{}, false
	}
	a, err := s.store.Action(r.Context(), userID(r), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return a, oauth.GrantInfo{}, false
	}
	if err != nil {
		s.fail(w, r, err)
		return a, oauth.GrantInfo{}, false
	}
	g, err := s.grants.Get(r.Context(), userID(r), a.GrantID)
	if errors.Is(err, oauth.ErrNotFound) { // its connection was deleted
		s.notFound(w, r)
		return a, g, false
	}
	if err != nil {
		s.fail(w, r, err)
		return a, g, false
	}
	return a, g, true
}

// actionUndoConfirm says what undoing an action will do.
func (s *server) actionUndoConfirm(w http.ResponseWriter, r *http.Request) {
	a, g, ok := s.actionOf(w, r)
	if !ok {
		return
	}
	back := s.growURL("/settings/connections/"+s.IDs.Encode(g.ID), url.Values{}, r.URL.Query())
	if a.Undone() {
		seeOther(w, r, back)
		return
	}
	entries, err := s.store.ActionEntries(r.Context(), userID(r), a)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := reqCtx(r.Context()).printer
	var trash, restore, undo []string
	waiting := 0
	for _, e := range entries {
		switch {
		case e.Added:
			if e.Live {
				trash = append(trash, e.Title)
				waiting += e.Waiting
			}
		case e.Trashed && !e.Live:
			restore = append(restore, e.Title)
		default:
			undo = append(undo, e.Title)
		}
	}
	var lines []string
	if len(trash) > 0 {
		lines = append(lines, p.N("assist.undo_trash", len(trash), fewTitles(p, trash)))
	}
	if waiting > 0 {
		lines = append(lines, p.N("assist.undo_review", waiting))
	}
	if len(restore) > 0 {
		lines = append(lines, p.N("assist.undo_restore", len(restore), fewTitles(p, restore)))
	}
	if len(undo) > 0 {
		lines = append(lines, p.T("assist.undo_changes", fewTitles(p, undo)))
	}
	s.render(w, r, http.StatusOK, "confirm", "more", "confirm.title", confirmData{
		Text: p.T("assist.undo_confirm", g.Name, actionText(p, a)), Lines: lines,
		Action: r.URL.Path, Back: back, Button: "history.undo",
		Hidden: map[string]string{"n": r.URL.Query().Get("n")},
	})
}

// fewTitles names a few titles, and how many more there are.
func fewTitles(p *i18n.Printer, ts []string) string {
	if len(ts) > maxActionTitles {
		ts = append(ts[:maxActionTitles:maxActionTitles], p.N("assist.more_titles", len(ts)-maxActionTitles))
	}
	return andList(p, ts)
}

func (s *server) actionUndo(w http.ResponseWriter, r *http.Request) {
	a, g, ok := s.actionOf(w, r)
	if !ok {
		return
	}
	f := r.PostForm
	back := s.growURL("/settings/connections/"+s.IDs.Encode(g.ID), url.Values{}, f)
	err := s.store.UndoAction(r.Context(), userID(r), a.ID, store.UndoneByUser)
	var verr *store.ValidationError
	if errors.As(err, &verr) {
		data, derr := s.connectionPage(r, g, url.Values{"n": f["n"]})
		if derr != nil {
			s.fail(w, r, derr)
			return
		}
		s.formError(w, r, err, "connection", &page{Nav: "more", Data: data})
		return
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) { // not found: undone already
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, back)
}
