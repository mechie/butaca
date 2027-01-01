package storesync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/store"
)

// Every is how often accounts are looked over for ones to read again: an
// account not read for staleAfter is, so each is about daily, a server
// restarted often included.
const (
	Every      = 12 * time.Hour
	staleAfter = 20 * time.Hour
	// spread is how long the accounts due at once are spread over.
	spread = time.Hour
)

const (
	Kind      = "store_sync"  // reads one account
	KindMatch = "store_match" // asks IGDB about a user's games
	KindCover = "store_cover" // downloads one cover
)

// SlowKinds take minutes at a store that has to be asked game by game:
// they run beside other jobs (jobs.Runner.Slow).
var SlowKinds = []string{Kind}

// syncLimit is how long reading one account may take.
const syncLimit = 30 * time.Minute

// recheck is how long a game IGDB didn't know waits before it's asked
// about again, and daily one on a wishlist that isn't out: its date moves.
const (
	recheck = 30 * 24 * time.Hour
	daily   = staleAfter
)

// matchBatch is how many games one job asks IGDB about: some 4
// requests by ID and 10 by title. More take another job, after whatever
// else waits.
const matchBatch = 500

// coverEvery spaces a library's covers out, so that other jobs run
// between them.
const coverEvery = 2 * time.Second

// Matcher finds the IGDB games of a store's (igdb.Source).
type Matcher interface {
	StoreGames(ctx context.Context, source int, uids []string) (map[string]igdb.StoreGame, error)
	GamesByTitle(ctx context.Context, titles []string, source int) (map[string]igdb.StoreGame, error)
	GamesByID(ctx context.Context, ids []int64) (map[int64]igdb.StoreGame, error)
}

// crowded are the stores where anyone publishes, so that a title says
// little: IGDB has the ID of every game it lists there, so one it doesn't
// know by its ID is another game.
var crowded = map[string]bool{"itch": true}

// Syncer reads the accounts users connect, and the files they bring. Syncs
// run one at a time (jobs.Runner), so an account is never read twice at
// once.
type Syncer struct {
	Store    *store.Store
	Shared   *store.Shared
	Queue    *jobs.Queue
	Accounts []Account
	Files    []File
	IGDB     Matcher       // nil: games stay unmatched and are tracked as custom works
	Covers   *covers.Store // nil: no covers
	Log      *slog.Logger
	Now      func() time.Time

	mu       sync.Mutex
	changing map[string]chan struct{} // by key, held while an account is connected or disconnected
	reading  map[string]*reading      // by key, the accounts being read
	loose    map[string]bool          // by key: a sync's new secret for an account gone meanwhile may still work; cleared by the next disconnect
}

// reading is an account being read.
type reading struct {
	stop context.CancelFunc
	done chan struct{} // closed when it ends
}

// read notes that the user's account at a store is being read until done,
// for a disconnect to stop it.
func (s *Syncer) read(userID int64, service string, stop context.CancelFunc) (done func()) {
	k := key(userID, service)
	r := &reading{stop: stop, done: make(chan struct{})}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reading == nil {
		s.reading = map[string]*reading{}
	}
	s.reading[k] = r
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.reading, k)
		close(r.done)
	}
}

