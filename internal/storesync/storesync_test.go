package storesync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/store"
)

const imageBase = "https://images.igdb.com/igdb/image/upload/t_cover_big_2x/"

// IGDB's image host, answered in this process: good.jpg is a picture,
// bad.jpg isn't one, down.jpg fails, moved.jpg is a picture once whileMoved
// has run, and anything else is missing.
func init() { http.DefaultTransport = imageHost{next: http.DefaultTransport} }

type imageHost struct{ next http.RoundTripper }

var whileMoved func() // TestCover's alone

func (h imageHost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "images.igdb.com" {
		return h.next.RoundTrip(r)
	}
	res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r, Body: http.NoBody}
	name := filepath.Base(r.URL.Path)
	if name == "moved.jpg" {
		whileMoved()
	}
	switch name {
	case "down.jpg":
		res.StatusCode = http.StatusForbidden
	case "good.jpg", "moved.jpg":
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 264, 352))); err != nil {
			return nil, err
		}
		res.Body = io.NopCloser(&buf)
	case "bad.jpg":
		res.Body = io.NopCloser(strings.NewReader("not a picture"))
	default:
		res.StatusCode = http.StatusNotFound
	}
	return res, nil
}

type fakeAccount struct {
	service   string
	games     []Game
	err       error
	renews    string // the secret it's replaced with on use
	secrets   []string
	limit     time.Duration // how long it was given
	meanwhile func()        // while the store lists the games
	endless   bool          // it lists them until it's stopped
	signing   func()        // while the store signs in
}

func (f *fakeAccount) Service() string { return f.service }

func (f *fakeAccount) Connect(_ context.Context, input string) (Credentials, error) {
	if f.signing != nil {
		f.signing()
	}
	switch input {
	case "bad":
		return Credentials{}, fmt.Errorf("reading it: %w", ErrInput)
	case "down":
		return Credentials{}, errors.New("no route")
	case "nothing":
		return Credentials{}, nil
	}
	name, secret, _ := strings.Cut(input, ":")
	return Credentials{Name: name, Secret: secret}, nil
}

func (f *fakeAccount) Games(ctx context.Context, secret string, renewed func(string) error) ([]Game, error) {
	if at, ok := ctx.Deadline(); ok {
		f.limit = time.Until(at)
	}
	f.secrets = append(f.secrets, secret)
	if f.meanwhile != nil {
		f.meanwhile()
	}
	if f.endless {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.renews != "" {
		if err := renewed(f.renews); err != nil {
			return nil, err
		}
	}
	return f.games, f.err
}

// fakeWisher is a fakeAccount with a wishlist.
type fakeWisher struct {
	fakeAccount
	wishes  []Wish
	wishErr error
	renewsW string // as renews, for the wishlist
	wished  []string
	between func() // while the store lists it
}

func (f *fakeWisher) Wishes(_ context.Context, secret string, renewed func(string) error) ([]Wish, error) {
	f.wished = append(f.wished, secret)
	if f.between != nil {
		f.between()
	}
	if f.renewsW != "" {
		if err := renewed(f.renewsW); err != nil {
			return nil, err
		}
	}
	return f.wishes, f.wishErr
}

type fakeFile struct{}

func (fakeFile) Service() string { return "battlenet" }

func (fakeFile) Read(data []byte) ([]Game, error) {
	if string(data) == "bad" {
		return nil, ErrInput
	}
	var out []Game
	for _, id := range strings.Fields(string(data)) {
		out = append(out, Game{ID: id, Name: "Game " + id, IGDBID: 7100})
	}
	return out, nil
}

type fakeIGDB struct {
	byUID   map[string]igdb.StoreGame
	byTitle map[string]igdb.StoreGame
	asked   []string
	err     error
}

func (f *fakeIGDB) StoreGames(_ context.Context, source int, uids []string) (map[string]igdb.StoreGame, error) {
	f.asked = append(f.asked, fmt.Sprintf("%d: %s", source, strings.Join(uids, ",")))
	return f.byUID, f.err
}

func (f *fakeIGDB) GamesByTitle(_ context.Context, titles []string, source int) (map[string]igdb.StoreGame, error) {
	if len(titles) > 5 {
		titles = titles[:1]
	}
	f.asked = append(f.asked, fmt.Sprintf("titles at %d: %s", source, strings.Join(titles, ",")))
	return f.byTitle, f.err
}

func (f *fakeIGDB) GamesByID(_ context.Context, ids []int64) (map[int64]igdb.StoreGame, error) {
	f.asked = append(f.asked, fmt.Sprint("covers ", ids))
	return map[int64]igdb.StoreGame{7100: {ID: 7100, CoverURL: imageBase + "good.jpg", Release: "2027", Quarter: 3}}, f.err
}

type world struct {
	*Syncer
	t      *testing.T
	gog    *fakeWisher
	itch   *fakeAccount
	igdb   *fakeIGDB
	runner *jobs.Runner
	log    *bytes.Buffer
	u      int64
	clock  time.Time
	left   chan bool // what disconnecting says once it's done
}

func setup(t *testing.T) *world {
	t.Helper()
	d := dbtest.Migrated(t)
	w := &world{t: t, gog: &fakeWisher{fakeAccount: fakeAccount{service: "gog"}}, itch: &fakeAccount{service: "itch"}, igdb: &fakeIGDB{}, log: &bytes.Buffer{},
		clock: time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)}
	now := func() time.Time { return w.clock }
	log := slog.New(slog.NewTextHandler(w.log, nil))
	q := &jobs.Queue{DB: d, Now: now}
	w.Syncer = &Syncer{Store: &store.Store{DB: d}, Shared: &store.Shared{DB: d}, Queue: q, Accounts: []Account{w.gog, w.itch}, Files: []File{fakeFile{}},
		IGDB: w.igdb, Covers: covers.New(t.TempDir(), "test", log), Log: log, Now: now}
	w.runner = &jobs.Runner{Queue: q, Handlers: w.Handlers(), Log: log}
	w.u = w.user("alex@example.com")
	return w
}

func (w *world) disconnect(userID int64, service string) {
	w.t.Helper()
	ended, err := w.Disconnect(w.t.Context(), userID, service)
	w.ok(err)
	if !ended {
		w.t.Errorf("%s: the sign-in goes on", service)
	}
}

