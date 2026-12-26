package storesync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/store"
)

const imageBase = "https://images.igdb.com/igdb/image/upload/t_cover_big_2x/"

// IGDB's image host, answered in this process: good.jpg is a picture,
// bad.jpg isn't one, down.jpg fails and anything else is missing.
func init() { http.DefaultTransport = imageHost{next: http.DefaultTransport} }

type imageHost struct{ next http.RoundTripper }

func (h imageHost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "images.igdb.com" {
		return h.next.RoundTrip(r)
	}
	res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r, Body: http.NoBody}
	switch filepath.Base(r.URL.Path) {
	case "good.jpg":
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
	deadline  bool
	meanwhile func() // while the store lists the games
}

func (f *fakeAccount) Service() string { return f.service }

func (f *fakeAccount) Connect(_ context.Context, input string) (Credentials, error) {
	switch input {
	case "bad":
		return Credentials{}, fmt.Errorf("reading it: %w", ErrInput)
	case "down":
		return Credentials{}, &url.Error{Op: "Get", URL: "https://store.example/u/alex", Err: errors.New("no route")}
	case "nothing":
		return Credentials{}, nil
	}
	name, secret, _ := strings.Cut(input, ":")
	return Credentials{Name: name, Secret: secret}, nil
}

func (f *fakeAccount) Games(ctx context.Context, secret string, renewed func(string) error) ([]Game, error) {
	_, f.deadline = ctx.Deadline()
	f.secrets = append(f.secrets, secret)
	if f.meanwhile != nil {
		f.meanwhile()
	}
	if f.renews != "" {
		if err := renewed(f.renews); err != nil {
			return nil, err
		}
	}
	return f.games, f.err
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

func (f *fakeIGDB) GamesByTitle(_ context.Context, titles []string, listedAt int) (map[string]igdb.StoreGame, error) {
	if len(titles) > 5 {
		titles = titles[:1]
	}
	f.asked = append(f.asked, fmt.Sprintf("titles at %d: %s", listedAt, strings.Join(titles, ",")))
	return f.byTitle, f.err
}

func (f *fakeIGDB) Covers(_ context.Context, ids []int64) (map[int64]igdb.StoreGame, error) {
	f.asked = append(f.asked, fmt.Sprint("covers ", ids))
	return map[int64]igdb.StoreGame{7100: {ID: 7100, CoverURL: imageBase + "good.jpg"}}, f.err
}

type world struct {
	*Syncer
	t         *testing.T
	gog, itch *fakeAccount
	igdb      *fakeIGDB
	runner    *jobs.Runner
	log       *bytes.Buffer
	u         int64
	clock     time.Time
}

func setup(t *testing.T) *world {
	t.Helper()
	d := dbtest.Migrated(t)
	w := &world{t: t, gog: &fakeAccount{service: "gog"}, itch: &fakeAccount{service: "itch"}, igdb: &fakeIGDB{}, log: &bytes.Buffer{},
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
	if want := []string{"covers [7100]", "5: u1,u2,u3", "titles at 0: Dune Post,Moss Circuit"}; !slices.Equal(w.igdb.asked, want) {
		t.Errorf("asked %q, want %q", w.igdb.asked, want)
	}
	if !w.gog.deadline {
		t.Error("no limit on how long the store may take")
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
	w.gog.games = nil
	w.clock = w.clock.Add(staleAfter)
	w.ok(w.Schedule(ctx))
	w.state("scheduled", OK)
	w.clock = w.clock.Add(spread)
	w.run()
	if st := w.status("gog"); len(w.gog.secrets) != 2 || st.State != OK || st.Games != 0 {
		t.Errorf("read %d times; an emptied library %+v", len(w.gog.secrets), st)
	}
	if len(w.igdb.asked) != 0 {
		t.Errorf("asked again %q", w.igdb.asked)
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
	if err := w.Connect(ctx, w.u, "gog", "down"); err == nil || errors.Is(err, ErrInput) || strings.Contains(err.Error(), "alex") {
		t.Errorf("no answer: %v", err)
	}
	if err := w.Connect(ctx, w.u, "gog", "nothing"); err == nil {
		t.Error("connected without a secret")
	}
	if w.secret() != "one" || w.status("gog").State != OK {
		t.Errorf("a failed connect changed the account: %q, %+v", w.secret(), w.status("gog"))
	}
	for _, err := range []error{w.Connect(ctx, w.u, "battlenet", "x:y"), w.SyncNow(ctx, w.u, "epic"), func() error { _, err := w.Import(ctx, w.u, "gog", nil); return err }()} {
		if err != ErrService {
			t.Errorf("a store without it: %v", err)
		}
	}
	w.ok(w.Disconnect(ctx, w.u, "gog"))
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
	again(fmt.Errorf("gog: %w", &url.Error{Op: "Get", URL: "https://store.example/u/alex-secret", Err: errors.New("no route")}))
	w.state("no answer", Failed)
	var kept string
	w.ok(w.Queue.DB.QueryRowContext(ctx, `SELECT last_error FROM jobs WHERE kind = ? AND done_at IS NULL`, Kind).Scan(&kept))
	if kept != "Get: no route" || strings.Contains(w.log.String(), "alex-secret") {
		t.Errorf("kept %q, logged %s", kept, w.log)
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
		{"disconnected", func(w *world) error { return w.Disconnect(t.Context(), w.u, "gog") }, "", nil, "", None},
		{"disconnected, then renewed", func(w *world) error { return w.Disconnect(t.Context(), w.u, "gog") }, "new", nil, "", None},
		{"disconnected, then signed out", func(w *world) error { return w.Disconnect(t.Context(), w.u, "gog") }, "", ErrSignedOut, "", None},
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
	for _, data := range []string{"bad", ""} {
		if _, err := w.Import(ctx, w.u, "battlenet", []byte(data)); err != ErrInput {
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
	w.ok(w.Disconnect(ctx, w.u, "battlenet"))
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
	// On itch.io a title is only believed for a game IGDB has there.
	if want := []string{"30: 1", "titles at 30: Fog Lamp"}; !slices.Equal(w.igdb.asked, want) {
		t.Errorf("asked %q, want %q", w.igdb.asked, want)
	}
	w.igdb.asked = nil
	w.clock = w.clock.Add(recheck + time.Second)
	w.ok(w.Schedule(ctx))
	w.clock = w.clock.Add(spread)
	w.run()
	if len(w.igdb.asked) != 2 {
		t.Errorf("asked %q a month later", w.igdb.asked)
	}

	// A large library takes several jobs.
	w.igdb.asked, w.itch.games = nil, nil
	for i := range matchBatch + 1 {
		w.itch.games = append(w.itch.games, Game{ID: fmt.Sprint("g", i), Name: fmt.Sprint("Game ", i)})
	}
	w.ok(w.SyncNow(ctx, w.u, "itch"))
	w.run()
	if len(w.igdb.asked) != 2 {
		t.Errorf("asked %q", w.igdb.asked)
	}
	if due, err := w.Store.StoreToMatch(ctx, w.u, w.clock.Add(-recheck), 10); err != nil || len(due) != 0 {
		t.Errorf("%d games left, %v", len(due), err)
	}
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
	w.ok(w.Disconnect(ctx, other, "gog"))
	w.state("the other left", OK)
}
