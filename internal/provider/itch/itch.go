// Package itch reads the games an itch.io account has keys for (what it
// bought, claimed or was given) and those in its bundles. The user signs in
// at itch.io, which gives a token that only reads those. It doesn't expire
// until it's revoked, nor go into logs or errors.
//
// Limits: itch.io documents none; its own client keeps to 8 requests a
// second. Butaca makes one every two seconds, and a sync is one per 500
// keys and per 500 games of a bundle, plus one for each list's end, and one
// for the bundles.
//
// API: https://itch.io/docs/api/serverside
package itch

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/storesync"
)

// Limits is Butaca's budget for itch.io's API.
var Limits = provider.Limits{Interval: 2 * time.Second, MaxInFlight: 1}

const (
	// ClientID is Butaca's app at itch.io, the same for every server: no
	// secret goes with it. Its users come back to relay
	// (site/landing/connect/connect.js), which sends them on to their own.
	ClientID = "718b0f5757c6e60beeba9a09ae9ee195"
	relay    = "https://butaca.sal.cat/landing/connect/"
	// CoverHost serves the games' covers, 315 by 250.
	CoverHost = "img.itch.zone"

	perPage  = 500 // the most itch.io gives
	maxPages = 100
)

// Account is itch.io as a store to sync.
type Account struct {
	Client *provider.Client
	Base   string
}

var (
	_ storesync.SignIn = (*Account)(nil)
	_ storesync.Ender  = (*Account)(nil)
)

// New returns an itch.io account reader on c.
func New(c *provider.Client) *Account {
	c.HTTP.Transport = apiOnly{cmp.Or(c.HTTP.Transport, http.DefaultTransport)}
	return &Account{Client: c, Base: "https://api.itch.io"}
}

func (a *Account) Service() string { return "itch" }

func (a *Account) SignInURL(origin, state, challenge string) string {
	return relay + "#" + url.Values{"service": {"itch"}, "to": {origin}, "client_id": {ClientID}, "state": {state}, "code_challenge": {challenge}}.Encode()
}

func (a *Account) SignedIn(ctx context.Context, code, verifier string) (storesync.Credentials, error) {
	var resp struct {
		Token string `json:"access_token"`
	}
	_, err := a.Client.JSON(ctx, provider.Request{
		Method: http.MethodPost,
		URL:    a.Base + "/oauth/token",
		Header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}},
		Body: []byte(url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
			"redirect_uri": {relay}, "client_id": {ClientID}}.Encode()),
		Check: check,
	}, &resp)
	if provider.Rejected(err) {
		return storesync.Credentials{}, storesync.ErrInput
	}
	if err != nil {
		return storesync.Credentials{}, err
	}
	if resp.Token == "" {
		return storesync.Credentials{}, errors.New("itch: signed in without a token")
	}
	return a.profile(ctx, resp.Token)
}

// End implements storesync.Ender. itch.io answers the same for a token it
// doesn't know. Signing in twice gives one token, so this ends it wherever
// else Butaca has it.
func (a *Account) End(ctx context.Context, token string) error {
	_, err := a.Client.Do(ctx, provider.Request{
		Method: http.MethodPost,
		URL:    a.Base + "/oauth/revoke",
		Header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}},
		Body:   []byte(url.Values{"token": {token}, "client_id": {ClientID}}.Encode()),
		Check:  check,
	})
	return err
}

// profile are the credentials of the account that token is for.
func (a *Account) profile(ctx context.Context, token string) (storesync.Credentials, error) {
	var resp struct {
		User struct {
			Username string `json:"username"` // unlike display_name, only theirs
		} `json:"user"`
	}
	err := a.get(ctx, token, "/profile", &resp)
	if errors.Is(err, storesync.ErrSignedOut) {
		return storesync.Credentials{}, storesync.ErrInput
	}
	if err != nil {
		return storesync.Credentials{}, err
	}
	if resp.User.Username == "" {
		return storesync.Credentials{}, errors.New("itch: a profile without a username")
	}
	return storesync.Credentials{Name: resp.User.Username, Secret: token}, nil
}

// listed is a game on one of itch.io's lists: a key to it, or its place in
// a bundle.
type listed struct {
	GameID int64           `json:"game_id"`
	Game   json.RawMessage `json:"game"` // game, or null for one no longer there
}

type game struct {
	Title          string `json:"title"`
	Classification string `json:"classification"`
	CoverURL       string `json:"cover_url"`
}

type ownedKey struct {
	ID int64 `json:"id"`
	listed
}

type bundleKey struct {
	BundleID int64 `json:"bundle_id"`
}