// disconnecting is disconnect during a sync, which it waits for: it goes on
// once the account is gone.
func (w *world) disconnecting(userID int64, service string) {
	w.t.Helper()
	w.left = make(chan bool, 1)
	go func() {
		ended, err := w.Disconnect(w.t.Context(), userID, service)
		if err != nil {
			w.t.Error(err)
		}
		w.left <- ended
	}()
	for {
		_, err := w.Store.StoreSecret(w.t.Context(), userID, service)
		if errors.Is(err, store.ErrNotFound) {
			return
		}
		w.ok(err)
		time.Sleep(time.Millisecond)
	}
}

func (w *world) user(login string) int64 {
	w.t.Helper()
	u, err := w.Shared.EnsureUser(w.t.Context(), login, "")
	w.ok(err)
	return u.ID
}

func (w *world) ok(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// run runs what's due now.
func (w *world) run() {
	w.t.Helper()
	for {
		ran, err := w.runner.RunOne(w.t.Context())
		w.ok(err)
		if !ran {
			return
		}
	}
}

func (w *world) status(service string) Status {
	w.t.Helper()
	list, err := w.Statuses(w.t.Context(), w.u)
	w.ok(err)
	i := slices.IndexFunc(list, func(s Status) bool { return s.Service == service })
	if i < 0 {
		w.t.Fatalf("no status for %s in %+v", service, list)
	}
	return list[i]
}

func (w *world) state(what string, want State) {
	w.t.Helper()
	if got := w.status("gog").State; got != want {
		w.t.Errorf("%s: %s, want %s", what, got, want)
	}
}

func (w *world) secret() string {
	secret, _ := w.Store.StoreSecret(w.t.Context(), w.u, "gog")
	return secret
}

func TestSync(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	if l, err := w.Statuses(ctx, w.u); err != nil || len(l) != 3 || l[0] != (Status{Service: "gog", State: None}) || l[1].Service != "itch" || l[2].Service != "battlenet" {
		t.Errorf("statuses %+v, %v", l, err)
	}
	played := w.clock.Add(-48 * time.Hour)
	w.gog.games = []Game{{ID: "1", Name: "Fog Lamp", Minutes: 90, LastPlayed: played, IGDBUIDs: []string{"u1", "u2"}}, {ID: "2", Name: "Moss Circuit", IGDBUIDs: []string{"u3"}},
		{ID: "3", Name: "Kite Season", IGDBID: 7100}, {ID: "4", Name: "Dune Post"}}
	w.igdb.byUID = map[string]igdb.StoreGame{"u2": {ID: 7001, CoverURL: imageBase + "good.jpg"}}
	w.igdb.byTitle = map[string]igdb.StoreGame{"Moss Circuit": {ID: 7002, CoverURL: imageBase + "bad.jpg"}}
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.state("just connected", Syncing)
	w.run()
	if st := w.status("gog"); st.State != OK || !st.Account || st.Name != "alex" || !st.Synced.Equal(w.clock) || st.StoreCounts != (store.StoreCounts{Games: 4, Untracked: 4}) {
		t.Errorf("status %+v", st)
	}
	if want := []string{"covers [7100]", "5: u1,u2,u3", "titles at 5: Dune Post,Moss Circuit"}; !slices.Equal(w.igdb.asked, want) {
		t.Errorf("asked %q, want %q", w.igdb.asked, want)
	}
	if w.gog.limit.Round(time.Minute) != 30*time.Minute {
		t.Errorf("the store had %s to answer", w.gog.limit)
	}
	if !strings.Contains(w.log.String(), "asked=4 matched=3") {
		t.Errorf("logged %s", w.log)
	}
	w.clock = w.clock.Add(time.Minute)
	w.run() // the covers, spread out
	games, err := w.Store.UntrackedGames(ctx, w.u, "gog")
	w.ok(err)
	got := map[string]int64{}
	for _, g := range games {
		got[g.Name] = g.IGDBID
		if (g.Cover != "") != (g.Name == "Fog Lamp" || g.Name == "Kite Season") {
			t.Errorf("%s has cover %q", g.Name, g.Cover)
		}
	}
	if !maps.Equal(got, map[string]int64{"Fog Lamp": 7001, "Moss Circuit": 7002, "Kite Season": 7100, "Dune Post": 0}) {
		t.Errorf("matched %v", got)
	}
	if g := games[0]; g.Name != "Fog Lamp" || g.Minutes != 90 || !g.LastPlayed.Equal(played) {
		t.Errorf("first %+v", g)
	}

	// Not again the same day; the next, and IGDB only about what's new.
	w.ok(w.Schedule(ctx))
	w.clock = w.clock.Add(spread)
	w.run()
	if len(w.gog.secrets) != 1 {
		t.Errorf("read %d times in a day", len(w.gog.secrets))
	}
	w.igdb.asked = nil
	w.log.Reset()
	w.gog.games = nil
	w.clock = w.clock.Add(staleAfter)
	w.ok(w.Schedule(ctx))
	w.state("scheduled", OK)
	w.clock = w.clock.Add(spread)
	w.run()
	if st := w.status("gog"); len(w.gog.secrets) != 2 || st.State != OK || st.Games != 0 {
		t.Errorf("read %d times; an emptied library %+v", len(w.gog.secrets), st)
	}
	if len(w.igdb.asked) != 0 || strings.Contains(w.log.String(), "matched") {
		t.Errorf("asked again %q, logged %s", w.igdb.asked, w.log)
	}
}

// Every account and user due is queued, no other, and no matching without
// IGDB.
func TestSchedule(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	other := w.user("robin@example.com")
	queued := func(what, want string) {
		t.Helper()
		w.ok(w.Schedule(ctx))
		var got string
		w.ok(w.Queue.DB.QueryRowContext(ctx, `SELECT coalesce(group_concat(kind || ' ' || key, ', ' ORDER BY kind, key), '') FROM jobs WHERE done_at IS NULL`).Scan(&got))
		if got != want {
			t.Errorf("%s: queued %q, want %q", what, got, want)
		}
		_, err := w.Queue.DB.ExecContext(ctx, `DELETE FROM jobs`)
		w.ok(err)
	}
	for _, u := range []int64{w.u, other} {
		w.ok(w.Store.ImportStoreGames(ctx, u, "battlenet", []store.StoreOwned{{ID: "a", Name: "Fog Lamp"}}, w.clock))
	}
	one, two := userKey(w.u), userKey(other)
	queued("files IGDB wasn't asked about", "store_match "+one+", store_match "+two)
	for _, u := range []int64{w.u, other} {
		games, err := w.Store.StoreToMatch(ctx, u, w.clock, 10)
		w.ok(err)
		w.ok(w.Store.SetStoreMatches(ctx, u, []store.StoreMatch{{Asked: games[0]}}, w.clock))
	}
	w.clock = w.clock.Add(29 * 24 * time.Hour)
	queued("asked a month ago but a day", "")
	w.clock = w.clock.Add(25 * time.Hour)
	queued("asked a month ago", "store_match "+one+", store_match "+two)

	w.Syncer.IGDB = nil
	w.ok(w.Store.ConnectStore(ctx, w.u, "gog", "", "one"))
	w.ok(w.Store.ConnectStore(ctx, w.u, "itch", "", "one"))
	w.ok(w.Store.ConnectStore(ctx, w.u, "epic", "", "one")) // its connector is gone
	queued("accounts, without IGDB", "store_sync "+one+":gog, store_sync "+one+":itch")

	_, err := w.Queue.DB.ExecContext(ctx, `ALTER TABLE jobs RENAME TO jobs_gone`)
	w.ok(err)
	if err := w.Schedule(ctx); err == nil {
		t.Error("accounts that couldn't be queued weren't an error")
	}
	w.Syncer.IGDB, w.Syncer.Accounts = w.igdb, nil
	if err := w.Schedule(ctx); err == nil {
		t.Error("matching that couldn't be queued wasn't an error")
	}
}

// A signed-out account isn't tried again; one whose state the database
// couldn't say or keep is.
func TestFailedSync(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, breaks string
		err          error
		permanent    bool
	}{
		{"signed out", "", ErrSignedOut, true},
		{"signed out, not kept", `CREATE TRIGGER broken BEFORE UPDATE OF signed_out_at ON store_accounts BEGIN SELECT raise(ABORT, 'broken'); END`, ErrSignedOut, false},
		{"private", "", ErrPrivate, true},
		{"private, the account unreadable", `ALTER TABLE store_accounts RENAME TO store_accounts_gone`, ErrPrivate, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := setup(t)
			w.ok(w.Store.ConnectStore(t.Context(), w.u, "gog", "alex", "one"))
			w.gog.err = c.err
			w.gog.meanwhile = func() {
				_, err := w.Queue.DB.ExecContext(t.Context(), c.breaks)
				w.ok(err)
			}
			err := w.sync(t.Context(), fmt.Appendf(nil, `{"user_id":%d,"service":"gog"}`, w.u))
			if err == nil || errors.Is(err, c.err) != c.permanent {
				t.Errorf("ended with %v", err)
			}
		})
	}
}

