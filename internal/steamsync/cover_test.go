package steamsync

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/store"
)

const imageBase = "https://images.igdb.com/igdb/image/upload/t_cover_big_2x/"

// IGDB's image host, answered in this process: good.jpg is a picture,
// bad.jpg isn't one, and anything else is missing. A file whilst names
// runs its func as it's asked for, and answers as the one after its dash.
func init() { http.DefaultTransport = imageHost{next: http.DefaultTransport} }

var whilst sync.Map // file name to func()

type imageHost struct{ next http.RoundTripper }

func (h imageHost) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "images.igdb.com" {
		return h.next.RoundTrip(r)
	}
	res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r, Body: http.NoBody}
	name := filepath.Base(r.URL.Path)
	if f, ok := whilst.Load(name); ok {
		f.(func())()
		name = name[strings.LastIndex(name, "-")+1:]
	}
	switch name {
	case "good.jpg":
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 264, 352))); err != nil {
			return nil, err
		}
		res.Body = io.NopCloser(&buf)
	case "bad.jpg":
		res.Body = io.NopCloser(bytes.NewReader([]byte("not a picture")))
	default:
		res.StatusCode = http.StatusNotFound
	}
	return res, nil
}

// A sync downloads the covers IGDB names; one that can't be had counts
// as none and isn't tried again until IGDB is asked again. Games matched
// before covers were asked for are asked again once.
func TestSyncCovers(t *testing.T) {
	t.Parallel()
	s, fs, fi, r, u := setup(t)
	ctx := t.Context()
	fi.known[20] = igdb.SteamGame{ID: 7020, CoverURL: imageBase + "bad.jpg"}
	if err := s.Store.SetSteamID(ctx, u, "76561190000000001"); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	g, err := s.Store.SteamGame(ctx, u, 10)
	if err != nil || g.Cover == "" {
		t.Fatalf("game 10 %+v, %v", g, err)
	}
	if _, err := os.Stat(filepath.Join(s.Covers.Dir, g.Cover)); err != nil {
		t.Error(err)
	}
	if ok, err := s.Store.CoverVisible(ctx, u, g.Cover); !ok || err != nil {
		t.Errorf("cover visible %t, %v", ok, err)
	}
	if g, _ := s.Store.SteamGame(ctx, u, 20); g.Cover != "" || g.IGDBID != 7020 {
		t.Errorf("game 20 %+v", g)
	}
	if todo, err := s.Store.SteamCoversToFetch(ctx, u); len(todo) != 0 || err != nil {
		t.Errorf("still to fetch %v, %v", todo, err)
	}

	// The next sync asks IGDB about nothing (game 20's missing cover waits
	// for the monthly recheck) and downloads nothing again.
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if len(fi.asked) != 1 {
		t.Errorf("IGDB asked %v", fi.asked)
	}
	if g2, _ := s.Store.SteamGame(ctx, u, 10); g2.Cover != g.Cover {
		t.Errorf("cover changed: %q, then %q", g.Cover, g2.Cover)
	}

	// A game matched before covers were asked for (cover_url NULL) is asked
	// about again at the next sync.
	if _, err := s.Store.DB.ExecContext(ctx, `UPDATE steam_games SET cover_url = NULL, cover_path = NULL WHERE app_id = 10`); err != nil {
		t.Fatal(err)
	}
	fs.games[0].Minutes++
	if err := s.SyncNow(ctx, u); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	if len(fi.asked) != 2 || len(fi.asked[1]) != 1 || fi.asked[1][0] != 10 {
		t.Errorf("IGDB asked %v", fi.asked)
	}
	if g, _ := s.Store.SteamGame(ctx, u, 10); g.Cover == "" {
		t.Error("no cover after asking again")
	}
}

