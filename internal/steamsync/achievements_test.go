package steamsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/store"
)

// fakeGame is a game's achievements at the fake Steam.
type fakeGame struct {
	list    []steam.Achievement
	unlocks []steam.Unlock
}

func (f *fakeSteam) note(what string) { f.asked = append(f.asked, what) }

func (f *fakeSteam) Progress(_ context.Context, _ string, apps []int64) ([]steam.Progress, error) {
	f.note(fmt.Sprintf("progress %d", len(apps)))
	if f.progressErr != nil {
		return nil, f.progressErr
	}
	var out []steam.Progress
	for _, app := range apps {
		g := f.achievements[app]
		p := steam.Progress{AppID: app, Total: len(g.list)}
		for _, u := range g.unlocks {
			for _, a := range g.list {
				if a.Key == u.Key {
					p.Unlocked = append(p.Unlocked, steam.Named{Name: a.Name, Icon: a.Icon})
				}
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func (f *fakeSteam) Unlocks(_ context.Context, _ string, app int64) ([]steam.Unlock, error) {
	f.note(fmt.Sprintf("unlocks %d", app))
	return f.achievements[app].unlocks, f.unlocksErr
}

func (f *fakeSteam) Achievements(_ context.Context, app int64) ([]steam.Achievement, error) {
	f.note(fmt.Sprintf("achievements %d", app))
	return f.achievements[app].list, nil
}

func (f *fakeSteam) Icon(_ context.Context, app int64, icon string) ([]byte, error) {
	f.note("icon " + icon)
	if icon == "gone.jpg" {
		return nil, provider.ErrNotFound
	}
	if f.iconErr != nil {
		return nil, f.iconErr
	}
	var b bytes.Buffer
	err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 64, 64)), nil)
	return b.Bytes(), err
}

func (f *fakeSteam) count(what string) int {
	n := 0
	for _, a := range f.asked {
		if a == what {
			n++
		}
	}
	return n
}

var tide = time.Date(2026, 9, 1, 20, 0, 0, 0, time.UTC)

func tidebreaker() fakeGame {
	return fakeGame{
		list: []steam.Achievement{
			{Key: "TIDE", Name: "First Tide", Rarity: 70, Icon: "aa01.jpg"},
			{Key: "LAMP", Name: "Lamplighter", Rarity: 0.8, Icon: "aa02.jpg", Hidden: true},
			{Key: "STORM", Name: "Storm", Rarity: -1, Icon: "gone.jpg"},
		},
		unlocks: []steam.Unlock{{Key: "TIDE", At: tide}, {Key: "LAMP", At: tide.AddDate(0, 0, 3)}},
	}
}

// achieving is a sync with one played game with achievements, in the
// library, and one played game that isn't.
func achieving(t *testing.T) (*Syncer, *fakeSteam, func(), int64, int64) {
	t.Helper()
	s, fs, _, r, u := setup(t)
	fs.achievements = map[int64]fakeGame{10: tidebreaker(), 20: tidebreaker()}
	fs.games[1].Minutes = 5
	fs.games = append(fs.games, steam.Game{AppID: 30, Name: "Never Played"})
	entry, err := s.Store.AddEntry(t.Context(), u, store.NewEntry{Type: "game", Title: "Lantern Drift", ExternalIDs: map[string]any{"igdb": 7010}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SetSteamID(t.Context(), u, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	return s, fs, func() {
		t.Helper()
		fs.asked = nil
		if err := s.SyncNow(t.Context(), u); err != nil {
			t.Fatal(err)
		}
		runAll(t, r)
	}, u, entry
}

func TestSyncAchievements(t *testing.T) {
	t.Parallel()
	s, fs, sync, u, entry := achieving(t)
	ctx := t.Context()
	var log bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&log, nil))
	sync()
	if fs.count("progress 2") != 1 || fs.count("unlocks 10") != 1 || fs.count("unlocks 20") != 1 {
		t.Errorf("asked %v", fs.asked)
	}
	// Only the game in the library is described.
	if fs.count("achievements 10") != 1 || fs.count("achievements 20") != 0 {
		t.Errorf("asked %v", fs.asked)
	}
	p, err := s.Store.EntryProgress(ctx, u, entry)
	if err != nil || p != (store.SteamProgress{AppID: 10, Unlocked: 2, Total: 3}) {
		t.Errorf("progress %+v, %v", p, err)
	}
	list, n, err := s.Store.Achievements(ctx, u, 10, store.Window{})
	if err != nil || n != (store.AchievementCounts{Unlocked: 2, Locked: 1}) || len(list) != 3 {
		t.Fatalf("achievements %+v, %+v, %v", list, n, err)
	}
	if a := list[0]; a.Key != "LAMP" || !a.At.Equal(tide.AddDate(0, 0, 3)) || a.Rare() != "rarest" || a.Cover == "" {
		t.Errorf("first %+v", a)
	}
	if a := list[2]; a.Key != "STORM" || a.Unlocked || a.Cover != "" {
		t.Errorf("last %+v", a)
	}
	icon := list[0].Cover
	if _, err := os.Stat(filepath.Join(s.Covers.Dir, icon)); err != nil {
		t.Error(err)
	}
	if first, err := s.Store.FirstUnlock(ctx, u, 10); err != nil || !first.Equal(tide) {
		t.Errorf("first unlock %v, %v", first, err)
	}

	// Nothing new: only the count is asked again.
	sync()
	if len(fs.asked) != 1 {
		t.Errorf("a second sync asked %v", fs.asked)
	}

	// One more unlocked: only that game's are read.
	g := fs.achievements[10]
	g.unlocks = append(g.unlocks, steam.Unlock{Key: "STORM"})
	fs.achievements[10] = g
	sync()
	if len(fs.asked) != 2 || fs.count("unlocks 10") != 1 {
		t.Errorf("after an unlock, asked %v", fs.asked)
	}
	if p, _ := s.Store.EntryProgress(ctx, u, entry); !p.Complete() {
		t.Errorf("progress %+v", p)
	}
	// One without a date may have come first.
	if first, err := s.Store.FirstUnlock(ctx, u, 10); err != nil || !first.IsZero() {
		t.Errorf("first unlock %v, %v", first, err)
	}

	// A month on, the game is described again: icons it still has are
	// kept, one that changed is replaced and one that failed tried again.
	s.Now = func() time.Time { return time.Now().Add(describeAgain + time.Hour) }
	s.Queue.Now = s.Now
	g.list[1].Icon = "aa03.jpg"
	sync()
	if fs.count("achievements 10") != 1 || fs.count("icon aa01.jpg") != 0 || fs.count("icon aa03.jpg") != 1 || fs.count("icon gone.jpg") != 1 {
		t.Errorf("a month on, asked %v", fs.asked)
	}
	if _, err := os.Stat(filepath.Join(s.Covers.Dir, icon)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old icon is still there: %v", err)
	}
	if strings.Contains(log.String(), "removing an icon") {
		t.Errorf("removed, but logged:\n%s", log.String())
	}
}

func TestSyncAchievementsInBatches(t *testing.T) {
	t.Parallel()
	s, fs, sync, u, _ := achieving(t)
	fs.games = nil
	for i := range steam.MaxProgressApps + 1 {
		fs.games = append(fs.games, steam.Game{AppID: int64(1000 + i), Name: "Game", Minutes: 1})
	}
	g := fakeGame{unlocks: []steam.Unlock{{Key: "K0", At: tide}}}
	for i := range 2*iconBatch + 1 {
		g.list = append(g.list, steam.Achievement{Key: fmt.Sprintf("K%d", i), Name: "A", Icon: fmt.Sprintf("i%d.jpg", i)})
	}
	last := int64(1000 + steam.MaxProgressApps)
	fs.achievements = map[int64]fakeGame{last: g}
	if _, err := s.Store.AddEntry(t.Context(), u, store.NewEntry{Type: "game", Title: "Game", ExternalIDs: map[string]any{"steam": last}}); err != nil {
		t.Fatal(err)
	}
	sync()
	if fs.count(fmt.Sprintf("progress %d", steam.MaxProgressApps)) != 1 || fs.count("progress 1") != 1 {
		t.Errorf("asked %v", fs.asked[:4])
	}
	if left, err := s.Shared.SteamIconsToFetch(t.Context(), last, 1000); err != nil || len(left) != 0 {
		t.Errorf("%d icons left, %v", len(left), err)
	}
}

// Without the unlock dates, the games in the library still show which
// achievements are unlocked, and the dates are asked for again.
func TestSyncAchievementsPrivate(t *testing.T) {
	t.Parallel()
	s, fs, sync, u, entry := achieving(t)
	ctx := t.Context()
	fs.unlocksErr = steam.ErrPrivate
	sync()
	if fs.count("progress 1") != 1 { // nothing shows those of a game not in the library
		t.Errorf("asked %v", fs.asked)
	}
	list, n, err := s.Store.Achievements(ctx, u, 10, store.Window{})
	if err != nil || n.Unlocked != 2 || !list[0].At.IsZero() {
		t.Errorf("achievements %+v, %+v, %v", list, n, err)
	}
	if first, _ := s.Store.FirstUnlock(ctx, u, 10); !first.IsZero() {
		t.Errorf("first unlock %v", first)
	}
	// Asked again a week later.
	s.Now = func() time.Time { return time.Now().Add(undatedAgain - time.Hour) }
	s.Queue.Now = s.Now
	sync()
	if fs.count("unlocks 10") != 0 {
		t.Errorf("asked again within the week: %v", fs.asked)
	}
	// Adding the game doesn't wait.
	queued := func() int {
		t.Helper()
		var n int
		if err := s.Store.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND done_at IS NULL`, KindUnlocks).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := queued()
	if err := s.QueueAchievements(ctx, u, entry); err != nil || queued() != before+1 {
		t.Errorf("for the entry, %d queued after %d, %v", queued(), before, err)
	}
	fs.unlocksErr = nil
	s.Now = func() time.Time { return time.Now().Add(undatedAgain + time.Hour) }
	s.Queue.Now = s.Now
	sync()
	if first, _ := s.Store.FirstUnlock(ctx, u, 10); !first.Equal(tide) {
		t.Errorf("first unlock once public %v", first)
	}
	s.Now, s.Queue.Now = time.Now, time.Now
	// Private again after one more: what was dated stays so.
	fs.unlocksErr = steam.ErrPrivate
	g := fs.achievements[10]
	g.unlocks = append(g.unlocks, steam.Unlock{Key: "STORM", At: tide})
	fs.achievements[10] = g
	sync()
	list, n, _ = s.Store.Achievements(ctx, u, 10, store.Window{})
	if n.Unlocked != 3 || list[0].At.IsZero() || !list[2].At.IsZero() {
		t.Errorf("achievements %+v, %+v", list, n)
	}
	// One Steam added since the game was described isn't known by name.
	g.list = append(g.list, steam.Achievement{Key: "NEW", Name: "New"})
	g.unlocks = append(g.unlocks, steam.Unlock{Key: "NEW", At: tide})
	fs.achievements[10] = g
	sync()
	var unlocked int
	if err := s.Store.DB.QueryRowContext(ctx, `SELECT count(*) FROM steam_unlocks WHERE app_id = 10`).Scan(&unlocked); err != nil || unlocked != 3 {
		t.Errorf("%d unlocks, %v", unlocked, err)
	}
}

func TestSyncAchievementsFailures(t *testing.T) {
	t.Parallel()
	s, fs, sync, u, entry := achieving(t)
	ctx := t.Context()
	fs.progressErr = errors.New("steam: HTTP 404")
	sync()
	if st, _ := s.Status(ctx, u); st.Problem != "" {
		t.Errorf("status %+v", st)
	}
	if g, _ := s.Store.SteamGame(ctx, u, 10); g.Name == "" {
		t.Error("the library wasn't saved")
	}
	fs.progressErr = nil
	fs.iconErr = errors.New("steam-icons: HTTP 500")
	sync()
	if p, _ := s.Store.EntryProgress(ctx, u, entry); p.Unlocked != 2 {
		t.Errorf("progress %+v", p)
	}
	if left, _ := s.Shared.SteamIconsToFetch(ctx, 10, 9); len(left) == 0 {
		t.Error("an icon that failed isn't left to fetch")
	}

	// Another account's unlocks are read afresh.
	fs.iconErr = nil
	if err := s.Store.SetSteamID(ctx, u, "76561190000000002"); err != nil {
		t.Fatal(err)
	}
	sync()
	if fs.count("unlocks 10") != 1 {
		t.Errorf("for another account, asked %v", fs.asked)
	}
	sync()
	if fs.count("unlocks 10") != 0 {
		t.Errorf("asked again %v", fs.asked)
	}

	// Without a Steam ID, a job left over asks nothing.
	if err := s.Store.SetSteamID(ctx, u, ""); err != nil {
		t.Fatal(err)
	}
	fs.asked = nil
	if err := s.unlocks(ctx, []byte(fmt.Sprintf(`{"user_id":%d,"app_id":10}`, u))); err != nil || len(fs.asked) != 0 {
		t.Errorf("asked %v, %v", fs.asked, err)
	}
}

// A game is described again after a month, or after a week when its
// count isn't what was described.
func TestDescribeAgain(t *testing.T) {
	t.Parallel()
	s, fs, sync, _, _ := achieving(t)
	sync()
	start := time.Now()
	after := func(days, want int) {
		t.Helper()
		s.Now = func() time.Time { return start.AddDate(0, 0, days) }
		s.Queue.Now = s.Now
		sync()
		if got := fs.count("achievements 10"); got != want {
			t.Errorf("after %d days, described %d times, want %d", days, got, want)
		}
	}
	after(29, 0)
	after(31, 1)
	g := fs.achievements[10]
	g.list = append(g.list, steam.Achievement{Key: "NEW", Name: "New"})
	fs.achievements[10] = g
	after(37, 0)
	after(39, 1)
}

// With nowhere to keep icons none are asked for, and one whose game went
// away leaves no file.
func TestIconsNotKept(t *testing.T) {
	t.Parallel()
	s, _, _, _, _ := achieving(t)
	ctx := t.Context()
	if err := s.icon(ctx, 99, "aa01.jpg"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an icon of nothing: %v", err)
	}
	if files, err := filepath.Glob(filepath.Join(s.Covers.Dir, "*")); err != nil || len(files) != 0 {
		t.Errorf("left %v, %v", files, err)
	}
	s.Covers = nil
	if err := s.describe(ctx, []byte(`{"app_id":10}`)); err != nil {
		t.Fatal(err)
	}
	var queued int
	if err := s.Store.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ?`, KindIcons).Scan(&queued); err != nil || queued != 0 {
		t.Errorf("%d icon jobs, %v", queued, err)
	}
}