func TestConnect(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.run()
	if err := w.Connect(ctx, w.u, "gog", "bad"); err != ErrInput {
		t.Errorf("bad input: %v", err)
	}
	if err := w.Connect(ctx, w.u, "gog", "down"); err == nil || errors.Is(err, ErrInput) {
		t.Errorf("no answer: %v", err)
	}
	if err := w.Connect(ctx, w.u, "gog", "nothing"); err == nil {
		t.Error("connected without a secret")
	}
	if w.secret() != "one" || w.status("gog").State != OK {
		t.Errorf("a failed connect changed the account: %q, %+v", w.secret(), w.status("gog"))
	}
	for _, err := range []error{w.Connect(ctx, w.u, "battlenet", "x:y"), w.SignedIn(ctx, w.u, "gog", "code", "verifier"), w.SyncNow(ctx, w.u, "epic"), func() error { _, err := w.Import(ctx, w.u, "gog", nil); return err }()} {
		if err != ErrService {
			t.Errorf("a store without it: %v", err)
		}
	}
	late, cancel := context.WithCancel(ctx)
	cancel()
	w.ok(w.Connect(late, w.u, "gog", "alex:two")) // the store answered just in time
	if w.secret() != "two" || w.status("gog").State != Syncing {
		t.Errorf("connected late: %q, %+v", w.secret(), w.status("gog"))
	}
	w.disconnect(w.u, "gog")
	if st := w.status("gog"); st.State != None || st.Name != "" || w.secret() != "" {
		t.Errorf("disconnected %+v", st)
	}
}

func TestFailures(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	w.gog.games = []Game{{ID: "1", Name: "Fog Lamp"}}
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.run()
	good := w.clock
	again := func(err error) {
		t.Helper()
		w.gog.err, w.gog.secrets = err, nil
		w.clock = w.clock.Add(time.Hour)
		w.ok(w.SyncNow(ctx, w.u, "gog"))
		w.state("asked for", Syncing)
		w.run()
		if st := w.status("gog"); !st.Synced.Equal(good) || st.Games != 1 {
			t.Errorf("after %v: %+v", err, st)
		}
	}
	again(errors.New("gog: no route"))
	w.state("no answer", Failed)
	var kept string
	w.ok(w.Queue.DB.QueryRowContext(ctx, `SELECT last_error FROM jobs WHERE kind = ? AND done_at IS NULL`, Kind).Scan(&kept))
	if kept != "gog: no route" {
		t.Errorf("kept %q", kept)
	}
	w.gog.err = nil
	w.clock = w.clock.Add(time.Minute)
	w.run()
	w.state("tried again by itself", OK)
	good = w.clock

	again(fmt.Errorf("listing: %w", ErrPrivate))
	w.state("private", Private)
	w.clock = w.clock.Add(24 * time.Hour)
	w.run()
	if len(w.gog.secrets) != 1 {
		t.Errorf("a private account was read %d times", len(w.gog.secrets))
	}
	w.ok(w.Schedule(ctx))
	w.clock = w.clock.Add(spread)
	w.run()
	if len(w.gog.secrets) != 2 {
		t.Error("a private account isn't looked at the next day")
	}

	again(fmt.Errorf("renewing: %w", ErrSignedOut))
	w.state("signed out", SignedOut)
	w.ok(w.SyncNow(ctx, w.u, "gog"))
	w.state("signed out, and asked for", SignedOut)
	w.run()
	w.gog.secrets = w.gog.secrets[1:]
	w.clock = w.clock.Add(48 * time.Hour)
	w.ok(w.Schedule(ctx))
	w.clock = w.clock.Add(spread)
	w.run()
	if len(w.gog.secrets) != 1 {
		t.Errorf("a signed-out account was read %d times", len(w.gog.secrets))
	}
	w.gog.err = nil
	w.ok(w.Connect(ctx, w.u, "gog", "alex:two"))
	w.state("signed in again", Syncing)
	w.run()
	w.state("read again", OK)
}