// Games lists the games the account has keys for, newest first, then those
// it could claim from its bundles. itch.io leaves out those no longer
// published.
func (a *Account) Games(ctx context.Context, token string, _ func(string) error) ([]storesync.Game, error) {
	keys, err := pages(ctx, a, token, "/profile/owned-keys", "owned_keys", func(k ownedKey) int64 { return k.ID })
	if err != nil {
		return nil, err
	}
	bundles, err := rows[bundleKey](ctx, a, token, "/profile/owned-bundles", "bundle_keys")
	if errors.Is(err, storesync.ErrSignedOut) {
		// The token was just taken for the keys: it's the list.
		return nil, errors.New("itch: the bundles are refused")
	}
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	var games []storesync.Game
	add := func(l listed, bundled bool) error {
		if l.GameID <= 0 {
			return errors.New("itch: a game without its ID")
		}
		var g *game
		if err := json.Unmarshal(l.Game, &g); err != nil {
			return fmt.Errorf("itch: a game's details: %w", err)
		}
		if g == nil || !isGame(g.Classification) || seen[l.GameID] {
			return nil
		}
		seen[l.GameID] = true
		id := strconv.FormatInt(l.GameID, 10)
		games = append(games, storesync.Game{ID: id, Name: strings.TrimSpace(g.Title), IGDBUIDs: []string{id}, CoverURL: g.CoverURL, Bundled: bundled})
		return nil
	}
	for _, k := range keys {
		if k.ID <= 0 {
			return nil, errors.New("itch: a key without its ID")
		}
		if err := add(k.listed, false); err != nil {
			return nil, err
		}
	}
	read := map[int64]bool{}
	for _, b := range bundles {
		if b.BundleID <= 0 {
			return nil, errors.New("itch: a bundle without its ID")
		}
		if read[b.BundleID] {
			continue
		}
		read[b.BundleID] = true
		in, err := pages(ctx, a, token, fmt.Sprintf("/bundles/%d/bundle-games", b.BundleID), "bundle_games", func(l listed) int64 { return l.GameID })
		if errors.Is(err, storesync.ErrSignedOut) {
			// The token was just taken for the lists: it's the bundle.
			return nil, fmt.Errorf("itch: bundle %d is refused", b.BundleID)
		}
		if err != nil {
			return nil, err
		}
		for _, l := range in {
			if err := add(l, true); err != nil {
				return nil, err
			}
		}
	}
	return games, nil
}

// rows reads the list named field at path.
func rows[T any](ctx context.Context, a *Account, token, path, field string) ([]T, error) {
	var resp map[string]json.RawMessage
	if err := a.get(ctx, token, path, &resp); err != nil {
		return nil, err
	}
	var out list[T]
	if err := json.Unmarshal([]byte(cmp.Or(string(resp[field]), "null")), &out); err != nil {
		return nil, fmt.Errorf("itch: %s: %w", field, err)
	}
	if out == nil {
		return nil, fmt.Errorf("itch: an answer without its %s", field)
	}
	return out, nil
}

// pages reads every page of the list named field at path, each row once by
// its id.
func pages[T any](ctx context.Context, a *Account, token, path, field string, id func(T) int64) ([]T, error) {
	seen := map[int64]bool{}
	var out []T
	for page := 1; page <= maxPages; page++ {
		got, err := rows[T](ctx, a, token, fmt.Sprintf("%s?page=%d&per_page=%d", path, page, perPage), field)
		if err != nil {
			return nil, err
		}
		// Pages can come back short with more to follow: only an empty one
		// is the end.
		if len(got) == 0 {
			return out, nil
		}
		news := false
		for _, r := range got {
			if !seen[id(r)] {
				seen[id(r)], news = true, true
				out = append(out, r)
			}
		}
		if !news {
			return nil, fmt.Errorf("itch: the same page of %s twice", field)
		}
	}
	return nil, fmt.Errorf("itch: more than %d pages of %s", maxPages, field)
}

// isGame tells games from the tools, assets, books, comics, soundtracks,
// mods and tabletop games itch.io also sells.
func isGame(classification string) bool {
	return classification == "game" || classification == ""
}

func (a *Account) get(ctx context.Context, token, path string, out any) error {
	_, err := a.Client.JSON(ctx, provider.Request{
		URL:     a.Base + path,
		Header:  http.Header{"Authorization": {"Bearer " + token}},
		Check:   check,
		Forbids: true,
	}, out)
	if provider.Forbidden(err) { // a bad token's answer; 401 is for none
		return fmt.Errorf("itch: %w", storesync.ErrSignedOut)
	}
	return err
}

// check refuses what isn't an answer: itch.io documents an "errors" list as
// the sign of a failure, whatever the status.
func check(body []byte) error {
	var resp struct {
		Errors list[json.RawMessage] `json:"errors"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("itch: unexpected response: %w", err)
	}
	if len(resp.Errors) > 0 {
		return errors.New("itch: the API answered with an error")
	}
	return nil
}

// list reads an array that itch.io sends as {} when it's empty
// (https://github.com/itchio/itch/issues/1549).
type list[T any] []T

func (l *list[T]) UnmarshalJSON(b []byte) error {
	if string(bytes.Join(bytes.Fields(b), nil)) == "{}" {
		*l = list[T]{}
		return nil
	}
	return json.Unmarshal(b, (*[]T)(l))
}

// apiOnly refuses a 403 that isn't JSON: it's Cloudflare stopping the
// server, and says nothing about the user's token.
type apiOnly struct{ http.RoundTripper }

func (t apiOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if err != nil || resp.StatusCode != http.StatusForbidden {
		return resp, err
	}
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind != "application/json" {
		_ = resp.Body.Close()
		return nil, provider.ErrRefused
	}
	return resp, nil
}
