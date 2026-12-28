// Package epic reads the library of an Epic Games account, as Epic's own
// launcher does: Epic has no public API for it, so none of this is
// documented by Epic (docs/research/providers.md). It's what Legendary,
// Heroic and Playnite call, plus two of the launcher's own requests, and
// the store's for the wishlist.
//
// The secret is a refresh token. It lasts a year and each sync replaces
// it, so an account synced daily stays signed in.
package epic

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/storesync"
)

// The launcher's own client, the same in every copy of it and in every
// open-source client (Legendary's legendary/api/egs.py).
const (
	clientID     = "34a02cf8f4414e29b15921876da36f9a"
	clientSecret = "daafbccc737745039dffe53d94fc76cf" // #nosec G101 -- public: shipped in the launcher
)

// CodeURL shows the code Connect takes, as JSON, once signed in, and
// SignInURL is Epic's sign-in page, which goes on to CodeURL.
const CodeURL = "https://www.epicgames.com/id/api/redirect?clientId=" + clientID + "&responseType=code"

var SignInURL = "https://www.epicgames.com/id/login?redirectUrl=" + url.QueryEscape(CodeURL)

// CoverHosts serve the catalog's pictures.
var CoverHosts = []string{"cdn1.epicgames.com", "cdn2.unrealengine.com"}

// AuthLimits is Butaca's budget for Epic's account service (one request a
// sync, two with the wishlist, and up to four to
// disconnect), and Limits for its library, catalog and
// store.
var (
	AuthLimits = provider.Limits{Interval: 2 * time.Second, MaxInFlight: 1}
	Limits     = provider.Limits{Interval: 500 * time.Millisecond, MaxInFlight: 1}
)

// API is a client for Epic's launcher services.
type API struct {
	// Auth is the account service's own client: New takes over its
	// OnResponse.
	Auth   *provider.Client
	Client *provider.Client // the library's and the catalog's

	AccountBase, LibraryBase, CatalogBase, StoreBase string

	granting chan struct{} // held during any use of Auth: refusal is of its last response
	refusal  string
}

var (
	_ storesync.Typed  = (*API)(nil)
	_ storesync.Wisher = (*API)(nil)
	_ storesync.Ender  = (*API)(nil)
)

// New returns a client for Epic's launcher services. client needs a cache,
// or every sync asks for every game's offers again.
func New(auth, client *provider.Client) *API {
	a := &API{
		Auth: auth, Client: client,
		AccountBase: "https://account-public-service-prod03.ol.epicgames.com",
		LibraryBase: "https://library-service.live.use1a.on.epicgames.com",
		CatalogBase: "https://catalog-public-service-prod06.ol.epicgames.com",
		StoreBase:   "https://store.epicgames.com",
		granting:    make(chan struct{}, 1),
	}
	auth.OnResponse = func(_ int, h http.Header) { a.refusal = h.Get("X-Epic-Error-Name") }
	return a
}

// Service implements storesync.Account.
func (a *API) Service() string { return "epic" }

// Connect implements storesync.Typed: input is the page at CodeURL, or
// the code in it. A code works once, for a few minutes.
func (a *API) Connect(ctx context.Context, input string) (storesync.Credentials, error) {
	code, ok := parseCode(input)
	if !ok {
		return storesync.Credentials{}, fmt.Errorf("epic: no code in it: %w", storesync.ErrInput)
	}
	s, err := a.grant(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}})
	var r *refusedError
	if errors.As(err, &r) && (strings.HasPrefix(r.name, codeRefused) || r.name == actionRequired) {
		return storesync.Credentials{}, fmt.Errorf("%w: %w", err, storesync.ErrInput)
	}
	if err != nil {
		return storesync.Credentials{}, err
	}
	return storesync.Credentials{Name: strings.TrimSpace(s.DisplayName), Secret: s.RefreshToken}, nil
}

const maxInput = 16 << 10

var (
	codeField = regexp.MustCompile(`authorizationCode\W{1,12}([0-9A-Za-z_-]{16,256})`)
	codeParam = regexp.MustCompile(`[?&]code=([0-9A-Za-z_-]{16,256})`)
	bareCode  = regexp.MustCompile(`^[0-9A-Za-z_-]{16,256}$`)
)

// parseCode finds the code in what the user pasted: the page's JSON or part
// of it, the address it redirects to, or the code itself.
func parseCode(input string) (string, bool) {
	if len(input) > maxInput {
		return "", false
	}
	for _, re := range []*regexp.Regexp{codeField, codeParam} {
		if m := re.FindStringSubmatch(input); m != nil {
			return m[1], true
		}
	}
	bare := strings.Trim(input, " \t\r\n\u00a0\"'`,;“”‘’«»")
	return bare, bareCode.MatchString(bare)
}