// fakeEnder is a fakeAccount whose sign-ins can be ended.
type fakeEnder struct {
	fakeAccount
	ended  []string
	left   time.Duration // how long it was given
	endErr error
	loose  string // the secret that ending fails for; "": none
	ending func() // while the store ends it
}

func (f *fakeEnder) End(ctx context.Context, secret string) error {
	if at, ok := ctx.Deadline(); ok {
		f.left = time.Until(at)
	}
	f.ended = append(f.ended, secret)
	if f.ending != nil {
		f.ending()
	}
	if f.loose != "" && secret == f.loose {
		return errors.New("still works")
	}
	return errors.Join(ctx.Err(), f.endErr)
}

func TestDisconnectEnds(t *testing.T) {
	t.Parallel()
	w := setup(t)
	epic := &fakeEnder{fakeAccount: fakeAccount{service: "epic"}}
	w.Accounts = append(w.Accounts, epic)
	ctx := t.Context()
	w.disconnect(w.u, "epic")
	if len(epic.ended) != 0 {
		t.Errorf("ended %q, with none connected", epic.ended)
	}

	w.ok(w.Store.ConnectStore(ctx, w.u, "epic", "alex", "one"))
	gone, leave := context.WithCancel(ctx)
	epic.endErr = errors.New("no route")
	if ended, err := w.Disconnect(gone, w.u, "epic"); ended || err != nil {
		t.Errorf("a store that doesn't answer: %v, %v", ended, err)
	}
	if st := w.status("epic"); st.State != None {
		t.Errorf("still there: %+v", st)
	}
	if !strings.Contains(w.log.String(), "no route") || strings.Contains(w.log.String(), "one") {
		t.Errorf("logged %s", w.log)
	}
	if !slices.Equal(epic.ended, []string{"one"}) || epic.left <= 0 || epic.left > endLimit {
		t.Errorf("ended %q in %v", epic.ended, epic.left)
	}

	// The database refuses: the account stays, and so does its sign-in.
	epic.ended, epic.endErr = nil, nil
	w.ok(w.Store.ConnectStore(ctx, w.u, "epic", "alex", "two"))
	leave()
	if _, err := w.Disconnect(gone, w.u, "epic"); err == nil || len(epic.ended) != 0 {
		t.Errorf("not disconnected: %v, ended %q", err, epic.ended)
	}
	w.disconnect(w.u, "epic")
	if !slices.Equal(epic.ended, []string{"two"}) {
		t.Errorf("ended %q", epic.ended)
	}

	// Disconnected while it's read: what the store replaced the secret
	// with is ended too, and one that isn't is told, whichever it is.
	for loose, want := range map[string]bool{"": true, "three": false, "four": false} {
		epic.ended, epic.renews, epic.loose = nil, "four", loose
		epic.meanwhile = func() { w.disconnecting(w.u, "epic") }
		w.ok(w.Connect(ctx, w.u, "epic", "alex:three"))
		w.run()
		if ended := <-w.left; ended != want {
			t.Errorf("with %q still working, ended: %v", loose, ended)
		}
		if !slices.Equal(epic.ended, []string{"four", "three"}) || w.status("epic").State != None {
			t.Errorf("ended %q, %+v", epic.ended, w.status("epic"))
		}
	}

	// The sync has nothing more to do: it's stopped.
	epic.ended, epic.renews, epic.loose, epic.endless = nil, "", "", true
	w.ok(w.Connect(ctx, w.u, "epic", "alex:three"))
	w.run()
	if ended := <-w.left; !ended || !slices.Equal(epic.ended, []string{"three"}) {
		t.Errorf("stopped: %v, ended %q", ended, epic.ended)
	}

	// One that's kept isn't.
	epic.ended, epic.meanwhile, epic.endless = nil, nil, false
	w.ok(w.Connect(ctx, w.u, "epic", "alex:three"))
	w.run()
	if len(epic.ended) != 0 || w.status("epic").State != OK {
		t.Errorf("ended %q, %+v", epic.ended, w.status("epic"))
	}
}

// A sync that doesn't stop in time may be left with a sign-in.
func TestStopReadingGivesUp(t *testing.T) {
	t.Parallel()
	w := setup(t)
	stopped := false
	done := w.read(w.u, "epic", func() { stopped = true })
	soon, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if w.stopReading(soon, w.u, "epic") || !stopped {
		t.Errorf("took it for over; stopped: %v", stopped)
	}
	if !w.stopReading(soon, w.u, "gog") || !w.stopReading(soon, w.u+1, "epic") {
		t.Error("waited for another account's")
	}
	done()
	if !w.stopReading(soon, w.u, "epic") {
		t.Error("waited for one that's over")
	}
}

// A sync can end between the account's deletion and the look for syncs:
// what it left at the store is told all the same, for that account alone.
func TestDisconnectAfterSyncEnds(t *testing.T) {
	t.Parallel()
	for loose, want := range map[string]bool{"": true, "new": false} {
		w := setup(t)
		epic := &fakeEnder{fakeAccount: fakeAccount{service: "epic", renews: "new"}, loose: loose}
		w.Accounts = append(w.Accounts, epic)
		var secret string
		epic.meanwhile = func() {
			var err error
			secret, err = w.forget(t.Context(), w.u, "epic")
			w.ok(err)
		}
		w.ok(w.Connect(t.Context(), w.u, "epic", "alex:one"))
		w.run()
		if !slices.Equal(epic.ended, []string{"new"}) || len(w.reading) != 0 {
			t.Fatalf("the sync ended %q, and %d go on", epic.ended, len(w.reading))
		}
		if ended := w.endAll(t.Context(), w.u, "epic", secret); ended != want || !slices.Equal(epic.ended, []string{"new", "one"}) {
			t.Errorf("with %q still working, ended: %v, %q", loose, ended, epic.ended)
		}
		if !w.stopReading(t.Context(), w.u, "gog") || !w.stopReading(t.Context(), w.u+1, "epic") {
			t.Error("told for another account")
		}
		epic.meanwhile, epic.renews = nil, ""
		w.ok(w.Connect(t.Context(), w.u, "epic", "alex:two"))
		w.disconnect(w.u, "epic")
	}
}

