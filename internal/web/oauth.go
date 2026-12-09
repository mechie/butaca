package web

import (
	"errors"
	"net/http"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/oauth"
)

// authorize is the OAuth consent page for remote MCP (GET shows it, POST
// answers it). It lives here, on the tailnet origin, so the person
// consenting is the Tailscale login, allowed by BUTACA_ALLOWED_LOGINS
// like any page and, on top, by BUTACA_MCP_LOGINS. The POST passes the
// app's cross-origin protection like every form: it comes from this page.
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
	login := reqCtx(r.Context()).identity.Login
	if !s.OAuth.HasAccess(login) {
		e := errorPage{Art: "error_403", Code: http.StatusForbidden, Title: "oauth.title", Text: "oauth.no_access", URL: "/", Action: "nav.home"}
		if err := s.writeError(w, r, http.StatusForbidden, e); err != nil {
			s.serverError(w, r, err)
		}
		return
	}
	answered, err := s.OAuth.Answered(r.Context(), userID(r), a)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if answered {
		s.alreadyAllowed(w, r)
		return
	}
	if r.Method == http.MethodGet {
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
		to, err = s.OAuth.IssueCode(r.Context(), userID(r), login, a, l)
		if errors.Is(err, oauth.ErrAnswered) {
			s.alreadyAllowed(w, r)
			return
		}
		if errors.As(err, &ae) {
			to = s.OAuth.ErrorRedirect(a, ae)
		} else if err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	// #nosec G710 -- the client's redirect URI, as above
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// alreadyAllowed answers a consent page gone back to after allowing it:
// the client has its code, and allowing again would make a connection
// nobody uses.
func (s *server) alreadyAllowed(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "message", "", "oauth.title", messageData{Message: "oauth.already_allowed", Back: "/settings#connections"})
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
// answers the consent form.
func consentCSP(w http.ResponseWriter, redirectOrigin string) {
	if redirectOrigin == "" {
		return
	}
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; base-uri 'none'; form-action 'self' "+redirectOrigin+"; frame-ancestors 'none'; object-src 'none'")
}

// remoteData is the Settings section on remote MCP: whether the user may
// connect, the address to connect to, the assistants connected and the
// tokens made.
type remoteData struct {
	Access      bool
	URL         string
	Connections []grantRow
	Tokens      []grantRow
}

type grantRow struct {
	ID    int64
	Name  string
	Tail  string     // a token's last four characters
	Seen  fuzzy.Date // zero: never
	Until fuzzy.Date // zero: no end
}

// remoteSettings is the Settings section on remote MCP: the user's live
// connections and tokens, or nil when remote access isn't configured.
func (s *server) remoteSettings(r *http.Request) (*remoteData, error) {
	if s.OAuth == nil {
		return nil, nil
	}
	grants, err := s.OAuth.Grants(r.Context(), userID(r))
	if err != nil {
		return nil, err
	}
	d := &remoteData{Access: s.OAuth.HasAccess(reqCtx(r.Context()).identity.Login), URL: s.OAuth.Resource()}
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
	row := grantRow{ID: g.ID, Name: g.Name, Tail: g.TokenTail}
	if !g.UsedAt.IsZero() {
		row.Seen = fuzzy.DayOf(g.UsedAt.In(loc))
	}
	if g.Ends() {
		row.Until = fuzzy.DayOf(g.ExpiresAt.In(loc))
	}
	return row
}

func (s *server) grantRevoke(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if s.OAuth == nil || !ok {
		s.notFound(w, r)
		return
	}
	err := s.OAuth.RevokeGrant(r.Context(), userID(r), id)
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
