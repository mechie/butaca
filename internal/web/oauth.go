package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/kit/oauth"
)

// OAuthApp names Butaca to MCP clients, and in the tokens and scopes they
// hold: changing the scopes' noun would end every connection.
var OAuthApp = oauth.App{Name: "Butaca", Prefix: "butaca", Noun: "library"}

// authorize is the OAuth consent page for remote MCP (GET and HEAD show
// it, POST answers it). It lives here, on the tailnet origin, so the person
// consenting is the Tailscale login, allowed by BUTACA_ALLOWED_LOGINS
// like any page. The POST passes the app's cross-origin protection like
// every form: it comes from this page.
func (s *server) authorize(w http.ResponseWriter, r *http.Request) {
	if s.OAuth == nil {
		s.notFound(w, r)
		return
	}
	v := r.URL.Query()
	if r.Method == http.MethodPost {
		v = r.PostForm
	}
	a, err := s.OAuth.CheckAuthorize(r.Context(), v)
	if a != nil {
		consentCSP(w, a.RedirectOrigin())
	}
	var ae *oauth.AuthError
	if errors.As(err, &ae) {
		if ae.Redirect {
			// #nosec G710 -- a redirect URI CheckAuthorize found registered and allowed
			http.Redirect(w, r, s.OAuth.ErrorRedirect(a, ae), http.StatusSeeOther)
			return
		}
		s.render(w, r, http.StatusBadRequest, "message", "", "oauth.title", messageData{Message: "oauth.bad_request"})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	answer, err := s.OAuth.Answered(r.Context(), userID(r), a)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if answer != oauth.Unanswered {
		s.answered(w, r, answer)
		return
	}
	// Only a POST answers: GET, and the HEAD its route also takes, show
	// the page, and a HEAD must not decide anything.
	if r.Method != http.MethodPost && a.Started == "" {
		// The client's link: from now on the page knows its age.
		seeOther(w, r, s.OAuth.StartedURL(r.URL.Path, a))
		return
	}
	if s.OAuth.Expired(a) {
		s.render(w, r, http.StatusOK, "message", "", "oauth.title", messageData{Message: "oauth.expired"})
		return
	}
	if r.Method != http.MethodPost {
		pick, err := s.OAuth.LastLifetime(r.Context(), userID(r), false, oauth.DefaultConnection)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.render(w, r, http.StatusOK, "consent", "", "oauth.title", consentData{Request: a, Lifetimes: s.lifetimes(r, pick)})
		return
	}
	to := s.OAuth.ErrorRedirect(a, oauth.Denied)
	if r.PostForm.Get("decision") == "allow" {
		l, ok := oauth.ParseLifetime(r.PostForm.Get("lifetime"))
		if !ok {
			l = oauth.DefaultConnection
		}
		to, err = s.OAuth.IssueCode(r.Context(), userID(r), a, l, accessWrite(r.PostForm))
	} else {
		err = s.OAuth.Decline(r.Context(), userID(r), a)
	}
	if errors.Is(err, oauth.ErrAnswered) {
		// Answered since the check above: in another tab, or by
		// another user who had the same link.
		if answer, err = s.OAuth.Answered(r.Context(), userID(r), a); err != nil {
			s.serverError(w, r, err)
			return
		}
		s.answered(w, r, answer)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// #nosec G710 -- the client's redirect URI, as above
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// answered answers a consent page gone back to, or sent again, after it
// was answered: allowing, the client has its code, and allowing again
// would make a connection nobody uses; denying, the client was told no,
// and a second answer can't change that. A request another user answered
// isn't this user's to answer.
func (s *server) answered(w http.ResponseWriter, r *http.Request, a oauth.Answer) {
	switch a {
	case oauth.Allowed:
		s.render(w, r, http.StatusOK, "message", "", "oauth.title", messageData{Message: "oauth.already_allowed", Back: "/settings#connections"})
	case oauth.Declined:
		s.render(w, r, http.StatusOK, "message", "", "oauth.title", messageData{Message: "oauth.already_denied"})
	default:
		s.render(w, r, http.StatusBadRequest, "message", "", "oauth.title", messageData{Message: "oauth.bad_request"})
	}
}

// consentData is the page that asks whether to let a client in, and for
// how long.
type consentData struct {
	Request   *oauth.AuthRequest
	Lifetimes []lifetimeChoice
}

// lifetimeChoice is one of the lengths a connection or token can last,
// with the day it would end if made today.
type lifetimeChoice struct {
	Value   oauth.Lifetime
	Until   fuzzy.Date // zero: no end
	Checked bool
}

func (s *server) lifetimes(r *http.Request, pick oauth.Lifetime) []lifetimeChoice {
	today := s.today(r)
	out := make([]lifetimeChoice, len(oauth.Lifetimes))
	for i, l := range oauth.Lifetimes {
		out[i] = lifetimeChoice{Value: l, Checked: l == pick}
		if end := l.End(today); end.Before(oauth.NoEnd) {
			out[i].Until = fuzzy.DayOf(end.In(today.Location()))
		}
	}
	return out
}

// consentCSP is the app's policy, except that forms may also end up at the
// client's redirect URI: browsers apply form-action to the redirect that
// answers the consent form. A policy can't name an IPv6 address, which
// browsers pass over, so a client that listens on [::1] gets any http:.
func consentCSP(w http.ResponseWriter, redirectOrigin string) {
	if redirectOrigin == "" {
		return
	}
	if strings.HasPrefix(redirectOrigin, "http://[") {
		redirectOrigin = "http:"
	}
	w.Header().Set("Content-Security-Policy", cspFormAction(redirectOrigin))
}

// remoteData is the Settings section on remote MCP: the address to
// connect to and the assistants connected and tokens made. With remote
// MCP off, it has no address and lists only what the user had already
// connected or made, for them to see, revoke, delete and undo.
type remoteData struct {
	URL         string // "": remote MCP is off
	Connections []grantRow
	Tokens      []grantRow
}

type grantRow struct {
	ID    int64
	Name  string
	Tail  string     // a token's last four characters
	Seen  fuzzy.Date // zero: never
	Until fuzzy.Date // zero: no end
	Write bool       // may change the library: its activity is listed
	// Ended: when it was revoked or expired (Revoked says which); zero
	// while it's live. An ended grant is listed until the user deletes it.
	Ended   fuzzy.Date
	Revoked bool
}

// remoteSettings is the Settings section on remote MCP: the user's
// connections and tokens, live ones first; nil when remote MCP is off
// and the user has none.
func (s *server) remoteSettings(r *http.Request) (*remoteData, error) {
	grants, err := s.grants.List(r.Context(), userID(r))
	if err != nil {
		return nil, err
	}
	if s.OAuth == nil && len(grants) == 0 {
		return nil, nil
	}
	d := &remoteData{}
	if s.OAuth != nil {
		d.URL = s.OAuth.Resource()
	}
	for _, g := range grants {
		row := s.grantRow(r, g)
		if g.Token() {
			d.Tokens = append(d.Tokens, row)
		} else {
			d.Connections = append(d.Connections, row)
		}
	}
	return d, nil
}

func (s *server) grantRow(r *http.Request, g oauth.GrantInfo) grantRow {
	loc := s.today(r).Location()
	row := grantRow{ID: g.ID, Name: g.Name, Tail: g.TokenTail, Write: g.Write}
	if !g.UsedAt.IsZero() {
		row.Seen = fuzzy.DayOf(g.UsedAt.In(loc))
	}
	if g.Ends() {
		row.Until = fuzzy.DayOf(g.ExpiresAt.In(loc))
	}
	if g.Ended() {
		row.Ended, row.Revoked = fuzzy.DayOf(g.EndedAt().In(loc)), !g.RevokedAt.IsZero()
	}
	return row
}

func (s *server) grantRevoke(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	err := s.grants.Revoke(r.Context(), userID(r), id)
	if errors.Is(err, oauth.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/settings#connections")
}

// grantDeleteConfirm says what deleting an ended connection or token
// does.
func (s *server) grantDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	g, ok := s.endedGrant(w, r)
	if !ok {
		return
	}
	p := reqCtx(r.Context()).printer
	var lines []string
	if g.Write {
		lines = append(lines, p.T("oauth.delete_activity"), p.T("oauth.delete_keeps"))
	}
	back := "/settings#connections"
	if g.Write {
		back = "/settings/connections/" + s.IDs.Encode(g.ID)
	}
	s.render(w, r, http.StatusOK, "confirm", "more", "confirm.title", confirmData{
		Text: p.T("oauth.delete_confirm", g.Name), Lines: lines,
		Action: r.URL.Path, Back: back, Button: "oauth.delete",
	})
}

func (s *server) grantDelete(w http.ResponseWriter, r *http.Request) {
	g, ok := s.endedGrant(w, r)
	if !ok {
		return
	}
	if err := s.grants.Delete(r.Context(), userID(r), g.ID); err != nil && !errors.Is(err, oauth.ErrNotFound) {
		s.serverError(w, r, err)
		return
	}
	seeOther(w, r, "/settings#connections")
}

// endedGrant returns the user's ended grant in the path, or answers 404.
func (s *server) endedGrant(w http.ResponseWriter, r *http.Request) (oauth.GrantInfo, bool) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return oauth.GrantInfo{}, false
	}
	g, err := s.grants.Get(r.Context(), userID(r), id)
	if errors.Is(err, oauth.ErrNotFound) || err == nil && !g.Ended() {
		s.notFound(w, r)
		return g, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return g, false
	}
	return g, true
}

// accessWrite reads the access field: whether a new connection or token
// may change the library. Read-only unless asked.
func accessWrite(f url.Values) bool { return f.Get("access") == "write" }