// The last disconnect's note is cleared while the account is still there:
// what a sync leaves from then on is kept for endAll.
func TestForgetClearsFirst(t *testing.T) {
	t.Parallel()
	w := setup(t)
	w.Accounts = append(w.Accounts, &fakeEnder{fakeAccount: fakeAccount{service: "epic"}})
	w.ok(w.Connect(t.Context(), w.u, "epic", "alex:one"))
	w.setLoose(w.u, "epic", true)
	tx, err := w.Store.DB.BeginTx(t.Context(), nil) // no one else writes meanwhile
	w.ok(err)
	gone := make(chan error, 1)
	go func() {
		_, err := w.forget(t.Context(), w.u, "epic")
		gone <- err
	}()
	cleared := func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return !w.loose[key(w.u, "epic")]
	}
	for end := time.Now().Add(2 * time.Second); !cleared(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Error("not cleared before the account goes")
			break
		}
	}
	w.ok(tx.Rollback())
	w.ok(<-gone)
}

// A store may give the same secret again, so an account connected while the
// last one's is being ended would be left with one that no longer works:
// each waits for the other. Other users and stores don't.
func TestConnectAndDisconnectTakeTurns(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	epic := &fakeEnder{fakeAccount: fakeAccount{service: "epic"}}
	w.Accounts = append(w.Accounts, epic)
	other := w.user("robin@example.com")
	soon := func() context.Context {
		c, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		t.Cleanup(cancel)
		return c
	}
	w.ok(w.Connect(ctx, w.u, "epic", "alex:one"))

	epic.ending = func() {
		if err := w.Connect(soon(), w.u, "epic", "alex:one"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("connected while disconnecting: %v", err)
		}
		w.ok(w.Connect(ctx, other, "epic", "robin:two"))
		w.ok(w.Connect(ctx, w.u, "gog", "alex:three"))
	}
	w.disconnect(w.u, "epic")
	if len(epic.ended) != 1 || w.status("epic").State != None {
		t.Errorf("ended %q, %+v", epic.ended, w.status("epic"))
	}

	epic.ending = nil
	w.ok(w.Connect(ctx, w.u, "epic", "alex:one"))
	epic.signing = func() {
		if _, err := w.Disconnect(soon(), w.u, "epic"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("disconnected while connecting: %v", err)
		}
	}
	w.ok(w.Connect(ctx, w.u, "epic", "alex:four"))
	if secret, err := w.Store.StoreSecret(ctx, w.u, "epic"); secret != "four" || err != nil || len(epic.ended) != 1 {
		t.Errorf("secret %q, %v, ended %q", secret, err, epic.ended)
	}
}

// An account a restored backup signed out isn't read, and connects again.
func TestRestoredAccount(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	epic := &fakeEnder{fakeAccount: fakeAccount{service: "epic", games: []Game{{ID: "1", Name: "Fog Lamp"}}}}
	w.Accounts = append(w.Accounts, epic)
	w.ok(w.Connect(ctx, w.u, "epic", "alex:one"))
	w.run()
	restore := func() {
		_, err := w.Queue.DB.ExecContext(ctx, `UPDATE store_accounts SET secret = ?, signed_out_at = '2026-11-03T09:00:00Z'`, db.NoSignIn)
		w.ok(err)
	}
	restore()
	epic.secrets = nil
	w.ok(w.SyncNow(ctx, w.u, "epic"))
	w.run()
	if st := w.status("epic"); len(epic.secrets) != 0 || st.State != SignedOut || st.Games != 1 || st.Name != "alex" {
		t.Errorf("asked with %q, %+v", epic.secrets, st)
	}
	w.ok(w.Connect(ctx, w.u, "epic", "alex:two"))
	w.run()
	if st := w.status("epic"); !slices.Equal(epic.secrets, []string{"two"}) || st.State != OK || st.Games != 1 {
		t.Errorf("asked with %q, %+v", epic.secrets, st)
	}
	restore()
	// Its sign-in may go on, but Butaca no longer has it to end it with.
	if ended, err := w.Disconnect(ctx, w.u, "epic"); ended || err != nil || len(epic.ended) != 0 || w.status("epic").State != None {
		t.Errorf("ended: %v, %v, with %q; %+v", ended, err, epic.ended, w.status("epic"))
	}
}

// What the user does while the store answers wins over the answer.
func TestSyncMeanwhile(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		do     func(w *world) error
		renews string
		err    error
		secret string
		state  State
	}{
		{"disconnected", func(w *world) error { w.disconnecting(w.u, "gog"); return nil }, "", nil, "", None},
		{"disconnected, then renewed", func(w *world) error { w.disconnecting(w.u, "gog"); return nil }, "new", nil, "", None},
		{"disconnected, then signed out", func(w *world) error { w.disconnecting(w.u, "gog"); return nil }, "", ErrSignedOut, "", None},
		{"another account", func(w *world) error { return w.Store.ConnectStore(t.Context(), w.u, "gog", "sam", "sams") }, "", nil, "sams", OK},
		{"another account, then renewed", func(w *world) error { return w.Store.ConnectStore(t.Context(), w.u, "gog", "sam", "sams") }, "new", nil, "sams", OK},
		{"another account, then signed out", func(w *world) error { return w.Store.ConnectStore(t.Context(), w.u, "gog", "sam", "sams") }, "", ErrSignedOut, "sams", OK},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := setup(t)
			w.gog.games, w.gog.err, w.gog.renews = []Game{{ID: "1", Name: "Fog Lamp"}}, c.err, c.renews
			w.gog.meanwhile = func() { w.ok(c.do(w)) }
			w.ok(w.Connect(t.Context(), w.u, "gog", "alex:one"))
			w.run()
			if w.left != nil && !<-w.left {
				t.Error("the sign-in goes on")
			}
			if st := w.status("gog"); w.secret() != c.secret || st.State != c.state || st.Games != 0 || !st.Synced.IsZero() {
				t.Errorf("secret %q, status %+v", w.secret(), st)
			}
		})
	}
}

