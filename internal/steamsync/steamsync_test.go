package steamsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/store"
)

type fakeSteam struct {
	games     []steam.Game
	err       error
	calls     int
	meanwhile func() // while Steam lists the games

	achievements                     map[int64]fakeGame
	progressErr, unlocksErr, iconErr error
	asked                            []string // the achievement calls

	years     map[int]*steam.Year
	yearErr   error
	yearsRead []int

	wishes            []steam.Wish
	wishErr, itemsErr error
	wishCalls         int
	items             []steam.StoreItem
	itemsAsked        [][]int64
	itemsBefore       int // calls itemsErr spares
}

func (f *fakeSteam) OwnedGames(_ context.Context, id string) ([]steam.Game, error) {
	f.calls++
	if f.meanwhile != nil {
		f.meanwhile()
	}
	return f.games, f.err
}

type fakeIGDB struct {
	known map[int64]igdb.SteamGame
	asked [][]int64
	err   error
}

func (f *fakeIGDB) SteamGames(_ context.Context, apps []int64) (map[int64]igdb.SteamGame, error) {
	f.asked = append(f.asked, slices.Clone(apps))
	out := map[int64]igdb.SteamGame{}
	for _, a := range apps {
		if g, ok := f.known[a]; ok {
			out[a] = g
		}
	}
	return out, f.err
}

func setup(t *testing.T) (*Syncer, *fakeSteam, *fakeIGDB, *jobs.Runner, int64) {
	t.Helper()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(t.Context(), "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	fs := &fakeSteam{games: []steam.Game{
		{AppID: 10, Name: "Lantern Drift", Minutes: 90, LastPlayed: time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)},
		{AppID: 20, Name: "Moss Circuit"},
	}}
	fi := &fakeIGDB{known: map[int64]igdb.SteamGame{10: {ID: 7010, CoverURL: imageBase + "good.jpg"}}}
	log := slog.New(slog.DiscardHandler)
	q := &jobs.Queue{DB: d}
	s := &Syncer{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Steam: fs, IGDB: fi, Covers: covers.New(t.TempDir(), "test", log), Log: log}
	return s, fs, fi, &jobs.Runner{Queue: q, Handlers: s.Handlers(), Log: log}, u.ID
}

