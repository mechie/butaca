package web

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/i18n"
)

// A toast says what a tap just did, with the way back. The handler sets
// it before redirecting and the next page shows it once: app.js floats
// it above the tab bar for a few seconds; without JavaScript it's a
// notice at the top of the page.
type toast struct {
	Msg     string // message ID, with the title as its argument
	Title   string
	Summary string // what came of it, already in the user's language
	// From–To are the changes Undo reverses, in Entry's history or, with
	// no Entry, in several; no From, no Undo.
	Entry, From, To int64
	// Wish is the wishlist game it skipped, which Undo brings back.
	Wish wishRef
	// Waits says it's for the page under a sheet, once that's closed: it's
	// kept for an hour rather than a minute.
	Waits bool
}

// wishRef names a wishlist game by its row or, on Steam, its app.
type wishRef struct{ ID, AppID int64 }

// Stays says that it asks for something to be done elsewhere, so app.js
// leaves it until the next page.
func (t toast) Stays() bool { return slices.Contains(toastsThatStay, t.Msg) }

var toastsThatStay = []string{"toast.store_not_ended", "toast.store_not_revoked"}

const toastCookie = "toast"

var toastMessages = []string{"toast.owned", "toast.store_filled", "toast.stores_filled", "toast.started_owned", "toast.started_owned_physical", "toast.logged_owned", "toast.logged_owned_physical", "toast.done", "toast.gave_up", "toast.rated", "toast.rated_none", "toast.moved", "toast.played", "toast.play_edited", "toast.split", "toast.rematched", "toast.backlogged", "toast.added", "toast.skipped", "toast.series_skipped", "toast.unfollowed", "toast.refreshed", "toast.refresh_same", "toast.refresh_failed", "toast.refresh_gone", "toast.merged_person", "toast.merged_entry", "toast.merged_twice", "toast.recommended_already", "toast.collection_new", "toast.collected", "toast.collected_already", "toast.already_have", "toast.removed", "toast.untagged", "toast.still", "toast.still_counted", "toast.followed", "toast.imported", "toast.health_dismissed", "toast.health_restored", "toast.play_added", "toast.play_new", "toast.play_skipped", "toast.hours_filled", "toast.steam_dates", "toast.play_split", "toast.steam_changed", "toast.wish_skipped", "toast.store_disconnected", "toast.store_not_ended", "toast.store_not_revoked", "toast.saved_before"}

func (s *server) setToast(w http.ResponseWriter, t toast) {
	v := url.Values{"m": {t.Msg}, "t": {t.Title}}
	if t.Summary != "" {
		v.Set("s", t.Summary)
	}
	if t.From != 0 {
		if t.Entry != 0 {
			v.Set("e", s.IDs.Encode(t.Entry))
		}
		v.Set("f", s.IDs.Encode(t.From))
		v.Set("to", s.IDs.Encode(t.To))
	}
	if t.Wish.AppID != 0 {
		v.Set("w", strconv.FormatInt(t.Wish.AppID, 10))
	}
	if t.Wish.ID != 0 {
		v.Set("wi", s.IDs.Encode(t.Wish.ID))
	}
	age := 60
	if t.Waits {
		age = 60 * 60
	}
	http.SetCookie(w, &http.Cookie{Name: toastCookie, Value: base64.RawURLEncoding.EncodeToString([]byte(v.Encode())),
		Path: "/", MaxAge: age, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

// fetched says whether app.js asked for the page, to show some of it in
// the one that's up.
func fetched(r *http.Request) bool {
	m := r.Header.Get("Sec-Fetch-Mode")
	return m == "cors" || m == "same-origin"
}

// takeToast reads the toast left for this page and clears it. Only a
// page load takes it: a page app.js fetches (a sheet, a redraw) leaves it.
func (s *server) takeToast(w http.ResponseWriter, r *http.Request) *toast {
	c, err := r.Cookie(toastCookie)
	if err != nil {
		return nil
	}
	if fetched(r) {
		return nil
	}
	http.SetCookie(w, &http.Cookie{Name: toastCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	raw, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return nil
	}
	v, err := url.ParseQuery(string(raw))
	if err != nil || !slices.Contains(toastMessages, v.Get("m")) {
		return nil
	}
	t := &toast{Msg: v.Get("m"), Title: v.Get("t"), Summary: v.Get("s")}
	t.Entry, _ = s.IDs.Decode(v.Get("e"))
	t.From, _ = s.IDs.Decode(v.Get("f"))
	t.To, _ = s.IDs.Decode(v.Get("to"))
	t.Wish.AppID, _ = strconv.ParseInt(v.Get("w"), 10, 64)
	t.Wish.ID, _ = s.IDs.Decode(v.Get("wi"))
	return t
}

// withUndo runs change, which changes entry, and leaves a toast (msg,
// with the entry's title) whose Undo reverses it.
func (s *server) withUndo(w http.ResponseWriter, r *http.Request, entry int64, msg string, change func(ctx context.Context) error) error {
	t, err := s.undoToast(r, entry, msg, change)
	if err == nil {
		s.setToast(w, t)
	}
	return err
}

// undoToast runs change, which changes entry, and returns the toast
// withUndo would leave, for the caller to add to. Its Entry is 0 when
// change changed nothing. It's one transaction, which change joins through
// its ctx: another request's change meanwhile isn't this toast's to undo.
func (s *server) undoToast(r *http.Request, entry int64, msg string, change func(ctx context.Context) error) (toast, error) {
	var t toast
	u := userID(r)
	err := s.shared.Together(r.Context(), func(ctx context.Context) error {
		before, err := s.store.LastChange(ctx, u, entry)
		if err != nil {
			return err
		}
		if err := change(ctx); err != nil {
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
		t = toast{Msg: msg, Title: e.Work.Shown()}
		if after > before {
			t.Entry, t.From, t.To = entry, before+1, after
		}
		return nil
	})
	return t, err
}

// andList joins names as a sentence would: "Alex", "Alex and Sam",
// "Alex, Sam and Jordan".
func andList(p *i18n.Printer, names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return p.T("list.and", strings.Join(names[:len(names)-1], ", "), names[len(names)-1])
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