// A secret the store replaced is kept whatever happens next, the server
// stopping included.
func TestRenewedSecret(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	w.gog.renews = "two"
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.run()
	if w.secret() != "two" || w.status("gog").State != OK {
		t.Errorf("secret %q, %+v", w.secret(), w.status("gog"))
	}
	w.gog.renews, w.gog.err = "three", errors.New("then it broke")
	w.ok(w.SyncNow(ctx, w.u, "gog"))
	w.run()
	if w.secret() != "three" {
		t.Errorf("secret %q after a failed sync", w.secret())
	}
	w.gog.renews, w.gog.err = "four", ErrSignedOut
	w.ok(w.SyncNow(ctx, w.u, "gog"))
	w.run()
	w.state("signed out after renewing", SignedOut)

	stopping, stop := context.WithCancel(ctx)
	w.gog.renews, w.gog.err, w.gog.meanwhile = "five", nil, stop
	w.ok(w.SyncNow(ctx, w.u, "gog"))
	if _, err := w.runner.RunOne(stopping); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
	if w.secret() != "five" {
		t.Errorf("secret %q after stopping", w.secret())
	}
	if last := w.gog.secrets[len(w.gog.secrets)-1]; last != "four" {
		t.Errorf("read with %q", last)
	}
	w.gog.meanwhile = nil
	w.run()
	w.state("started again", OK)
}

func TestImport(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	for data, want := range map[string]error{"bad": ErrInput, "": ErrNothing} {
		if _, err := w.Import(ctx, w.u, "battlenet", []byte(data)); err != want {
			t.Errorf("imported %q: %v", data, err)
		}
	}
	if st := w.status("battlenet"); st.State != None {
		t.Errorf("after a refused file %+v", st)
	}
	n, err := w.Import(ctx, w.u, "battlenet", []byte("a b"))
	if err != nil || n != 2 {
		t.Errorf("imported %d, %v", n, err)
	}
	_, err = w.Import(ctx, w.u, "battlenet", []byte("c"))
	w.ok(err)
	w.run()
	w.clock = w.clock.Add(time.Minute)
	w.run()
	if st := w.status("battlenet"); st.State != OK || st.Account || !st.Synced.Equal(w.clock.Add(-time.Minute)) || st.Untracked != 1 {
		t.Errorf("status %+v", st) // all three are one IGDB game
	}
	if !slices.Equal(w.igdb.asked, []string{"covers [7100]"}) {
		t.Errorf("asked %q", w.igdb.asked)
	}
	if g, err := w.Store.UntrackedGames(ctx, w.u, ""); err != nil || len(g) != 1 || g[0].Cover == "" {
		t.Errorf("games %+v, %v", g, err)
	}
	w.ok(w.Schedule(ctx))
	w.disconnect(w.u, "battlenet")
	if st := w.status("battlenet"); st.State != None || st.Games != 0 {
		t.Errorf("removed %+v", st)
	}
}

func TestMatch(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	w.itch.games = []Game{{ID: "1", Name: "Fog Lamp", IGDBUIDs: []string{"1"}}}
	w.igdb.err = errors.New("IGDB is down")
	w.ok(w.Connect(ctx, w.u, "itch", "alex:one"))
	w.run()
	// IGDB failing isn't the store's sync failing.
	if st := w.status("itch"); st.State != OK || st.Games != 1 {
		t.Errorf("status %+v", st)
	}
	w.igdb.err, w.igdb.asked = nil, nil
	w.clock = w.clock.Add(time.Minute)
	w.run()
	// On itch.io a title says nothing the ID didn't.
	if want := []string{"30: 1"}; !slices.Equal(w.igdb.asked, want) {
		t.Errorf("asked %q, want %q", w.igdb.asked, want)
	}
	w.igdb.asked = nil
	w.clock = w.clock.Add(30*24*time.Hour + time.Second)
	w.ok(w.Schedule(ctx))
	w.clock = w.clock.Add(spread)
	w.run()
	if len(w.igdb.asked) != 1 {
		t.Errorf("asked %q a month later", w.igdb.asked)
	}

	// A large library takes several jobs.
	w.igdb.asked, w.gog.games = nil, nil
	for i := range matchBatch + 1 {
		w.gog.games = append(w.gog.games, Game{ID: fmt.Sprint("g", i), Name: fmt.Sprint("Game ", i)})
	}
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.run()
	if len(w.igdb.asked) != 2 {
		t.Errorf("asked %q", w.igdb.asked)
	}
	if due, err := w.Store.StoreToMatch(ctx, w.u, w.clock.Add(-recheck), 10); err != nil || len(due) != 0 {
		t.Errorf("%d games left, %v", len(due), err)
	}
}

// A game's own ID wins over what others of its title are.
func TestMatchByIDFirst(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	w.gog.games = []Game{{ID: "1", Name: "Fog Lamp", IGDBUIDs: []string{"u1"}}, {ID: "2", Name: "Fog Lamp"}}
	w.igdb.byUID = map[string]igdb.StoreGame{"u1": {ID: 7001}}
	w.igdb.byTitle = map[string]igdb.StoreGame{"Fog Lamp": {ID: 7002}}
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.run()
	games, err := w.Store.UntrackedGames(ctx, w.u, "")
	w.ok(err)
	got := map[string]int64{}
	for _, g := range games {
		got[g.Copies[0].GameID] = g.IGDBID
	}
	if !maps.Equal(got, map[string]int64{"1": 7001, "2": 7002}) {
		t.Errorf("matched %v", got)
	}
}