// A cover that turns up at another URL replaces the one downloaded; no
// answer, or none, leaves it.
func TestReplacedCovers(t *testing.T) {
	t.Parallel()
	s, fs, fi, r, u := setup(t)
	ctx := t.Context()
	const account = "76561190000000001"
	now := time.Now()
	s.Now = func() time.Time { return now }
	fs.wishes = []steam.Wish{{AppID: 30}, {AppID: 40}}
	for _, app := range []int64{20, 30, 40} {
		fs.items = append(fs.items, steam.StoreItem{AppID: app, Name: "Moss Circuit", Release: "2020", Cover: imageBase + "good.jpg"})
	}
	if err := errors.Join(s.Store.SetSteamID(ctx, u, account), s.Store.SetSteamWishlist(ctx, u, true), s.SyncNow(ctx, u)); err != nil {
		t.Fatal(err)
	}
	runAll(t, r)
	covers := func() [3]string {
		t.Helper()
		owned, err := s.Store.SteamGame(ctx, u, 20)
		a, errA := s.Store.SteamWish(ctx, u, 30)
		b, errB := s.Store.SteamWish(ctx, u, 40)
		if err := errors.Join(err, errA, errB); err != nil {
			t.Fatal(err)
		}
		return [3]string{owned.Cover, a.Cover, b.Cover}
	}
	first := covers()
	if first[0] == "" || first[1] == "" || first[2] == "" {
		t.Fatalf("covers %v", first)
	}
	sync := func(when string, want [3]string) {
		t.Helper()
		now = now.Add(2 * recheck)
		if err := s.sync(ctx, []byte(`{"user_id":1}`)); err != nil {
			t.Fatal(err)
		}
		if got := covers(); got != want {
			t.Errorf("%s: covers %v, want %v", when, got, want)
		}
		for i, f := range first {
			if _, err := os.Stat(filepath.Join(s.Covers.Dir, f)); errors.Is(err, os.ErrNotExist) != (want[i] == "") {
				t.Errorf("%s: file %d: %v", when, i, err)
			}
		}
	}
	items := fs.items
	sync("the same", first)
	fs.itemsErr = errors.New("down")
	sync("the store down", first)
	fs.items, fs.itemsErr = nil, nil
	sync("no cover", first)
	fs.items = items
	fi.known[20] = igdb.SteamGame{ID: 7020, CoverURL: imageBase + "owned.jpg"}
	fi.known[30] = igdb.SteamGame{ID: 7030, CoverURL: imageBase + "wished.jpg"}
	for _, table := range []string{"steam_games", "steam_wishlist"} {
		if _, err := s.Store.DB.ExecContext(ctx, `CREATE TRIGGER fail_`+table+` BEFORE UPDATE OF cover_url ON `+table+` BEGIN SELECT raise(ABORT, 'full'); END`); err != nil {
			t.Fatal(err)
		}
	}
	sync("the new URLs not saved", first)
	if _, err := s.Store.DB.ExecContext(ctx, `DROP TRIGGER fail_steam_games; DROP TRIGGER fail_steam_wishlist`); err != nil {
		t.Fatal(err)
	}
	sync("IGDB's", [3]string{"", "", first[2]})
	owned, err := s.Store.SteamCoversToFetch(ctx, u)
	wished, errW := s.Store.SteamWishCoversToFetch(ctx, u, account)
	if err := errors.Join(err, errW); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(owned, []store.SteamCover{{AppID: 20, URL: imageBase + "owned.jpg"}}) || !slices.Equal(wished, []store.SteamCover{{AppID: 30, URL: imageBase + "wished.jpg"}}) {
		t.Errorf("to fetch %v, %v", owned, wished)
	}
}

