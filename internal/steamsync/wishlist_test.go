package steamsync

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/store"
)

func (f *fakeSteam) Wishlist(context.Context, string) ([]steam.Wish, error) {
	f.wishCalls++
	return f.wishes, f.wishErr
}

func (f *fakeSteam) StoreItems(_ context.Context, apps []int64) ([]steam.StoreItem, error) {
	f.itemsAsked = append(f.itemsAsked, slices.Clone(apps))
	var out []steam.StoreItem
	for _, it := range f.items {
		if slices.Contains(apps, it.AppID) {
			out = append(out, it)
		}
	}
	if len(f.itemsAsked) <= f.itemsBefore {
		return out, nil
	}
	return out, f.itemsErr
}

func wishNames(games []store.WishlistGame) []string {
	out := []string{}
	for _, g := range games {
		out = append(out, g.Name)
	}
	return out
}

func TestWishlistSync(t *testing.T) {
	t.Parallel()
	s, fs, fi, r, u := setup(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	fatal := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Runs the sync job itself: the queue keeps its own time.
	sync := func() {
		t.Helper()
		fatal(s.sync(ctx, []byte(`{"user_id":1}`)))
	}
	list := func() store.Wishlist {
		t.Helper()
		l, err := s.Store.Wishlist(ctx, u, fuzzy.DayOf(now), time.UTC)
		fatal(err)
		return l
	}
	if u != 1 {
		t.Fatalf("user %d", u)
	}
	fatal(s.Store.SetSteamID(ctx, u, "76561190000000001"))
	fs.wishes = []steam.Wish{{AppID: 101, Added: now}, {AppID: 102}, {AppID: 103}, {AppID: 104}}
	fi.known[101] = igdb.SteamGame{ID: 7101, Name: "Saltpan Express", Release: "2024-05-03", CoverURL: imageBase + "good.jpg"}
	fi.known[102] = igdb.SteamGame{ID: 7102, Name: "Moth Hotel", Release: "2027", Quarter: 2}
	fi.known[103] = igdb.SteamGame{ID: 7103, Name: "Glass Orchard"}
	fs.items = []steam.StoreItem{
		{AppID: 101, Cover: imageBase + "other.jpg"},
		{AppID: 103, Name: "Glass Orchard (Steam)", Coming: true, Cover: imageBase + "good.jpg"},
		{AppID: 104, Name: "Tin Whistle", Release: "2027-01-15", Coming: true},
	}

	sync()
	if fs.wishCalls != 0 {
		t.Error("read the wishlist though it's off")
	}
	fatal(s.Store.SetSteamWishlist(ctx, u, true))
	sync()
	l := list()
	if got := wishNames(l.Offered); !slices.Equal(got, []string{"Saltpan Express"}) {
		t.Errorf("offered %v", got)
	}
	// By date: the one with none last.
	if got := wishNames(l.Coming); !slices.Equal(got, []string{"Tin Whistle", "Moth Hotel", "Glass Orchard"}) || l.Coming[1].Quarter != 2 {
		t.Errorf("coming %v", l.Coming)
	}
	// Steam's store is asked only about what IGDB can't say, after the
	// owned game with no cover.
	if len(fs.itemsAsked) != 2 || !slices.Equal(fs.itemsAsked[1], []int64{102, 103, 104}) {
		t.Errorf("store asked about %v", fs.itemsAsked)
	}
	todo, err := s.Store.SteamWishCoversToFetch(ctx, u, "76561190000000001")
	fatal(err)
	if !slices.Equal(todo, []store.SteamCover{{AppID: 101, URL: imageBase + "good.jpg"}, {AppID: 103, URL: imageBase + "good.jpg"}}) {
		t.Errorf("covers to fetch %v", todo)
	}

	// Within the day nothing is asked again but the wishlist.
	asked := len(fi.asked)
	now = now.Add(Every)
	sync()
	if len(fi.asked) != asked || len(fs.itemsAsked) != 2 || fs.wishCalls != 2 {
		t.Errorf("asked again: IGDB %d times, the store %d, the wishlist %d", len(fi.asked)-asked, len(fs.itemsAsked), fs.wishCalls)
	}

	// A day later the unreleased are, and one was put off. No answer about
	// a game, a failure and an empty wishlist all leave what's known.
	now = now.Add(24 * time.Hour)
	fi.known[102] = igdb.SteamGame{ID: 7102, Name: "Moth Hotel", Release: "2028"}
	fs.items = fs.items[:2]
	sync()
	if last := fi.asked[len(fi.asked)-1]; !slices.Equal(last, []int64{102, 103, 104}) {
		t.Errorf("asked again about %v", last)
	}
	want := []string{"Tin Whistle", "Moth Hotel", "Glass Orchard"}
	check := func(when string) {
		t.Helper()
		l := list()
		listed, err := s.Store.SteamWished(ctx, u)
		if got := wishNames(l.Coming); err != nil || !slices.Equal(got, want) || l.Coming[0].Release != "2027-01-15" || l.Coming[1].Release != "2028" || l.Coming[1].Quarter != 0 ||
			len(l.Offered) != 1 || listed != 4 {
			t.Errorf("%s: %+v", when, l)
		}
	}
	check("a day later")
	now = now.Add(24 * time.Hour)
	fs.wishes, fs.wishErr = nil, steam.ErrNoWishlist
	sync()
	check("a hidden wishlist")
	fs.wishes, fs.wishErr = []steam.Wish{{AppID: 101}, {AppID: 102}, {AppID: 103}, {AppID: 104}}, nil
	fi.err = errors.New("down")
	sync()
	check("IGDB down")
	fi.err, fs.itemsErr = nil, errors.New("down")
	sync()
	check("Steam's store down")
	// What IGDB knows is saved all the same, and the rest asked again.
	fs.wishes = append(fs.wishes, steam.Wish{AppID: 106}, steam.Wish{AppID: 107})
	fi.known[107] = igdb.SteamGame{ID: 7107, Name: "Undated Fern", CoverURL: imageBase + "good.jpg"}
	fi.known[106] = igdb.SteamGame{ID: 7106, Name: "Fern Relay", Release: "2023"}
	sync()
	if got := wishNames(list().Offered); !slices.Contains(got, "Fern Relay") || !slices.Contains(got, "Undated Fern") {
		t.Errorf("the store down, IGDB's game: offered %v", got)
	}
	if apps, err := s.Store.SteamWishesToAsk(ctx, u, "76561190000000001", now); err != nil || !slices.Contains(apps, 104) || !slices.Contains(apps, 106) || !slices.Contains(apps, 107) {
		t.Errorf("left to ask about: %v, %v", apps, err)
	}
	if last := fs.itemsAsked[len(fs.itemsAsked)-1]; !slices.Contains(last, 107) || slices.Contains(last, 101) {
		t.Errorf("a cover and no date: the store asked about %v", last)
	}
	// So is what it said before failing.
	fi.err, fs.itemsErr = errors.New("down"), nil
	fs.wishes = append(fs.wishes, steam.Wish{AppID: 108})
	fi.known[108] = igdb.SteamGame{ID: 7108, Name: "Half Known", Release: "2023"}
	sync()
	if got := wishNames(list().Offered); !slices.Contains(got, "Half Known") {
		t.Errorf("IGDB down halfway: offered %v", got)
	}
	if apps, err := s.Store.SteamWishesToAsk(ctx, u, "76561190000000001", now); err != nil || !slices.Contains(apps, 108) || !slices.Contains(apps, 104) {
		t.Errorf("IGDB down halfway, left to ask about: %v, %v", apps, err)
	}
	fi.err = nil

	// Out in the end, with no date.
	delete(fi.known, 103)
	fs.items = []steam.StoreItem{{AppID: 103, Name: "Glass Orchard"}}
	now = now.Add(24 * time.Hour)
	sync()
	if got := wishNames(list().Out); !slices.Equal(got, []string{"Glass Orchard"}) {
		t.Errorf("out with no date: out %v", got)
	}

	// Without IGDB, Steam's store says it all.
	s.IGDB = nil
	fs.wishes = append(fs.wishes, steam.Wish{AppID: 105})
	fs.items = append(fs.items, steam.StoreItem{AppID: 105, Name: "Kelp Radio", Release: "2020-02-02"})
	sync()
	if got := wishNames(list().Offered); !slices.Contains(got, "Kelp Radio") {
		t.Errorf("without IGDB: offered %v", got)
	}

	runAll(t, r)
	for _, g := range list().Offered {
		if (g.Cover != "") != slices.Contains([]int64{101, 103, 107}, g.AppID) {
			t.Errorf("%s has the cover %q", g.Name, g.Cover)
		}
	}
	s.Covers = nil
	fatal(s.queueWishCovers(ctx, u, "76561190000000001"))
}

// Steam's store may say a game is coming, when, both or neither.
func TestWishDetailsReleases(t *testing.T) {
	t.Parallel()
	s, fs, _, _, _ := setup(t)
	s.IGDB = nil
	fs.items = []steam.StoreItem{
		{AppID: 1, Name: "Fern", Release: "2020"}, {AppID: 2, Name: "Fern", Release: "2027", Coming: true},
		{AppID: 3, Name: "Fern", Coming: true}, {AppID: 4, Name: "Fern"},
	}
	got, _, err := s.wishDetails(t.Context(), []int64{1, 2, 3, 4})
	if want := (map[int64]store.WishDetails{
		1: {Name: "Fern", Release: "2020"}, 2: {Name: "Fern", Release: "2027"}, 3: {Name: "Fern", Unreleased: true}, 4: {Name: "Fern", Out: true},
	}); err != nil || !maps.Equal(got, want) {
		t.Errorf("got %+v, %v, want %+v", got, err, want)
	}
}

// A long list goes to Steam's store a call's worth at a time.
func TestWishDetailsBatches(t *testing.T) {
	t.Parallel()
	s, fs, _, _, _ := setup(t)
	s.IGDB = nil
	apps := make([]int64, steam.MaxStoreApps+1)
	for i := range apps {
		apps[i] = int64(i + 1)
	}
	if _, _, err := s.wishDetails(t.Context(), apps); err != nil {
		t.Fatal(err)
	}
	if len(fs.itemsAsked) != 2 || len(fs.itemsAsked[0]) != steam.MaxStoreApps || len(fs.itemsAsked[1]) != 1 {
		t.Errorf("%d calls", len(fs.itemsAsked))
	}
	fs.itemsAsked, fs.itemsBefore, fs.itemsErr = nil, 1, errors.New("down")
	if _, left, err := s.wishDetails(t.Context(), apps); err == nil || !slices.Equal(left, apps[steam.MaxStoreApps:]) {
		t.Errorf("the second call failing: left %v, %v", left, err)
	}
}

func TestWishlistCover(t *testing.T) {
	t.Parallel()
	s, _, _, _, u := setup(t)
	ctx := t.Context()
	const account = "76561190000000001"
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, err := range []error{
		s.Store.SetSteamID(ctx, u, account), s.Store.SetSteamWishlist(ctx, u, true),
		s.Store.SaveSteamWishlist(ctx, u, account, []store.SteamWish{{AppID: 101}}, now),
		s.Store.SetSteamWishDetails(ctx, u, account, []int64{101}, map[int64]store.WishDetails{101: {Name: "Saltpan Express", CoverURL: "x"}}, now),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	j := coverJob{UserID: u, AppID: 101, Wishlist: account}
	for _, c := range []struct{ file, replaced string }{{"a.jpg", ""}, {"b.jpg", "a.jpg"}} {
		if old, err := s.setCover(ctx, j, "x", c.file); err != nil || old != c.replaced {
			t.Errorf("%s replaced %q, %v", c.file, old, err)
		}
		if g, err := s.Store.Wish(ctx, u, 0, 101); err != nil || g.Cover != c.file {
			t.Errorf("cover %q, %v", g.Cover, err)
		}
		if ok, err := s.Store.CoverVisible(ctx, u, c.file); err != nil || !ok {
			t.Errorf("%s can't be seen: %v", c.file, err)
		}
	}
	if _, err := s.setCover(ctx, coverJob{UserID: u, AppID: 101}, "x", "c.jpg"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an owned game's cover: %v", err)
	}
}

// An answer cut short is an error, and what it did say is kept.
func TestWishlistCutShort(t *testing.T) {
	t.Parallel()
	s, fs, fi, _, u := setup(t)
	ctx := t.Context()
	const account = "76561190000000001"
	if err := errors.Join(s.Store.SetSteamID(ctx, u, account), s.Store.SetSteamWishlist(ctx, u, true)); err != nil {
		t.Fatal(err)
	}
	fs.wishes = []steam.Wish{{AppID: 30}}
	fi.known[30] = igdb.SteamGame{ID: 7030, Name: "Fern", CoverURL: imageBase + "good.jpg"}
	fi.err = errors.New("down")
	if err := s.wishlist(ctx, u, account, time.Now()); !errors.Is(err, fi.err) {
		t.Errorf("cut short: %v", err)
	}
	if g, err := s.Store.Wish(ctx, u, 0, 30); err != nil || g.Name != "Fern" {
		t.Errorf("kept %+v, %v", g, err)
	}
	fi.err = nil
	if err := s.wishlist(ctx, u, account, time.Now()); err != nil {
		t.Errorf("answered: %v", err)
	}
}