// Covers are fetched apart, one that can't be had isn't tried again, and
// no file is left that no game has.
func TestCover(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	w.Syncer.IGDB = nil
	for i, u := range []string{imageBase + "good.jpg", imageBase + "bad.jpg", imageBase + "missing.jpg", "https://elsewhere.example/a.jpg", imageBase + "down.jpg", imageBase + "moved.jpg"} {
		w.gog.games = append(w.gog.games, Game{ID: fmt.Sprint(i), Name: fmt.Sprint("Game ", i), CoverURL: u})
	}
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	ran, err := w.runner.RunOne(ctx)
	if err != nil || !ran {
		t.Fatalf("synced %v, %v", ran, err)
	}
	var apart int
	w.ok(w.Queue.DB.QueryRowContext(ctx, `SELECT unixepoch(max(run_after)) - unixepoch(min(run_after)) FROM jobs WHERE kind = ?`, KindCover).Scan(&apart))
	if apart != 5*2 {
		t.Errorf("6 covers over %d s", apart)
	}
	todo, err := w.Store.StoreCoversToFetch(ctx, w.u)
	w.ok(err)
	if len(todo) != 6 {
		t.Fatalf("%d covers to fetch", len(todo))
	}
	fetch := func(i int) error { return w.cover(ctx, fmt.Appendf(nil, `{"user_id":%d,"game":%d}`, w.u, todo[i].ID)) }
	files := func(want int) string {
		t.Helper()
		var name string
		w.ok(w.Queue.DB.QueryRowContext(ctx, `SELECT coalesce(max(cover_path), '') FROM store_games WHERE id = ?`, todo[0].ID).Scan(&name))
		got, err := filepath.Glob(filepath.Join(w.Covers.Dir, "*.jpg"))
		w.ok(err)
		got = slices.DeleteFunc(got, func(f string) bool { return strings.HasSuffix(f, "-t.jpg") })
		if len(got) != want || want == 1 && filepath.Base(got[0]) != name {
			t.Errorf("files %q, want %d, the game's %q", got, want, name)
		}
		return name
	}
	for i := range 4 {
		w.ok(fetch(i))
	}
	first := files(1)
	if err := fetch(4); err == nil {
		t.Error("a host that refused for now wasn't an error")
	}
	left, err := w.Store.StoreCoversToFetch(ctx, w.u)
	if err != nil || !slices.Equal(left, todo[4:]) {
		t.Errorf("left %+v, %v", left, err)
	}
	// Another cover takes the place of the file, unless it's another yet
	// by the time it's here.
	again := func(url string) {
		w.ok(w.Store.SetStoreMatches(ctx, w.u, []store.StoreMatch{{Asked: store.StoreUnmatched{ID: todo[0].ID, Name: "Game 0"}, CoverURL: url}}, w.clock))
	}
	again(imageBase + "b/good.jpg")
	w.ok(fetch(0))
	if second := files(1); second == first {
		t.Error("the new cover isn't the game's")
	}
	whileMoved = func() { again(imageBase + "c/good.jpg") }
	again(imageBase + "moved.jpg")
	if err := fetch(0); !errors.Is(err, store.ErrStale) {
		t.Errorf("a cover that changed meanwhile: %v", err)
	}
	files(1)
}