// session is a signed-in account, as the account service grants it.
type session struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	AccountID    string `json:"account_id"`
	DisplayName  string `json:"displayName"`
}

// What the account service calls its refusals, in X-Epic-Error-Name.
const (
	codeRefused    = "errors.com.epicgames.account.oauth.authorization_code_"
	refreshRefused = "errors.com.epicgames.account.auth_token.invalid_refresh_token"
	// actionRequired: Epic wants something of the user first, such as
	// accepting new terms. Its sign-in page asks for it.
	actionRequired = "errors.com.epicgames.oauth.corrective_action_required"
)

// refusedError is a grant the account service turned down, and why. The
// response's body stays out of it: it repeats the token.
type refusedError struct {
	name string
	err  error
}

func (e *refusedError) Error() string { return e.err.Error() + " (" + e.name + ")" }
func (e *refusedError) Unwrap() error { return e.err }

var errorName = regexp.MustCompile(`^errors(\.[a-z0-9_]+){1,12}$`)

func (a *API) hold(ctx context.Context) error {
	select {
	case a.granting <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *API) release() { <-a.granting }

func (a *API) grant(ctx context.Context, form url.Values) (session, error) {
	if err := a.hold(ctx); err != nil {
		return session{}, err
	}
	defer a.release()
	return a.ask(ctx, form)
}

// ask is grant for who holds granting.
func (a *API) ask(ctx context.Context, form url.Values) (session, error) {
	a.refusal = ""
	form.Set("token_type", "eg1")
	var s session
	_, err := a.Auth.JSON(ctx, provider.Request{
		Method: http.MethodPost,
		URL:    a.AccountBase + "/account/api/oauth/token",
		Header: http.Header{
			"Authorization": {"Basic " + base64.StdEncoding.EncodeToString([]byte(clientID+":"+clientSecret))},
			"Content-Type":  {"application/x-www-form-urlencoded"},
		},
		Body: []byte(form.Encode()),
	}, &s)
	var status *provider.StatusError
	if errors.As(err, &status) && status.Status < 500 && errorName.MatchString(a.refusal) {
		return session{}, &refusedError{a.refusal, err}
	}
	if err != nil {
		return session{}, err
	}
	if s.AccessToken == "" || s.RefreshToken == "" || s.AccountID == "" {
		return session{}, errors.New("epic: signed in without a token or an account")
	}
	return s, nil
}

// End implements storesync.Ender. Only a session can be ended, by its
// access token, so the refresh token is traded for one first. Whether that
// ends the refresh token too isn't known (it outlives being traded), so
// it's tried again: errStillTaken says that it doesn't.
func (a *API) End(ctx context.Context, secret string) error {
	if err := a.hold(ctx); err != nil {
		return err
	}
	defer a.release()
	for range 2 {
		s, err := a.ask(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {secret}})
		var r *refusedError
		if errors.As(err, &r) && r.name == refreshRefused {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := a.Auth.Do(ctx, provider.Request{
			Method: http.MethodDelete,
			URL:    a.AccountBase + "/account/api/oauth/sessions/kill/" + url.PathEscape(s.AccessToken),
			Header: http.Header{"Authorization": {"bearer " + s.AccessToken}},
		}); err != nil {
			return err
		}
	}
	return errStillTaken
}

var errStillTaken = errors.New("epic: the token still works once its session has ended")

const renewLimit = 20 * time.Second

// renew trades the saved refresh token for a session and its next one. Once
// asked it sees it through, even as the server stops: Epic may have dropped
// the old token by then.
func (a *API) renew(ctx context.Context, secret string, renewed func(string) error) (session, error) {
	if err := ctx.Err(); err != nil {
		return session{}, err
	}
	granting, cancel := context.WithTimeout(context.WithoutCancel(ctx), renewLimit)
	defer cancel()
	s, err := a.grant(granting, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {secret}})
	var r *refusedError
	if errors.As(err, &r) && (r.name == refreshRefused || r.name == actionRequired) {
		return session{}, fmt.Errorf("%w: %w", err, storesync.ErrSignedOut)
	}
	if err != nil {
		return session{}, err
	}
	if err := renewed(s.RefreshToken); err != nil {
		return session{}, fmt.Errorf("epic: saving the new token: %w", err)
	}
	return s, nil
}