// A download uses the URL the cover has when it runs; one that moves
// meanwhile isn't kept, and the next try gets the new one.
func TestMovedCover(t *testing.T) {
	t.Parallel()
	s, _, _, _, u := setup(t)
	ctx := t.Context()
	const account = "76561190000000001"
	now := time.Now()
	if err := errors.Join(s.Store.SetSteamID(ctx, u, account), s.Store.SetSteamWishlist(ctx, u, true),
		s.Store.SaveSteamGames(ctx, u, []store.SteamOwned{{AppID: 20, Name: "Moss Circuit"}}, now),
		s.Store.SaveSteamWishlist(ctx, u, account, []store.SteamWish{{AppID: 30}}, now)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, payload string
		move          func(url string) error
		cover         func() (string, error)
	}{
		{"owned.jpg", `{"user_id":1,"app_id":20,"url":"` + imageBase + `gone.jpg"}`, func(url string) error {
			return s.Store.SetSteamMatches(ctx, u, []int64{20}, map[int64]store.SteamMatch{20: {CoverURL: url}}, now)
		}, func() (string, error) { g, err := s.Store.SteamGame(ctx, u, 20); return g.Cover, err }},
		{"wished.jpg", `{"user_id":1,"app_id":30,"wishlist":"` + account + `"}`, func(url string) error {
			return s.Store.SetSteamWishDetails(ctx, u, account, []int64{30}, map[int64]store.WishDetails{30: {Name: "Fern", CoverURL: url}}, now)
		}, func() (string, error) { g, err := s.Store.SteamWish(ctx, u, 30); return g.Cover, err }},
	} {
		name := "moving-" + strings.TrimSuffix(c.name, ".jpg") + "-good.jpg"
		whilst.Store(name, func() {
			if err := c.move(imageBase + "good.jpg"); err != nil {
				t.Error(err)
			}
		})
		if err := c.move(imageBase + name); err != nil {
			t.Fatal(err)
		}
		if err := s.cover(ctx, []byte(c.payload)); !errors.Is(err, store.ErrStale) {
			t.Errorf("%s: moved meanwhile: %v", c.name, err)
		}
		if got, err := c.cover(); got != "" || err != nil {
			t.Errorf("%s: kept %q, %v", c.name, got, err)
		}
		if err := s.cover(ctx, []byte(c.payload)); err != nil {
			t.Errorf("%s: the next try: %v", c.name, err)
		}
		got, err := c.cover()
		if got == "" || err != nil {
			t.Errorf("%s: no cover, %v", c.name, err)
		}
		if err := s.cover(ctx, []byte(c.payload)); err != nil {
			t.Errorf("%s: with it downloaded: %v", c.name, err)
		}
		if again, _ := c.cover(); again != got {
			t.Errorf("%s: downloaded again", c.name)
		}
	}
	files, err := os.ReadDir(s.Covers.Dir)
	if err != nil || len(files) != 4 { // each with its thumbnail
		t.Errorf("%v, %v", files, err)
	}
}

// A picture that can't be had is forgotten unless the cover moved
// meanwhile; with the game gone, there's nothing to do.
func TestMovedBadCover(t *testing.T) {
	t.Parallel()
	s, _, _, _, u := setup(t)
	ctx := t.Context()
	now := time.Now()
	if err := s.Store.SaveSteamGames(ctx, u, []store.SteamOwned{{AppID: 20, Name: "Moss Circuit"}}, now); err != nil {
		t.Fatal(err)
	}
	move := func(url string) {
		t.Helper()
		if err := s.Store.SetSteamMatches(ctx, u, []int64{20}, map[int64]store.SteamMatch{20: {CoverURL: url}}, now); err != nil {
			t.Error(err)
		}
	}
	whilst.Store("moved-bad.jpg", func() { move(imageBase + "good.jpg") })
	whilst.Store("deleted-bad.jpg", func() {
		if _, err := s.Store.DB.ExecContext(ctx, `DELETE FROM steam_games`); err != nil {
			t.Error(err)
		}
	})
	job := []byte(`{"user_id":1,"app_id":20}`)
	move(imageBase + "moved-bad.jpg")
	if err := s.cover(ctx, job); !errors.Is(err, store.ErrStale) {
		t.Errorf("moved meanwhile: %v", err)
	}
	if g, err := s.Store.SteamGame(ctx, u, 20); err != nil || g.CoverURL != imageBase+"good.jpg" {
		t.Errorf("moved to %q, %v", g.CoverURL, err)
	}
	move(imageBase + "deleted-bad.jpg")
	if err := s.cover(ctx, job); err != nil {
		t.Errorf("game gone: %v", err)
	}
	if _, err := s.Store.SteamGame(ctx, u, 20); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the game: %v", err)
	}
}