// Without IGDB, games keep the store's covers and wait to be asked about.
func TestWithoutIGDB(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	w.Syncer.IGDB = nil
	w.gog.games = []Game{{ID: "1", Name: "Fog Lamp", CoverURL: imageBase + "good.jpg"}, {ID: "2", Name: "Dune Post", CoverURL: "https://elsewhere.example/a.jpg"},
		{ID: "3", Name: "Kite", CoverURL: imageBase + "good.jpg", Bundled: true}}
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.run()
	w.clock = w.clock.Add(time.Minute)
	w.run()
	games, err := w.Store.UntrackedGames(ctx, w.u, "")
	if err != nil || len(games) != 2 || games[0].Cover != "" || games[1].Cover == "" || games[1].Matched {
		t.Errorf("games %+v, %v", games, err)
	}
	w.ok(w.Schedule(ctx))
	// A job left from when there was IGDB still sees to the covers.
	other := w.user("robin@example.com")
	w.ok(w.Store.ImportStoreGames(ctx, other, "battlenet", []store.StoreOwned{{ID: "a", Name: "Kite", CoverURL: imageBase + "good.jpg"}}, w.clock))
	w.ok(w.match(ctx, fmt.Appendf(nil, `{"user_id":%d}`, other)))
	var queued int
	w.ok(w.Queue.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND done_at IS NULL`, KindCover).Scan(&queued))
	if queued != 1 {
		t.Errorf("%d covers queued", queued)
	}
	w.Syncer.Covers = nil
	w.ok(w.SyncNow(ctx, w.u, "gog"))
	w.run()
	w.state("without covers", OK)
}

// Two users' accounts at a store are apart.
func TestUsers(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	other := w.user("robin@example.com")
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.ok(w.Connect(ctx, other, "gog", "robin:two"))
	w.run()
	if !slices.Equal(w.gog.secrets, []string{"one", "two"}) {
		t.Errorf("read with %q", w.gog.secrets)
	}
	w.disconnect(other, "gog")
	w.state("the other left", OK)
}

func (w *world) wishlist() store.Wishlist {
	w.t.Helper()
	l, err := w.Store.Wishlist(w.t.Context(), w.u, fuzzy.DayOf(w.clock), time.UTC)
	w.ok(err)
	return l
}

func TestWishlist(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	if !w.CanWish("gog") || w.CanWish("itch") || w.CanWish("battlenet") {
		t.Error("only GOG has a wishlist here")
	}
	if err := w.SetWishlist(ctx, w.u, "itch", true); err != ErrService {
		t.Errorf("itch.io's: %v", err)
	}
	if err := w.SetWishlist(ctx, w.u, "gog", true); err != store.ErrNotFound {
		t.Errorf("with no account: %v", err)
	}
	w.gog.wishes = []Wish{{ID: "1", Name: "Fog Lamp", IGDBUIDs: []string{"u1"}, Added: w.clock.Add(-time.Hour)}, {ID: "2", Name: "Kite Season", Coming: true, CoverURL: imageBase + "good.jpg"}, {ID: "3", Name: "Dune Post", Coming: true}}
	w.igdb.byUID = map[string]igdb.StoreGame{"u1": {ID: 7001, CoverURL: imageBase + "good.jpg"}}
	w.igdb.byTitle = map[string]igdb.StoreGame{"Dune Post": {ID: 7100, CoverURL: imageBase + "good.jpg", Release: "2027", Quarter: 2}}
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.run()
	if st := w.status("gog"); len(w.gog.wished) != 0 || !st.CanWish || st.Wishlist {
		t.Errorf("off: read %d times, %+v", len(w.gog.wished), st)
	}

	// Turned on, it's read at once, with the secret as the games left it.
	w.gog.renews = "two"
	w.ok(w.SetWishlist(ctx, w.u, "gog", true))
	w.state("turned on", Syncing)
	if w.status("gog").NoWishlist {
		t.Error("said to be missing before it's read")
	}
	w.run()
	left := func() int {
		todo, err := w.Store.StoreCoversToFetch(ctx, w.u)
		w.ok(err)
		return len(todo)
	}
	before := left()
	none, err := json.Marshal(coverJob{UserID: w.u, Game: 999, Wish: true})
	w.ok(err)
	w.ok(w.cover(ctx, none))
	if n := left(); n != before || n == 0 {
		t.Errorf("a cover no longer needed fetched another's: %d left of %d", n, before)
	}
	w.clock = w.clock.Add(time.Minute)
	w.run() // the covers
	if !slices.Equal(w.gog.wished, []string{"two"}) || !w.status("gog").Wishlist {
		t.Errorf("read with %q, %+v", w.gog.wished, w.status("gog"))
	}
	if want := []string{"5: u1", "titles at 5: Dune Post,Kite Season"}; !slices.Equal(w.igdb.asked, want) {
		t.Errorf("asked %q, want %q", w.igdb.asked, want)
	}
	l := w.wishlist()
	if len(l.Offered) != 1 || len(l.Coming) != 2 {
		t.Fatalf("wishlist %+v", l)
	}
	if g := l.Offered[0]; g.Name != "Fog Lamp" || g.IGDBID != 7001 || g.Cover == "" || !g.Added.Equal(w.clock.Add(-61*time.Minute)) {
		t.Errorf("out: %+v", g)
	}
	if g := l.Coming[0]; g.Name != "Dune Post" || g.Release != "2027" || g.Quarter != 2 || g.Cover == "" {
		t.Errorf("coming: %+v", g)
	}
	if g := l.Coming[1]; g.Name != "Kite Season" || g.Release != "" || g.Cover == "" {
		t.Errorf("coming, unknown to IGDB: %+v", g)
	}

	// Within the day IGDB isn't asked again, by a sync or the schedule.
	w.igdb.asked, w.gog.renews = nil, ""
	w.clock = w.clock.Add(time.Hour)
	w.ok(w.SyncNow(ctx, w.u, "gog"))
	w.run()
	w.ok(w.Schedule(ctx))
	if again, err := w.Queue.Pending(ctx, KindMatch, userKey(w.u)); again || err != nil || len(w.igdb.asked) != 0 {
		t.Errorf("an hour later: asked %q, to ask again: %v, %v", w.igdb.asked, again, err)
	}

	// The next day it is, about what isn't out.
	w.clock = w.clock.Add(staleAfter + time.Second)
	w.ok(w.Schedule(ctx))
	w.clock = w.clock.Add(spread)
	w.run()
	if want := []string{"covers [7100]", "titles at 5: Kite Season"}; !slices.Equal(w.igdb.asked, want) {
		t.Errorf("asked %q the next day, want %q", w.igdb.asked, want)
	}
	if l := w.wishlist(); l.Coming[0].Quarter != 3 {
		t.Errorf("put off: %+v", l.Coming)
	}

	w.ok(w.SetWishlist(ctx, w.u, "gog", false))
	w.state("turned off", OK)
	if l := w.wishlist(); len(l.Offered)+len(l.Coming) != 0 {
		t.Errorf("off: %+v", l)
	}
}

// The library is kept whatever becomes of the wishlist, and the wishlist
// as it was.
func TestWishlistFails(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	w.gog.wishes = []Wish{{ID: "1", Name: "Fog Lamp"}}
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.ok(w.SetWishlist(ctx, w.u, "gog", true))
	w.run()
	for _, err := range []error{errors.New("no route"), ErrSignedOut, ErrPrivate} {
		w.clock = w.clock.Add(time.Minute)
		w.log.Reset()
		w.gog.games, w.gog.wishes, w.gog.wishErr = append(w.gog.games, Game{ID: fmt.Sprint(len(w.gog.games)), Name: "Kite"}), nil, err
		w.ok(w.SyncNow(ctx, w.u, "gog"))
		w.run()
		if st := w.status("gog"); st.State != OK || !st.NoWishlist || st.Games != len(w.gog.games) || len(w.wishlist().Offered) != 1 || !strings.Contains(w.log.String(), "wishlist not read") {
			t.Errorf("%v: %+v, %+v, logged %s", err, st, w.wishlist(), w.log)
		}
	}

	// A secret replaced for the wishlist is kept, and what it read too.
	w.clock = w.clock.Add(time.Minute)
	w.gog.wishErr, w.gog.renewsW = nil, "two"
	w.ok(w.SyncNow(ctx, w.u, "gog"))
	w.run()
	if w.secret() != "two" || len(w.wishlist().Offered) != 0 || w.status("gog").NoWishlist {
		t.Errorf("secret %q, %+v", w.secret(), w.wishlist())
	}
	// Turned off while it's read, nothing is saved, nor is it a problem.
	w.log.Reset()
	w.gog.wishes, w.gog.renewsW = []Wish{{ID: "1", Name: "Fog Lamp"}}, ""
	w.gog.between = func() { w.ok(w.Store.SetStoreWishlist(ctx, w.u, "gog", false)) }
	w.ok(w.SyncNow(ctx, w.u, "gog"))
	w.run()
	w.ok(w.Store.SetStoreWishlist(ctx, w.u, "gog", true))
	if len(w.wishlist().Offered) != 0 || strings.Contains(w.log.String(), "wishlist") {
		t.Errorf("turned off meanwhile: %+v, logged %s", w.wishlist(), w.log)
	}
}

// A long wishlist takes several jobs, as a library does.
func TestLongWishlist(t *testing.T) {
	t.Parallel()
	w := setup(t)
	ctx := t.Context()
	for i := range matchBatch + 1 {
		w.gog.wishes = append(w.gog.wishes, Wish{ID: fmt.Sprint(i), Name: fmt.Sprint("Game ", i)})
	}
	w.ok(w.Connect(ctx, w.u, "gog", "alex:one"))
	w.ok(w.SetWishlist(ctx, w.u, "gog", true))
	w.run()
	if len(w.igdb.asked) != 2 {
		t.Errorf("asked %q", w.igdb.asked)
	}
	// Just asked about, none is to be again.
	w.ok(w.Schedule(ctx))
	var queued int
	w.ok(w.Queue.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND done_at IS NULL`, KindMatch).Scan(&queued))
	if queued != 0 {
		t.Error("to be asked about again at once")
	}
	w.ok(w.Connect(ctx, w.u, "itch", "alex:one"))
	if st := w.status("itch"); !st.Account || st.CanWish {
		t.Errorf("itch.io's, connected: %+v", st)
	}
}
