package web

import (
	"errors"
	"net/http"
	"time"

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
	if r.Method == http.MethodGet {
		s.render(w, r, http.StatusOK, "consent", "", "oauth.title", consentData{Request: a})
		return
	}
	to := s.OAuth.ErrorRedirect(a, oauth.Denied)
	if r.PostForm.Get("decision") == "allow" {
		to, err = s.OAuth.IssueCode(r.Context(), userID(r), login, a)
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

// consentData is the page that asks whether to let a client in.
type consentData struct {
	Request *oauth.AuthRequest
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
// connect, the address to connect to, and the connections made.
type remoteData struct {
	Access bool
	URL    string
	Grants []grantRow
}

type grantRow struct {
	ID               int64
	Client           string
	Connected, Until fuzzy.Date // Until: the absolute or idle limit, whichever comes first
}

// remoteSettings is the Settings section on remote MCP: the user's live
// connections, or nil when remote access isn't configured.
func (s *server) remoteSettings(r *http.Request) (*remoteData, error) {
	if s.OAuth == nil {
		return nil, nil
	}
	grants, err := s.OAuth.Grants(r.Context(), userID(r))
	if err != nil {
		return nil, err
	}
	loc := s.today(r).Location()
	rows := make([]grantRow, len(grants))
	for i, g := range grants {
		rows[i] = grantRow{ID: g.ID, Client: g.ClientName,
			Connected: fuzzy.DayOf(g.CreatedAt.In(loc)), Until: fuzzy.DayOf(earliest(g.ExpiresAt, g.UsedAt.Add(oauth.IdleLimit)).In(loc))}
	}
	return &remoteData{
		Access: s.OAuth.HasAccess(reqCtx(r.Context()).identity.Login),
		URL:    s.OAuth.Resource(),
		Grants: rows,
	}, nil
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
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
