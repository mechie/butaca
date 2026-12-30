// Package storesync keeps the games a user owns on stores other than Steam
// (which has its own, internal/steamsync): each store is an Account that
// can be asked again, or a File the user brings.
package storesync

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrInput: what the user typed or brought isn't what the store needs.
	ErrInput = errors.New("not what the store needs")
	// ErrNothing: it's what the store gives, with no games to add.
	ErrNothing = errors.New("no games to add")
	// ErrSignedOut: the store no longer takes the saved credentials, and
	// only the user can give new ones.
	ErrSignedOut = errors.New("signed out of the store")
	// ErrPrivate: the account hides its games.
	ErrPrivate = errors.New("the account's games are private")
)

// Game is one game an account owns.
type Game struct {
	ID         string // the store's own, stable between syncs
	Name       string
	Minutes    int64     // lifetime playtime; 0: none, or the store doesn't say
	LastPlayed time.Time // zero: never, or the store doesn't say
	// IGDBUIDs are what IGDB's external_games may know it by at this
	// store, best first; empty: matched by name alone.
	IGDBUIDs []string
	// IGDBID is the IGDB game, for a connector that knows it; 0: looked up.
	IGDBID int64
	// CoverURL is the store's own cover, for when IGDB has none; "": none.
	// Its host is listed in registry.StoreCoverHosts.
	CoverURL string
	// Bundled: owned as part of a bundle, and never claimed on its own. It
	// counts as owned for a game in the library, but isn't offered as one
	// to add. A game listed both ways isn't bundled.
	Bundled bool
}

// Wish is a game on an account's wishlist.
type Wish struct {
	ID       string // the store's own, stable between syncs
	Name     string
	Added    time.Time // zero: the store doesn't say
	Coming   bool      // not out there yet
	Release  time.Time // there; zero: the store gives no day
	IGDBUIDs []string  // as Game's
	CoverURL string    // as Game's
}

// Credentials are a signed-in account. Secret is the connector's own to
// read; it's never logged, exported or shown.
type Credentials struct {
	Name   string // shown in Settings
	Secret string
}

// Account is a store whose library can be read again without the user, who
// connects it as Typed or SignIn say.
type Account interface {
	Service() string // a key of store.Services
	// Games lists everything the account owns: the whole list, or an
	// error. A store that replaces its secret on use calls renewed with the
	// new one before going on, and stops if that fails.
	Games(ctx context.Context, secret string, renewed func(secret string) error) ([]Game, error)
}

// Wisher is an Account whose wishlist can be read too.
type Wisher interface {
	Account
	// Wishes lists the whole wishlist, or an error; renewed is as for Games.
	Wishes(ctx context.Context, secret string, renewed func(secret string) error) ([]Wish, error)
}

// Typed is an Account connected with what the user types or pastes here.
type Typed interface {
	Account
	// Connect turns that into credentials, checking them with the store.
	// ErrInput: they aren't, or the store refused them. Any other error:
	// the store isn't answering.
	Connect(ctx context.Context, input string) (Credentials, error)
}

// SignIn is an Account the user signs in to on the store's own site
// (OAuth's authorization code with PKCE), typing nothing here.
type SignIn interface {
	Account
	// SignInURL is where the user's browser goes to sign in. It comes back
	// to origin, this Butaca's address, at
	// /settings/stores/<service>/callback, with state and a code.
	SignInURL(origin, state, challenge string) string
	// SignedIn turns the code into credentials, with the verifier the
	// challenge was made from. ErrInput: the store refused it.
	SignedIn(ctx context.Context, code, verifier string) (Credentials, error)
}

// Ender is an Account that can be told a sign-in is over.
type Ender interface {
	Account
	// End makes the store stop taking secret. One it no longer takes is no
	// error; one that may still work is.
	End(ctx context.Context, secret string) error
}

// File is a store whose library the user brings, as text pasted or a file.
// What it brings adds to what was brought before, or updates it: a file may
// be one page of several, so a game missing from it says nothing.
// Disconnecting is what clears them, and the user can untick any in Owned on.
type File interface {
	Service() string
	// Read lists the games in data, one or more pages of text. ErrInput: it isn't the store's.
	Read(data []byte) ([]Game, error)
}
