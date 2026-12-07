package web

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
)

// A toast says what a tap just did, with the way back. The handler sets
// it before redirecting and the next page shows it once: app.js floats
// it above the tab bar for a few seconds; without JavaScript it's a
// notice at the top of the page.
type toast struct {
	Msg   string // message ID, with the title as its argument
	Title string
	// Entry and the changes From–To in its history are what Undo
	// reverses; no Entry, no Undo.
	Entry, From, To int64
}

const toastCookie = "toast"

var toastMessages = []string{"toast.done", "toast.moved", "toast.played", "toast.split", "toast.rematched", "toast.backlogged", "toast.added", "toast.skipped", "toast.series_skipped", "toast.unfollowed", "toast.refreshed", "toast.refresh_same", "toast.refresh_failed", "toast.refresh_gone"}

func (s *server) setToast(w http.ResponseWriter, t toast) {
	v := url.Values{"m": {t.Msg}, "t": {t.Title}}
	if t.Entry != 0 {
		v.Set("e", s.IDs.Encode(t.Entry))
		v.Set("f", s.IDs.Encode(t.From))
		v.Set("to", s.IDs.Encode(t.To))
	}
	// #nosec G124 -- what the page says next, not a credential; TLS ends at the tailnet proxy
	http.SetCookie(w, &http.Cookie{Name: toastCookie, Value: base64.RawURLEncoding.EncodeToString([]byte(v.Encode())),
		Path: "/", MaxAge: 60, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

// takeToast reads the toast left for this page and clears it. Only a
// page load takes it: a page app.js fetches (a sheet, a redraw) leaves it.
func (s *server) takeToast(w http.ResponseWriter, r *http.Request) *toast {
	c, err := r.Cookie(toastCookie)
	if err != nil {
		return nil
	}
	if m := r.Header.Get("Sec-Fetch-Mode"); m == "cors" || m == "same-origin" {
		return nil
	}
	// #nosec G124 -- clears the cookie above
	http.SetCookie(w, &http.Cookie{Name: toastCookie, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return nil
	}
	v, err := url.ParseQuery(string(raw))
	if err != nil || !slices.Contains(toastMessages, v.Get("m")) {
		return nil
	}
	t := &toast{Msg: v.Get("m"), Title: v.Get("t")}
	t.Entry, _ = s.IDs.Decode(v.Get("e"))
	t.From, _ = s.IDs.Decode(v.Get("f"))
	t.To, _ = s.IDs.Decode(v.Get("to"))
	return t
}

// withUndo runs change, which changes entry, and leaves a toast (msg,
// with the entry's title) whose Undo reverses it.
func (s *server) withUndo(w http.ResponseWriter, r *http.Request, entry int64, msg string, change func() error) error {
	ctx, u := r.Context(), userID(r)
	before, err := s.store.LastChange(ctx, u, entry)
	if err != nil {
		return err
	}
	if err := change(); err != nil {
		return err
	}
	after, err := s.store.LastChange(ctx, u, entry)
	if err != nil {
		return err
	}
	e, err := s.store.Entry(ctx, u, entry)
	if err != nil {
		return err
	}
	t := toast{Msg: msg, Title: e.Work.Shown()}
	if after > before {
		t.Entry, t.From, t.To = entry, before+1, after
	}
	s.setToast(w, t)
	return nil
}

// undoTap reverses what one tap did (its toast's Undo) and goes back to
// the page the toast was on.
func (s *server) undoTap(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	from, to := s.formID(r.PostForm, "from"), s.formID(r.PostForm, "to")
	if !ok || from == 0 || to < from {
		s.notFound(w, r)
		return
	}
	if err := s.store.UndoChanges(r.Context(), userID(r), id, from, to); err != nil {
		s.undoFailed(w, r, id, err)
		return
	}
	redirect(w, r, s.entryURL(id))
}