func runAll(t *testing.T, r *jobs.Runner) {
	t.Helper()
	for {
		ran, err := r.RunOne(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !ran {
			return
		}
	}
}

func TestSync(t *testing.T) {
	t.Parallel()
	s, fs, fi, r, u := setup(t)
	ctx := t.Context()
	// No Steam ID: nothing scheduled.
	if err := s.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if fs.calls != 0 {
		t.Fatalf("%d Steam calls without a Steam ID", fs.calls)
	}
	if err := s.Store.SetSteamID(ctx, u, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	if err := s.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status(ctx, u); !st.Pending {
		t.Error("not pending after scheduling")
	}
	runAll(t, r)
	if fs.calls != 1 {
		t.Errorf("%d Steam calls", fs.calls)
	}
	if st, err := s.Status(ctx, u); err != nil || st.Pending || st.Problem != "" {
		t.Errorf("status %+v, %v", st, err)
	}
	g, err := s.Store.SteamGame(ctx, u, 10)
	if err != nil || g.IGDBID != 7010 || g.Minutes != 90 {
		t.Errorf("game 10 %+v, %v", g, err)
	}
	if g, _ := s.Store.SteamGame(ctx, u, 20); !g.Matched || g.IGDBID != 0 {
		t.Errorf("game 20 %+v", g)
	}

	// The next sync doesn't ask IGDB again, and hours reach a tracked
	// game's pass.
	entry, err := s.Store.AddEntry(ctx, u, store.NewEntry{Type: "game", Title: "Lantern Drift", ExternalIDs: map[string]any{"igdb": 7010}})
	if err != nil {
		t.Fatal(err)
	}
	pass, err := s.Store.AddPass(ctx, u, entry, store.PassInput{Status: "in_progress", Started: "2026-09", Service: store.ServiceSteam})
	if err != nil {
		t.Fatal(err)
	}
	fs.games[0].Minutes = 150
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if len(fi.asked) != 1 {
		t.Errorf("IGDB asked %d times: %v", len(fi.asked), fi.asked)
	}
	if p, _ := s.Store.Pass(ctx, u, pass); p.Hours != 2.5 {
		t.Errorf("pass hours %v", p.Hours)
	}
}

// Games read for one account aren't saved for the one set meanwhile.
func TestSyncAccountChanged(t *testing.T) {
	t.Parallel()
	s, fs, fi, r, u := setup(t)
	ctx := t.Context()
	if err := s.Store.SetSteamID(ctx, u, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	fs.meanwhile = func() {
		if err := s.Store.SetSteamID(ctx, u, "76561190000000002"); err != nil {
			t.Error(err)
		}
	}
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if _, err := s.Store.SteamGame(ctx, u, 10); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the first account's game: %v", err)
	}
	if st, err := s.Status(ctx, u); err != nil || st.Pending || st.Problem != "" || len(fi.asked) != 0 {
		t.Errorf("status %+v, %v; IGDB asked %v", st, err, fi.asked)
	}
	fs.meanwhile = nil
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if g, err := s.Store.SteamGame(ctx, u, 10); err != nil || g.Minutes != 90 {
		t.Errorf("the second account's game %+v, %v", g, err)
	}
}

// Everyone with a Steam ID is synced, a few seconds apart.
func TestScheduleEveryone(t *testing.T) {
	t.Parallel()
	s, _, _, _, u := setup(t)
	ctx := t.Context()
	other, err := s.Shared.EnsureUser(ctx, "robin@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	if err := errors.Join(s.Store.SetSteamID(ctx, u, "76561190000000001"), s.Store.SetSteamID(ctx, other.ID, "76561190000000002"), s.Schedule(ctx)); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]time.Time{key(u): now, key(other.ID): now.Add(5 * time.Second)} {
		var at string
		if err := s.Store.DB.QueryRowContext(ctx, `SELECT run_after FROM jobs WHERE kind = ? AND key = ?`, Kind, k).Scan(&at); err != nil || at != db.Time(want) {
			t.Errorf("%s runs at %q, %v, want %s", k, at, err, want)
		}
	}
}

// Without a Steam ID nothing is read, and one cleared while Steam lists
// the games leaves nothing saved. Neither is a failure.
func TestSyncAccountCleared(t *testing.T) {
	t.Parallel()
	for when, asked := range map[string]int{"while it waits": 0, "while Steam answers": 1} {
		s, fs, fi, r, u := setup(t)
		ctx := t.Context()
		clear := func() {
			if err := s.Store.SetSteamID(ctx, u, ""); err != nil {
				t.Error(err)
			}
		}
		if err := errors.Join(s.Store.SetSteamID(ctx, u, "76561190000000001"), s.SyncNow(ctx, u)); err != nil {
			t.Fatal(err)
		}
		if asked == 0 {
			clear()
		} else {
			fs.meanwhile = clear
		}
		runAll(t, r)
		if fs.calls != asked || len(fi.asked) != 0 {
			t.Errorf("%s: Steam asked %d times, want %d; IGDB asked %v", when, fs.calls, asked, fi.asked)
		}
		if _, err := s.Store.SteamGame(ctx, u, 10); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s: saved a game: %v", when, err)
		}
		if st, err := s.Status(ctx, u); err != nil || st.Pending || st.Problem != "" {
			t.Errorf("%s: status %+v, %v", when, st, err)
		}
	}
	// Nor is a user who's gone.
	s, fs, _, _, _ := setup(t)
	if err := s.sync(t.Context(), []byte(`{"user_id":99}`)); err != nil || fs.calls != 0 {
		t.Errorf("no such user: %v, Steam asked %d times", err, fs.calls)
	}
}

// A refused key or ID isn't tried again by itself; what may pass is.
func TestSyncRefused(t *testing.T) {
	t.Parallel()
	s, fs, _, r, u := setup(t)
	ctx := t.Context()
	if err := s.Store.SetSteamID(ctx, u, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	for status, again := range map[int]bool{
		http.StatusUnauthorized: false, http.StatusForbidden: false, http.StatusBadRequest: true, http.StatusBadGateway: true,
	} {
		fs.err = fmt.Errorf("listing games: %w", &provider.StatusError{Provider: "steam", Status: status})
		if err := s.SyncNow(ctx, u); err != nil {
			t.Fatal(err)
		}
		runAll(t, r)
		if st, err := s.Status(ctx, u); err != nil || st.Pending != again || st.Problem != "steam.sync_failed" {
			t.Errorf("HTTP %d: %+v, %v, want it tried again: %v", status, st, err, again)
		}
	}
}

// Each part of a sync that fails is logged, by itself, and the rest goes on.
func TestSyncLogs(t *testing.T) {
	t.Parallel()
	down := errors.New("down")
	for problem, fail := range map[string]func(*fakeSteam, *fakeIGDB){
		"":                               func(*fakeSteam, *fakeIGDB) {},
		"steam sync: IGDB lookup failed": func(_ *fakeSteam, fi *fakeIGDB) { fi.err = down },
		"steam sync: covers from Steam's store failed": func(fs *fakeSteam, _ *fakeIGDB) { fs.itemsErr = down },
		"steam sync: counting achievements failed":     func(fs *fakeSteam, _ *fakeIGDB) { fs.progressErr = down },
		"steam sync: reading the wishlist failed":      func(fs *fakeSteam, _ *fakeIGDB) { fs.wishErr = down },
	} {
		s, fs, fi, _, u := setup(t)
		ctx := t.Context()
		var log bytes.Buffer
		s.Log = slog.New(slog.NewTextHandler(&log, nil))
		if err := errors.Join(s.Store.SetSteamID(ctx, u, "76561190000000001"), s.Store.SetSteamWishlist(ctx, u, true)); err != nil {
			t.Fatal(err)
		}
		fail(fs, fi)
		if err := s.sync(ctx, []byte(`{"user_id":1}`)); err != nil {
			t.Errorf("%s: %v", problem, err)
		}
		lines := strings.Split(strings.TrimSpace(log.String()), "\n")
		last := lines[len(lines)-1]
		if !strings.Contains(last, `level=INFO msg="steam sync" user=1 games=2 `) || (problem == "") != (len(lines) == 1) ||
			problem != "" && (len(lines) != 2 || !strings.Contains(lines[0], "level=WARN msg="+strconv.Quote(problem)) || !strings.Contains(lines[0], "down")) {
			t.Errorf("failing %q, logged:\n%s", problem, log.String())
		}
	}
}

func TestSyncNotSaved(t *testing.T) {
	t.Parallel()
	s, _, _, r, u := setup(t)
	ctx := t.Context()
	if err := s.Store.SetSteamID(ctx, u, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.DB.ExecContext(ctx, `CREATE TRIGGER full BEFORE INSERT ON steam_games BEGIN SELECT raise(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if st, err := s.Status(ctx, u); err != nil || !st.Pending || st.Problem != "steam.sync_failed" {
		t.Errorf("status %+v, %v", st, err)
	}
}

func TestSyncFailures(t *testing.T) {
	t.Parallel()
	s, fs, fi, r, u := setup(t)
	ctx := t.Context()
	if err := s.Store.SetSteamID(ctx, u, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	// IGDB failing doesn't fail the sync: the library is saved and
	// matching waits for the next one.
	fi.err = errors.New("igdb down")
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if st, _ := s.Status(ctx, u); st.Problem != "" {
		t.Errorf("status after IGDB failure %+v", st)
	}
	if g, _ := s.Store.SteamGame(ctx, u, 10); g.Matched || g.Name != "Lantern Drift" {
		t.Errorf("game after IGDB failure %+v", g)
	}

	// A private profile gives up at once and says why.
	fs.err = steam.ErrPrivate
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if st, _ := s.Status(ctx, u); st.Pending || st.Problem != "steam.private" {
		t.Errorf("status after private profile %+v", st)
	}

	// Anything else is retried later; Sync now brings it forward.
	fs.err = errors.New("steam: HTTP 500")
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if st, _ := s.Status(ctx, u); !st.Pending || st.Problem != "steam.sync_failed" {
		t.Errorf("status after a server error %+v", st)
	}
	calls := fs.calls
	fs.err = nil
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if fs.calls != calls+1 {
		t.Errorf("Sync now didn't run the waiting retry")
	}
	if st, _ := s.Status(ctx, u); st.Pending || st.Problem != "" {
		t.Errorf("status after recovering %+v", st)
	}
}

// Covers IGDB lacks come from Steam's store, asked again until it answers.
func TestCoversFromSteam(t *testing.T) {
	t.Parallel()
	s, fs, fi, _, u := setup(t)
	ctx := t.Context()
	fi.known[10] = igdb.SteamGame{ID: 7010}
	fs.items = []steam.StoreItem{{AppID: 10, Cover: imageBase + "good.jpg"}, {AppID: 20, Cover: imageBase + "other.jpg"}}
	fs.itemsErr = errors.New("down")
	if err := s.Store.SetSteamID(ctx, u, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	sync := func() []store.SteamCover {
		t.Helper()
		if err := s.sync(ctx, []byte(`{"user_id":1}`)); err != nil {
			t.Fatal(err)
		}
		todo, err := s.Store.SteamCoversToFetch(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		return todo
	}
	if todo := sync(); len(todo) != 0 {
		t.Errorf("covers with the store down: %v", todo)
	}
	if g, err := s.Store.SteamGame(ctx, u, 10); err != nil || g.IGDBID != 7010 {
		t.Errorf("game with the store down: %+v, %v", g, err)
	}
	fs.itemsErr = nil
	if todo := sync(); !slices.Equal(todo, []store.SteamCover{{AppID: 10, URL: imageBase + "good.jpg"}, {AppID: 20, URL: imageBase + "other.jpg"}}) {
		t.Errorf("covers %v", todo)
	}
	sync()
	if len(fs.itemsAsked) != 2 || !slices.Equal(fs.itemsAsked[1], []int64{10, 20}) {
		t.Errorf("store asked about %v", fs.itemsAsked)
	}

	// A month on, the store is down for the one IGDB doesn't know.
	now := time.Now().Add(2 * recheck)
	s.Now = func() time.Time { return now }
	fs.itemsErr = errors.New("down")
	sync()
	if len(fs.itemsAsked) != 3 || !slices.Equal(fs.itemsAsked[2], []int64{20}) {
		t.Errorf("a month on, store asked about %v", fs.itemsAsked)
	}
	if g, err := s.Store.SteamGame(ctx, u, 20); err != nil || g.CoverURL != imageBase+"other.jpg" {
		t.Errorf("a month on, with the store down: %+v, %v", g, err)
	}
}

// A call that fails leaves what an earlier one answered.
func TestCoversFromSteamBatches(t *testing.T) {
	t.Parallel()
	s, fs, _, _, u := setup(t)
	ctx := t.Context()
	owned := make([]store.SteamOwned, steam.MaxStoreApps+1)
	for i := range owned {
		owned[i] = store.SteamOwned{AppID: int64(1000 + i), Name: "Lantern Drift"}
	}
	now := time.Now()
	if err := s.Store.SaveSteamGames(ctx, u, owned, now); err != nil {
		t.Fatal(err)
	}
	fs.itemsBefore, fs.itemsErr = 1, errors.New("down")
	if _, err := s.match(ctx, u, now); err != nil {
		t.Fatal(err)
	}
	if apps, err := s.Store.SteamToMatch(ctx, u, now.Add(-recheck)); err != nil || !slices.Equal(apps, []int64{1000 + steam.MaxStoreApps}) {
		t.Errorf("left to ask about: %v, %v", apps, err)
	}
}