// stopReading stops a sync of the user's account at a store, just
// disconnected, and waits for it. It says whether that leaves nothing
// signed in: the store may have been replacing the secret, in one that has
// ended since the account went too.
func (s *Syncer) stopReading(ctx context.Context, userID int64, service string) bool {
	k := key(userID, service)
	s.mu.Lock()
	r := s.reading[k]
	s.mu.Unlock()
	if r != nil {
		r.stop()
		select {
		case <-r.done:
		case <-ctx.Done():
			return false
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.loose[k]
}

// setLoose notes whether a sync's new secret for the user's account at a
// store, gone meanwhile, may still work.
func (s *Syncer) setLoose(userID int64, service string, loose bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loose == nil {
		s.loose = map[string]bool{}
	}
	s.loose[key(userID, service)] = loose
}

// hold keeps the user's account at a store from being connected and
// disconnected at once, until release: itch.io gives the same token again,
// so a new sign-in could be saved with one that's about to be revoked.
func (s *Syncer) hold(ctx context.Context, userID int64, service string) (release func(), err error) {
	k := key(userID, service)
	s.mu.Lock()
	if s.changing == nil {
		s.changing = map[string]chan struct{}{}
	}
	held, ok := s.changing[k]
	if !ok {
		held = make(chan struct{}, 1)
		s.changing[k] = held
	}
	s.mu.Unlock()
	release = func() { <-held }
	select {
	case held <- struct{}{}: // free: ctx only limits the wait
		return release, nil
	default:
	}
	select {
	case held <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Syncer) account(service string) Account {
	i := slices.IndexFunc(s.Accounts, func(a Account) bool { return a.Service() == service })
	if i < 0 {
		return nil
	}
	return s.Accounts[i]
}

func (s *Syncer) file(service string) File {
	i := slices.IndexFunc(s.Files, func(f File) bool { return f.Service() == service })
	if i < 0 {
		return nil
	}
	return s.Files[i]
}

// CanConnect says whether a store has an account to connect, and CanImport
// whether it takes a file.
func (s *Syncer) CanConnect(service string) bool { return s.account(service) != nil }
func (s *Syncer) CanImport(service string) bool  { return s.file(service) != nil }

// typed is an account connected with what the user types; nil: it isn't.
func (s *Syncer) typed(service string) Typed {
	a, _ := s.account(service).(Typed)
	return a
}

// CanType says whether typing something connects a store's account.
func (s *Syncer) CanType(service string) bool { return s.typed(service) != nil }

// CanWish says whether the wishlist of a store's account can be read.
func (s *Syncer) CanWish(service string) bool {
	_, ok := s.account(service).(Wisher)
	return ok
}

// SetWishlist turns reading the wishlist of the user's account on or off,
// and reads it at once.
func (s *Syncer) SetWishlist(ctx context.Context, userID int64, service string, on bool) error {
	if !s.CanWish(service) {
		return ErrService
	}
	return s.Shared.Together(ctx, func(ctx context.Context) error {
		if err := s.Store.SetStoreWishlist(ctx, userID, service, on); err != nil || !on {
			return err
		}
		return s.SyncNow(ctx, userID, service)
	})
}

type job struct {
	UserID  int64  `json:"user_id"`
	Service string `json:"service,omitempty"`
}

func userKey(userID int64) string { return "user:" + strconv.FormatInt(userID, 10) }

func key(userID int64, service string) string { return userKey(userID) + ":" + service }

// Handlers returns the job handlers to register with a jobs.Runner.
func (s *Syncer) Handlers() map[string]jobs.Handler {
	return map[string]jobs.Handler{Kind: s.sync, KindMatch: s.match, KindCover: s.cover}
}

// Schedule queues the accounts due to be read again, but signed-out ones,
// and the games due to be asked about again. Run it every Every.
func (s *Syncer) Schedule(ctx context.Context) error {
	now := s.now()
	due, err := s.Shared.StoresToSync(ctx, now.Add(-staleAfter))
	if err != nil {
		return err
	}
	for _, a := range due {
		if !s.CanConnect(a.Service) {
			continue
		}
		at := now.Add(rand.N(spread)) // #nosec G404 -- spreads load, no secret
		if err := s.Queue.Enqueue(ctx, Kind, key(a.UserID, a.Service), job{a.UserID, a.Service}, at); err != nil {
			return err
		}
	}
	if s.IGDB == nil {
		return nil
	}
	users, err := s.Shared.StoreUsersToMatch(ctx, now.Add(-recheck), now.Add(-daily))
	if err != nil {
		return err
	}
	for _, u := range users {
		if err := s.Queue.Enqueue(ctx, KindMatch, userKey(u), job{UserID: u}, now.Add(rand.N(spread))); err != nil { // #nosec G404 -- spreads load, no secret
			return err
		}
	}
	return nil
}

// ErrService: the store has nothing of the kind.
var ErrService = errors.New("no such store to connect")

// Connect signs the user in to a store with what they typed or pasted, in
// place of any account there, and queues its first sync. ErrInput: it
// isn't what the store needs, or was refused; ErrService: there's no such
// store. Any other error is the store's, which isn't answering, or
// Butaca's own in saving the account and queuing the sync, both or
// neither.
func (s *Syncer) Connect(ctx context.Context, userID int64, service, input string) error {
	a := s.typed(service)
	if a == nil {
		return ErrService
	}
	return s.connect(ctx, userID, service, func() (Credentials, error) { return a.Connect(ctx, input) })
}

// SignIn is the store's sign-in on its own site; nil: it has none.
func (s *Syncer) SignIn(service string) SignIn {
	a, _ := s.account(service).(SignIn)
	return a
}

// SignedIn is Connect for a user back from the store's own site.
func (s *Syncer) SignedIn(ctx context.Context, userID int64, service, code, verifier string) error {
	a := s.SignIn(service)
	if a == nil {
		return ErrService
	}
	return s.connect(ctx, userID, service, func() (Credentials, error) { return a.SignedIn(ctx, code, verifier) })
}

// connect saves what signing in to a store gives.
func (s *Syncer) connect(ctx context.Context, userID int64, service string, signIn func() (Credentials, error)) error {
	release, err := s.hold(ctx, userID, service)
	if err != nil {
		return err
	}
	defer release()
	c, err := signIn()
	if err != nil {
		return plain(err, ErrInput)
	}
	if c.Secret == "" {
		return fmt.Errorf("%s: connected without a secret", service)
	}
	ctx = context.WithoutCancel(ctx) // answered in time: both or neither
	return s.Shared.Together(ctx, func(ctx context.Context) error {
		if err := s.Store.ConnectStore(ctx, userID, service, c.Name, c.Secret); err != nil {
			return err
		}
		return s.SyncNow(ctx, userID, service)
	})
}

// SyncNow queues a sync of the user's account at once, a signed-out one's
// too: the store may take it again.
func (s *Syncer) SyncNow(ctx context.Context, userID int64, service string) error {
	if !s.CanConnect(service) {
		return ErrService
	}
	return s.Queue.EnqueueNow(ctx, Kind, key(userID, service), job{userID, service})
}

// endLimit is how long a store has to end a sign-in, after any sync's end:
// Epic takes some four requests, two seconds apart.
const endLimit = 25 * time.Second

// Disconnect forgets the user's account at a store, or the games they
// brought from it: none counts as owned there any more. A sync of it is
// stopped, and saves nothing. The sign-in is then ended at the store, if it has
// a way: ended is false if that didn't work, or not for the one a sync was
// just replacing it with. Those replaced before aren't looked at.
func (s *Syncer) Disconnect(ctx context.Context, userID int64, service string) (ended bool, err error) {
	release, err := s.hold(ctx, userID, service)
	if err != nil {
		return false, err
	}
	defer release()
	secret, err := s.forget(ctx, userID, service)
	if err != nil {
		return false, err
	}
	// Seen through even if the user leaves: there's no trying again later.
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), endLimit)
	defer cancel()
	return s.endAll(limited, userID, service, secret), nil
}

// forget deletes the user's account at a store, and returns its secret. A
// sync of it may go on, and end, before endAll.
func (s *Syncer) forget(ctx context.Context, userID int64, service string) (secret string, err error) {
	s.setLoose(userID, service, false) // before the account goes: from then on a sync may leave one
	return s.Store.DisconnectStore(ctx, userID, service)
}

// endAll ends what an account just forgotten may have left at the store:
// the sync of it, the secret that one was given, and its own.
func (s *Syncer) endAll(ctx context.Context, userID int64, service, secret string) bool {
	ended := s.stopReading(ctx, userID, service)
	if secret != "" && !s.end(ctx, userID, service, secret) {
		ended = false
	}
	return ended
}

// end tells the store that secret, which isn't kept, is over. It says
// whether that worked, or the store has no way to be told. It can't for one
// a restored backup left out, which the store may still take.
func (s *Syncer) end(ctx context.Context, userID int64, service, secret string) bool {
	a, ok := s.account(service).(Ender)
	if !ok {
		return true
	}
	if secret == db.NoSignIn {
		return false
	}
	if err := a.End(ctx, secret); err != nil {
		s.Log.Warn("ending the sign-in at a store", "service", service, "user", userID, "err", err)
		return false
	}
	return true
}

// Import adds the games of a file the user brought, and says how many it
// had. ErrInput: it isn't the store's; ErrNothing: it is, but has none.
func (s *Syncer) Import(ctx context.Context, userID int64, service string, data []byte) (int, error) {
	f := s.file(service)
	if f == nil {
		return 0, ErrService
	}
	games, err := f.Read(data)
	if err != nil {
		return 0, plain(err, ErrInput)
	}
	if len(games) == 0 {
		return 0, ErrNothing
	}
	return len(games), s.Shared.Together(ctx, func(ctx context.Context) error {
		if err := s.Store.ImportStoreGames(ctx, userID, service, owned(games), s.now()); err != nil {
			return err
		}
		return s.identify(ctx, userID)
	})
}

// State is how the user's account at a store is doing.
type State string

const (
	None      State = "none"       // not connected, nor any file brought
	Syncing   State = "syncing"    // being read, or about to be
	OK        State = "ok"         // read, or its file brought
	Failed    State = "failed"     // the last sync didn't work; one is tried again by itself
	SignedOut State = "signed_out" // the store no longer takes the credentials
	Private   State = "private"    // the account hides its games
)

// Status is a store as Settings shows it.
type Status struct {
	Service string
	Account bool // it's connected, rather than its file brought
	State   State
	Reading bool      // a sync is under way, which State doesn't say of one signed out
	Name    string    // the account's; "": not known
	Synced  time.Time // when it was last read whole, or its file brought; zero: never
	// CanWish: the account's wishlist can be read; Wishlist: and is.
	CanWish, Wishlist bool
	NoWishlist        bool // the last sync read the games and not the wishlist
	store.StoreCounts
}

// Statuses are how the user's stores are doing: every one that can be
// connected or brought here, in the order of store.Services. Steam isn't
// one of them.
func (s *Syncer) Statuses(ctx context.Context, userID int64) ([]Status, error) {
	accounts, err := s.Store.StoreAccounts(ctx, userID)
	if err != nil {
		return nil, err
	}
	counts := map[string]store.StoreCounts{}
	if len(accounts) > 0 { //nomutant:conditionals-boundary only saves counting for no one
		if counts, err = s.Store.StoreCounts(ctx, userID); err != nil {
			return nil, err
		}
	}
	var out []Status
	for _, service := range store.Services {
		if !s.CanConnect(service) && !s.CanImport(service) {
			continue
		}
		st := Status{Service: service, State: None}
		if i := slices.IndexFunc(accounts, func(a store.StoreAccount) bool { return a.Service == service }); i >= 0 {
			a := accounts[i]
			st.Account, st.Name, st.Synced, st.StoreCounts = a.Connected, a.Name, a.Synced, counts[service]
			if st.State, st.Reading, err = s.state(ctx, userID, a); err != nil {
				return nil, err
			}
			st.CanWish, st.Wishlist = a.Connected && s.CanWish(service), a.Wishlist
			st.NoWishlist = st.CanWish && a.Unwished && st.State == OK
		}
		out = append(out, st)
	}
	return out, nil
}

// state is how an account is doing, and whether it's being read.
func (s *Syncer) state(ctx context.Context, userID int64, a store.StoreAccount) (st State, reading bool, err error) {
	if !a.Connected {
		return OK, false, nil
	}
	j, _, err := s.Queue.Latest(ctx, Kind, key(userID, a.Service))
	if err != nil {
		return "", false, err
	}
	reading = j.Pending && !j.Waiting && j.LastError == ""
	switch {
	case a.SignedOut: // until a sync gets in again
		return SignedOut, reading, nil
	case reading:
		return Syncing, true, nil
	case j.LastError == ErrPrivate.Error():
		return Private, false, nil
	case j.LastError != "":
		return Failed, false, nil
	}
	return OK, false, nil
}

// plain is a connector's error to keep: a sentinel it wraps as itself,
// which the pages compare with, else the error.
func plain(err error, sentinels ...error) error {
	for _, sentinel := range sentinels {
		if errors.Is(err, sentinel) {
			return sentinel
		}
	}
	return err
}

// sync reads one account's games. What it read is saved only if the
// account is still the one it read: the user may have disconnected it, or
// signed in again, which queued its own.
func (s *Syncer) sync(ctx context.Context, payload json.RawMessage) error {
	var j job
	if err := json.Unmarshal(payload, &j); err != nil {
		return jobs.Permanent(err)
	}
	a := s.account(j.Service)
	if a == nil {
		return jobs.Permanent(ErrService)
	}
	limited, cancel := context.WithTimeout(ctx, syncLimit)
	defer cancel()
	// Before the secret is asked for: whoever deletes it then finds the sync.
	done := s.read(j.UserID, j.Service, cancel)
	defer done()
	secret, err := s.Store.StoreSecret(ctx, j.UserID, j.Service)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	renew := func(renewed string) error {
		if renewed == "" {
			return errors.New("renewed with no secret")
		}
		// Kept even as the server stops: the store may have dropped the old one.
		err := s.Store.RenewStoreSecret(context.WithoutCancel(ctx), j.UserID, j.Service, secret, renewed)
		if errors.Is(err, store.ErrNotFound) {
			// Disconnected meanwhile, or signed in again: no one else has it.
			ending, cancel := context.WithTimeout(context.WithoutCancel(ctx), endLimit)
			defer cancel()
			if !s.end(ending, j.UserID, j.Service, renewed) {
				s.setLoose(j.UserID, j.Service, true)
			}
		}
		if err == nil {
			secret = renewed
		}
		return err
	}
	games, err := a.Games(limited, secret, renew)
	if err != nil {
		return s.failed(ctx, j, secret, err)
	}
	err = s.Store.SaveStoreGames(ctx, j.UserID, j.Service, secret, owned(games), s.now())
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	s.Log.Info("store sync", "service", j.Service, "user", j.UserID, "games", len(games))
	s.syncWishes(limited, a, j, func() string { return secret }, renew)
	return s.identify(ctx, j.UserID)
}

// syncWishes reads the account's wishlist, if the user wants it. It's an
// extra: without it, the sync has still worked, and the next one tries
// again.
func (s *Syncer) syncWishes(ctx context.Context, a Account, j job, secret func() string, renew func(string) error) {
	w, ok := a.(Wisher)
	if !ok {
		return
	}
	n, err := func() (int, error) {
		account, err := s.Store.StoreAccount(ctx, j.UserID, j.Service)
		if err != nil || !account.Wishlist {
			return 0, err
		}
		wishes, err := w.Wishes(ctx, secret(), renew)
		if err != nil {
			return 0, err
		}
		list := make([]store.StoreWish, len(wishes))
		for i, x := range wishes {
			list[i] = store.StoreWish(x)
		}
		return len(list), s.Store.SaveStoreWishes(ctx, j.UserID, j.Service, secret(), list, s.now())
	}()
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, context.Canceled): // the user changed it meanwhile
	case err != nil:
		s.Log.Warn("store sync: wishlist not read", "service", j.Service, "user", j.UserID, "err", err)
	default:
		s.Log.Info("store wishlist", "service", j.Service, "user", j.UserID, "games", n)
	}
}

