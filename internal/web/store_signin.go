package web

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/storesync"
)

// signInFor is how long a sign-in on a store's site may take.
const signInFor = time.Hour

// signInPath is under a store's page.
const signInPath = "/sign-in"

// signInState starts a sign-in: the state that comes back with its answer,
// "<random>.<when it ends>.<proof it's the user's>". Nothing is kept: the
// verifier is made again from the state.
func (s *server) signInState(userID int64, service string) string {
	start := rand.Text() + "." + strconv.FormatInt(s.now().Add(signInFor).Unix(), 10)
	return start + "." + s.IDs.Token("sign-in "+service+" "+start, userID)
}

// signInOpen says whether state is of a sign-in the user started, and
// hasn't run out.
func (s *server) signInOpen(userID int64, service, state string) bool {
	start, proof, _ := strings.CutLast(state, ".")
	if !hmac.Equal([]byte(s.IDs.Token("sign-in "+service+" "+start, userID)), []byte(proof)) {
		return false
	}
	_, ends, _ := strings.Cut(start, ".")
	unix, err := strconv.ParseInt(ends, 10, 64)
	return err == nil && s.now().Unix() < unix
}

// signInVerifier is PKCE's secret for a sign-in, and signInChallenge what
// the store is told of it.
func (s *server) signInVerifier(userID int64, state string) string {
	return sha256URL(s.IDs.Token("verifier "+state, userID))
}

func (s *server) signInChallenge(userID int64, state string) string {
	return sha256URL(s.signInVerifier(userID, state))
}

func sha256URL(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// ownOrigin is this server's address as the browser has it. Tailscale Serve
// asks a socket for "localhost", and says the real host beside it.
func ownOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + cmp.Or(r.Header.Get("X-Forwarded-Host"), r.Host)
}

// signIn is the store's sign-in, or nil.
func (s *server) signIn(service string) storesync.SignIn {
	if s.Stores == nil {
		return nil
	}
	return s.Stores.SignIn(service)
}

// storeSignIn sends the user to sign in on the store's site.
func (s *server) storeSignIn(w http.ResponseWriter, r *http.Request) {
	service, u := r.PathValue("service"), userID(r)
	a := s.signIn(service)
	if a == nil {
		s.notFound(w, r)
		return
	}
	state := s.signInState(u, service)
	w.Header().Set("Cache-Control", "no-store")
	// #nosec G710 -- the store's own address, from its connector
	http.Redirect(w, r, a.SignInURL(ownOrigin(r), state, s.signInChallenge(u, state)), http.StatusSeeOther)
}

// storeCallback is where the user comes back. It's a GET that connects the
// account: only a state this server made for this user, on their way to
// the store, gets that far.
func (s *server) storeCallback(w http.ResponseWriter, r *http.Request) {
	service, ctx, u, q := r.PathValue("service"), r.Context(), userID(r), r.URL.Query()
	if s.signIn(service) == nil {
		s.notFound(w, r)
		return
	}
	p := reqCtx(ctx).printer
	w.Header().Set("Cache-Control", "no-store")
	state, code := q.Get("state"), q.Get("code")
	open := s.signInOpen(u, service, state)
	// Declined there: they know.
	if open && q.Get("error") == "access_denied" || r.Method == http.MethodHead {
		seeOther(w, r, storeURL(service))
		return
	}
	err := storesync.ErrInput
	if open && code != "" {
		limited, cancel := context.WithTimeout(ctx, connectTimeout)
		defer cancel()
		err = s.Stores.SignedIn(limited, u, service, code, s.signInVerifier(u, state))
	}
	switch {
	case errors.Is(err, storesync.ErrInput):
		s.renderStore(w, r, http.StatusBadRequest, service, p.T("stores.sign_in_failed"), "", "")
	case err != nil:
		s.Log.Warn("signing in to a store", "service", service, "user", u, "err", err)
		s.renderStore(w, r, http.StatusBadGateway, service, p.T("stores.no_answer", serviceName(p, service)), "", "")
	default:
		seeOther(w, r, storeURL(service))
	}
}
