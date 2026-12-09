package web

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/oauth"
	"github.com/mechie/butaca/internal/store"
)

// Tokens are for MCP clients that take a pasted bearer token rather than
// signing in (vendors' APIs, scripts). Each is shown once, on the page
// its form leads to, and kept only as a hash.

const maxTokenName = 80

// tokenNewData is the form that makes a token.
type tokenNewData struct {
	Lifetimes []lifetimeChoice
}

// tokenShownData is a token just made: its name and, the first time the
// page is drawn, the token itself.
type tokenShownData struct {
	Name, Token string
}

func (s *server) tokenNew(w http.ResponseWriter, r *http.Request) {
	if !s.remoteAccess(r) {
		s.notFound(w, r)
		return
	}
	pick, err := s.OAuth.LastLifetime(r.Context(), userID(r), true, oauth.DefaultToken)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "token_new", "more", "", tokenNewData{Lifetimes: s.lifetimes(r, pick)})
}

func (s *server) tokenCreate(w http.ResponseWriter, r *http.Request) {
	if !s.remoteAccess(r) {
		s.notFound(w, r)
		return
	}
	name := strings.TrimSpace(r.PostForm.Get("name"))
	l, ok := oauth.ParseLifetime(r.PostForm.Get("lifetime"))
	var invalid error
	switch {
	case name == "":
		invalid = &store.ValidationError{Field: "name", Msg: "error.required"}
	case utf8.RuneCountInString(name) > maxTokenName:
		invalid = &store.ValidationError{Field: "name", Msg: "oauth.name_too_long"}
	case !ok:
		invalid = &store.ValidationError{Field: "lifetime", Msg: "oauth.pick_lifetime"}
		l = oauth.DefaultToken
	}
	if invalid != nil {
		s.formError(w, r, invalid, "token_new", &page{Nav: "more", Data: tokenNewData{Lifetimes: s.lifetimes(r, l)}})
		return
	}
	token, id, err := s.OAuth.NewToken(r.Context(), userID(r), reqCtx(r.Context()).identity.Login, name, l)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.shown.put(userID(r), id, token, s.now())
	seeOther(w, r, "/settings/tokens/"+s.IDs.Encode(id))
}

// tokenShown shows a token just made, once: drawn again (Back, a reload)
// it says the token is no longer shown. The page is never stored, so
// the browser can't bring it back either.
func (s *server) tokenShown(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok || s.OAuth == nil {
		s.notFound(w, r)
		return
	}
	g, err := s.OAuth.Grant(r.Context(), userID(r), id)
	if errors.Is(err, oauth.ErrNotFound) || err == nil && !g.Token() {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, "token_shown", "more", "",
		tokenShownData{Name: g.Name, Token: s.shown.take(userID(r), id, s.now())})
}

// remoteAccess reports whether the signed-in user may connect remotely.
func (s *server) remoteAccess(r *http.Request) bool {
	return s.OAuth != nil && s.OAuth.HasAccess(reqCtx(r.Context()).identity.Login)
}

// shownTokens holds tokens just made until their page shows them, for a
// few minutes at most. Only this process has them: a restart loses them,
// which only means the page says so.
type shownTokens struct {
	mu sync.Mutex
	m  map[int64]shownToken // by grant ID
}

type shownToken struct {
	user  int64
	token string
	at    time.Time
}

const showTokenFor = 10 * time.Minute

func (t *shownTokens) put(user, grant int64, token string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[int64]shownToken{}
	}
	for id, v := range t.m {
		if now.Sub(v.at) > showTokenFor {
			delete(t.m, id)
		}
	}
	t.m[grant] = shownToken{user: user, token: token, at: now}
}

func (t *shownTokens) take(user, grant int64, now time.Time) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	v, ok := t.m[grant]
	if !ok || v.user != user {
		return ""
	}
	delete(t.m, grant)
	if now.Sub(v.at) > showTokenFor {
		return ""
	}
	return v.token
}