// failed is what a sync that couldn't read an account ends with. Nothing
// it knew has changed; one the user disconnected or signed in to again
// meanwhile has nothing to say.
func (s *Syncer) failed(ctx context.Context, j job, secret string, err error) error {
	now, serr := s.Store.StoreSecret(ctx, j.UserID, j.Service)
	switch {
	case errors.Is(serr, store.ErrNotFound) || serr == nil && now != secret:
		return nil
	case serr != nil:
		return serr
	}
	err = plain(err, ErrSignedOut, ErrPrivate)
	switch {
	case errors.Is(err, ErrSignedOut):
		if serr := s.Store.SetStoreSignedOut(ctx, j.UserID, j.Service, secret); serr != nil && !errors.Is(serr, store.ErrNotFound) {
			return serr
		}
		return jobs.Permanent(err)
	case errors.Is(err, ErrPrivate):
		return jobs.Permanent(err)
	}
	return err
}

func owned(games []Game) []store.StoreOwned {
	out := make([]store.StoreOwned, len(games))
	for i, g := range games {
		out[i] = store.StoreOwned(g)
	}
	return out
}

// identify queues what a changed list needs: asking IGDB which games they
// are, then their covers.
func (s *Syncer) identify(ctx context.Context, userID int64) error {
	if s.IGDB == nil {
		return s.queueCovers(ctx, userID)
	}
	return s.Queue.EnqueueNow(ctx, KindMatch, userKey(userID), job{UserID: userID})
}
