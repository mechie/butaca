package store

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// connect gives the user an account at a store whose wishlist is read.
func (w wisher) connect(service string) {
	w.Helper()
	w.ok(w.s.ConnectStore(w.ctx, w.u, service, "alex", service), w.s.SetStoreWishlist(w.ctx, w.u, service, true))
}

// wishAt is a store's whole wishlist, as a sync at finds it.
func (w wisher) wishAt(service string, at time.Time, wishes ...StoreWish) {
	w.Helper()
	w.ok(w.s.SaveStoreWishes(w.ctx, w.u, service, service, wishes, at))
}

func (w wisher) toAsk(recheck, daily time.Time) []StoreUnmatched {
	w.Helper()
	return must[[]StoreUnmatched](w.T)(w.s.StoreWishesToAsk(w.ctx, w.u, recheck, daily, 100))
}

// identify says what IGDB has for the games, by name.
func (w wisher) identify(at time.Time, known map[string]StoreMatch) {
	w.Helper()
	var list []StoreMatch
	for _, g := range w.toAsk(at.AddDate(1, 0, 0), at.AddDate(1, 0, 0)) {
		if m, ok := known[g.Name]; ok {
			m.Asked = g
			list = append(list, m)
		}
	}
	w.ok(w.s.SetStoreWishMatches(w.ctx, w.u, list, at))
}

func (w wisher) wishRow(service, id string) int64 {
	w.Helper()
	var row int64
	w.ok(w.s.DB.QueryRowContext(w.ctx, `SELECT id FROM store_wishes WHERE user_id = ? AND service = ? AND game_id = ?`, w.u, service, id).Scan(&row))
	return row
}

func onDay(v string) time.Time {
	t, _ := time.Parse(time.DateOnly, v)
	return t
}

func TestStoreWishes(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	if err := w.s.SetStoreWishlist(w.ctx, w.u, "gog", true); err != ErrNotFound {
		t.Errorf("with no account: %v", err)
	}
	w.ok(w.s.ConnectStore(w.ctx, w.u, "gog", "alex", "gog"))
	list := []StoreWish{{ID: "1", Name: "Kelp"}, {ID: "2", Name: " Moth Hotel "}, {ID: "3"}, {Name: "No ID"}}
	if err := w.s.SaveStoreWishes(w.ctx, w.u, "gog", "gog", list, wishDay); err != ErrNotFound {
		t.Errorf("saved a wishlist that's off: %v", err)
	}
	w.connect("gog")
	if err := w.s.SaveStoreWishes(w.ctx, w.u, "gog", "old", list, wishDay); err != ErrNotFound {
		t.Errorf("saved with another secret: %v", err)
	}
	w.wishAt("gog", wishDay, list...)
	w.want("2026-12-10", "offered: 3, Kelp, Moth Hotel")

	// Off it, a game goes, and back on it's as it was.
	w.ok(w.s.SkipWish(w.ctx, w.u, w.wishRow("gog", "1"), 0, true))
	w.wishAt("gog", wishDay.Add(time.Hour), list[1])
	w.want("2026-12-10", "offered: Moth Hotel")
	w.wishAt("gog", wishDay.Add(2*time.Hour), list[:2]...)
	const both = "offered: Moth Hotel; skipped: Kelp"
	w.want("2026-12-10", both)
	w.ok(w.s.SetStoreWishlist(w.ctx, w.u, "gog", false))
	w.want("2026-12-10", "")
	w.ok(w.s.SetStoreWishlist(w.ctx, w.u, "gog", true))
	w.want("2026-12-10", both)
	// An empty list is one too.
	w.wishAt("gog", wishDay.Add(3*time.Hour))
	w.want("2026-12-10", "")
	w.wishAt("gog", wishDay.Add(4*time.Hour), list[:2]...)

	// Another account's isn't this one's, until it's read.
	w.ok(w.s.ConnectStore(w.ctx, w.u, "gog", "sam", "gog"))
	w.want("2026-12-10", "")
	w.connect("gog")
	w.wishAt("gog", wishDay.Add(5*time.Hour), list[:2]...)
	_, err := w.s.DisconnectStore(w.ctx, w.u, "gog")
	w.ok(err)
	w.want("2026-12-10", "")
	if a, err := w.s.StoreAccounts(w.ctx, w.u); err != nil || len(a) != 0 {
		t.Errorf("accounts %v, %v", a, err)
	}
}

// When a game is to come is IGDB's to say, and that it's out the store's.
func TestStoreWishDates(t *testing.T) {
	t.Parallel()
	const d0 = "2026-12-10"
	for _, c := range []struct {
		name  string
		wish  StoreWish
		igdb  StoreMatch
		out   int // days until a sync finds it out; 0: never
		wants map[fuzzy.Date]string
	}{
		{"out", StoreWish{}, StoreMatch{}, 0, map[fuzzy.Date]string{d0: "offered"}},
		{"out, by IGDB's date later", StoreWish{}, StoreMatch{Release: "2028"}, 0, map[fuzzy.Date]string{d0: "offered"}},
		{"out long ago", StoreWish{Release: onDay("2020-03-01")}, StoreMatch{}, 0, map[fuzzy.Date]string{d0: "offered"}},
		{"out that day", StoreWish{Release: day(d0)}, StoreMatch{}, 0, map[fuzzy.Date]string{d0: "out"}},
		{"the store's day", StoreWish{Coming: true, Release: onDay("2026-12-20")}, StoreMatch{}, 0, map[fuzzy.Date]string{"2026-12-19": "coming", "2026-12-20": "out"}},
		{"IGDB's over it", StoreWish{Coming: true, Release: onDay("2026-12-31")}, StoreMatch{Release: "2027", Quarter: 1}, 0, map[fuzzy.Date]string{"2027-03-31": "coming", "2027-04-01": "out"}},
		{"IGDB's over by then", StoreWish{Coming: true, Release: onDay("2026-12-20")}, StoreMatch{Release: "2026-12-10"}, 0, map[fuzzy.Date]string{"2026-12-19": "coming", "2026-12-20": "out"}},
		{"both over by then", StoreWish{Coming: true, Release: onDay("2026-12-09")}, StoreMatch{Release: "2026-11"}, 0, map[fuzzy.Date]string{"2030-01-01": "coming"}},
		{"the store's for that day", StoreWish{Coming: true, Release: day(d0)}, StoreMatch{}, 0, map[fuzzy.Date]string{d0: "out"}},
		{"no date", StoreWish{Coming: true}, StoreMatch{}, 0, map[fuzzy.Date]string{"2030-01-01": "coming"}},
		{"out, elsewhere later", StoreWish{Release: onDay("2027-06-01")}, StoreMatch{}, 0, map[fuzzy.Date]string{d0: "offered", "2027-06-02": "offered"}},
		{"seen out a day ahead of the user's", StoreWish{Coming: true}, StoreMatch{}, 1, map[fuzzy.Date]string{d0: "out"}},
		{"out since, undated", StoreWish{Coming: true}, StoreMatch{Release: "2028"}, 3, map[fuzzy.Date]string{"2026-12-13": "out"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newWisher(t)
			w.connect("gog")
			c.wish.ID, c.wish.Name = "1", "Kelp"
			w.wishAt("gog", wishDay, c.wish)
			w.identify(wishDay, map[string]StoreMatch{"Kelp": c.igdb})
			if c.out > 0 {
				c.wish.Coming = false
				w.wishAt("gog", wishDay.AddDate(0, 0, c.out), c.wish)
			}
			for on, want := range c.wants {
				w.want(on, want+": Kelp")
			}
		})
	}

	// It came out the day it was seen to, not the store's date for
	// another platform's, before or after; one the store dates between is.
	w := newWisher(t)
	w.connect("gog")
	wishes := []StoreWish{{ID: "1", Name: "Early"}, {ID: "2", Name: "Late"}, {ID: "3", Name: "Between"}, {ID: "4", Name: "First"}, {ID: "5", Name: "Last"}}
	dates := []string{"2019-05-01", "2027-01-01", "2026-12-12", "2026-12-10", "2026-12-14"}
	for _, coming := range []bool{true, false, false} {
		for i := range wishes {
			wishes[i].Coming = coming
			if !coming {
				wishes[i].Release = day(dates[i])
			}
		}
		at := wishDay
		if !coming {
			at = wishDay.AddDate(0, 0, 4)
		}
		w.wishAt("gog", at, wishes...)
	}
	l, err := w.s.Wishlist(w.ctx, w.u, "2026-12-14", time.UTC)
	w.ok(err)
	got := map[string]fuzzy.Date{}
	for _, g := range l.Out {
		got[g.Name] = g.Release
	}
	want := map[string]fuzzy.Date{"Early": "2026-12-14", "Late": "2026-12-14", "Between": "2026-12-12", "First": "2026-12-10", "Last": "2026-12-14"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("out %v, want %v", got, want)
	}
	// Put off again, it's still to come.
	wishes[0].Coming, wishes[0].Release = true, time.Time{}
	w.wishAt("gog", wishDay.AddDate(0, 0, 5), wishes[0])
	w.want("2026-12-16", "coming: Early")
}

// A game is one, on however many wishlists.
func TestWishlistsTogether(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.connect("gog")
	w.connect("epic")
	added := wishDay.Add(-36 * time.Hour) // between Kelp and Moth Hotel
	w.wish(wishDay, map[int64]WishDetails{1: {Name: "Kelp", IGDBID: 71, Release: "2020"}, 2: {Name: "Moth Hotel", IGDBID: 72, Release: "2028"},
		3: {Name: "Fern", Release: "2020"}, 4: {Name: "Prism", IGDBID: 74, Release: "2006"}})
	w.wishAt("gog", wishDay, StoreWish{ID: "a", Name: "Kelp: Deluxe"}, StoreWish{ID: "b", Name: "Moth Hotel"}, StoreWish{ID: "c", Name: "FERN™", Added: added},
		StoreWish{ID: "d", Name: "Prism"})
	w.wishAt("epic", wishDay, StoreWish{ID: "x", Name: "Moth Hotel"}, StoreWish{ID: "y", Name: "Saltpan"})
	// Two of one title that IGDB tells apart are two.
	w.identify(wishDay, map[string]StoreMatch{"Kelp: Deluxe": {Game: 71}, "Prism": {Game: 75}})
	const all = "offered: Kelp, FERN™, Moth Hotel, Prism, Prism, Saltpan"
	w.want("2026-12-10", all)
	l, err := w.s.Wishlist(w.ctx, w.u, "2026-12-10", time.UTC)
	w.ok(err)
	services := func(g WishlistGame) string { return strings.Join(g.Services, "+") }
	var on []string
	for _, g := range l.Offered {
		on = append(on, services(g))
	}
	if got := strings.Join(on, " "); got != "steam+gog steam+gog steam+gog+epic steam gog epic" {
		t.Errorf("on %s", got)
	}

	// Each finds the others, and skipping one skips all.
	moth := w.wishRow("epic", "x")
	g, err := w.s.Wish(w.ctx, w.u, moth, 0)
	if err != nil || g.Service != "epic" || services(g) != "steam+gog+epic" || fmt.Sprint(g.ExternalIDs) != "map[epic:x gog:b steam:2]" {
		t.Errorf("wish %+v, %v", g, err)
	}
	w.ok(w.s.SkipWish(w.ctx, w.u, moth, 0, true))
	w.want("2026-12-10", "offered: Kelp, FERN™, Prism, Prism, Saltpan; skipped: Moth Hotel")
	w.ok(w.s.SkipWish(w.ctx, w.u, 0, 2, false))
	w.want("2026-12-10", all)
	for _, x := range []struct{ user, row int64 }{{w.u + 1, moth}, {w.u, 999}, {w.u, 0}} {
		if _, err := w.s.Wish(w.ctx, x.user, x.row, 0); err != ErrNotFound {
			t.Errorf("user %d's %d: %v", x.user, x.row, err)
		}
		if err := w.s.SkipWish(w.ctx, x.user, x.row, 0, true); err != ErrNotFound {
			t.Errorf("skipping user %d's %d: %v", x.user, x.row, err)
		}
	}
	// Skipped, it stays so on a wishlist that has it later.
	w.ok(w.s.SkipWish(w.ctx, w.u, 0, 1, true), w.s.SetSteamWishlist(w.ctx, w.u, false))
	w.wishAt("epic", wishDay, StoreWish{ID: "x", Name: "Moth Hotel"}, StoreWish{ID: "y", Name: "Saltpan"}, StoreWish{ID: "z", Name: "Kelp"})
	w.want("2026-12-10", "offered: FERN™, Moth Hotel, Prism, Saltpan; skipped: Kelp")
	w.ok(w.s.SetSteamWishlist(w.ctx, w.u, true), w.s.SkipWish(w.ctx, w.u, 0, 1, false))
	w.wishAt("epic", wishDay.Add(time.Second), StoreWish{ID: "x", Name: "Moth Hotel"}, StoreWish{ID: "y", Name: "Saltpan"})
	w.want("2026-12-10", all)
	// One no longer read isn't said to have it.
	w.ok(w.s.SetStoreWishlist(w.ctx, w.u, "gog", false))
	if g, err := w.s.Wish(w.ctx, w.u, moth, 0); err != nil || services(g) != "steam+epic" {
		t.Errorf("with GOG's off: %+v, %v", g, err)
	}
	w.ok(w.s.SetStoreWishlist(w.ctx, w.u, "gog", true))

	// Owned anywhere, by its game or by its title where IGDB doesn't know
	// one of the two, it's gone from all.
	w.ok(w.s.SaveStoreGames(w.ctx, w.u, "epic", "epic", []StoreOwned{{ID: "k", Name: "Kelp Gold", IGDBID: 71}, {ID: "p", Name: "Prism", IGDBID: 75}, {ID: "f", Name: "Fern", IGDBID: 73}, {ID: "m", Name: "Moth hotel"}}, wishDay))
	w.want("2026-12-10", "offered: Prism, Saltpan")
	w.ok(w.s.SaveStoreGames(w.ctx, w.u, "epic", "epic", nil, wishDay))
	w.want("2026-12-10", all)
	// So is one in the library, by any of its IDs.
	must[int64](t)(w.s.AddEntry(w.ctx, w.u, NewEntry{Type: "game", Title: "Hotel of moths", ExternalIDs: map[string]any{"gog": "b"}}))
	w.want("2026-12-10", "offered: Kelp, FERN™, Prism, Prism, Saltpan")
}

// Out at one store, a game is out, whichever is read first; on the backlog
// too, and once.
func TestWishOutSomewhere(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.connect("gog")
	w.wish(wishDay, map[int64]WishDetails{1: {Name: "Kelp", Release: "2028"}, 2: {Name: "Moth", Release: "2020"}, 3: {Name: "Fern", Release: "2026-12-12"}})
	w.wishAt("gog", wishDay, StoreWish{ID: "1", Name: "Kelp"}, StoreWish{ID: "2", Name: "Moth", Coming: true}, StoreWish{ID: "3", Name: "Fern", Coming: true, Release: onDay("2026-12-12")})
	w.want("2026-12-10", "offered: Kelp, Moth; coming: Fern")
	w.connect("epic")
	w.wishAt("epic", wishDay, StoreWish{ID: "x", Name: "Fern"})
	w.want("2026-12-10", "offered: Kelp, Moth, Fern")
	l, err := w.s.Wishlist(w.ctx, w.u, "2026-12-10", time.UTC)
	w.ok(err)
	if g := l.Offered[2]; g.Service != "epic" || strings.Join(g.Services, "+") != "steam+gog+epic" || len(g.ExternalIDs) != 3 {
		t.Errorf("Fern %+v", g)
	}
	w.wishAt("epic", wishDay.Add(time.Second))
	must[int64](t)(w.s.AddEntry(w.ctx, w.u, NewEntry{Type: "game", Title: "My fern", Backlog: true, ExternalIDs: map[string]any{"gog": "3"}}))
	w.want("2026-12-10", "offered: Kelp, Moth")
	w.want("2026-12-12", "out: My fern; offered: Kelp, Moth")
}

func TestStoreWishesToAsk(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.connect("gog")
	w.wishAt("gog", wishDay, StoreWish{ID: "1", Name: "Known", IGDBUIDs: []string{"1"}}, StoreWish{ID: "2", Name: "Unknown"}, StoreWish{ID: "3", Name: "Coming", Coming: true}, StoreWish{ID: "4", Name: "Coverless"})
	w.identify(wishDay, map[string]StoreMatch{"Known": {Game: 71, CoverURL: "a"}, "Unknown": {}, "Coming": {Game: 73, CoverURL: "b", Release: "2028", Quarter: 2}, "Coverless": {Game: 74}})
	before, after := wishDay, wishDay.Add(time.Second)
	asks := func(what string, recheck, daily time.Time, want ...string) {
		t.Helper()
		var names []string
		for _, g := range w.toAsk(recheck, daily) {
			names = append(names, g.Name)
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s: %v, want %v", what, names, want)
		}
		if users := must[[]int64](t)(shared(w.s).StoreUsersToMatch(w.ctx, recheck, daily)); (len(users) == 1) != (len(want) > 0) {
			t.Errorf("%s: users %v", what, users)
		}
	}
	asks("just asked", before, before)
	asks("a day later", before, after, "Coming")
	asks("a month later", after, after, "Unknown", "Coming", "Coverless")
	if got := must[[]StoreUnmatched](t)(w.s.StoreWishesToAsk(w.ctx, w.u, after, after, 2)); len(got) != 2 {
		t.Errorf("two at most: %v", got)
	}
	if got := must[[]StoreUnmatched](t)(w.s.StoreWishesToAsk(w.ctx, w.u+1, after, after, 2)); len(got) != 0 {
		t.Errorf("another user's: %v", got)
	}

	// No answer leaves the date there was; another, its precision too.
	coming := func(what string, m StoreMatch, release fuzzy.Date, quarter int) {
		t.Helper()
		w.identify(wishDay, map[string]StoreMatch{"Coming": m})
		g, err := w.s.Wish(w.ctx, w.u, w.wishRow("gog", "3"), 0)
		if err != nil || g.Release != release || g.Quarter != quarter || g.IGDBID != 73 || g.CoverURL != "b" {
			t.Errorf("%s: %+v, %v", what, g, err)
		}
	}
	coming("no answer", StoreMatch{}, "2028", 2)
	coming("a day", StoreMatch{Game: 73, Release: "2028-04-05"}, "2028-04-05", 0)

	// Its name or IDs changed, one IGDB didn't know is asked about anew.
	w.wishAt("gog", wishDay, StoreWish{ID: "1", Name: "Known, renamed"}, StoreWish{ID: "2", Name: "Unknown", IGDBUIDs: []string{"2"}}, StoreWish{ID: "4", Name: ""})
	asks("renamed", before, before, "Unknown")
	stale := w.toAsk(before, before)[0]
	stale.IGDBUIDs = nil
	w.ok(w.s.SetStoreWishMatches(w.ctx, w.u, []StoreMatch{{Asked: stale, Game: 99}}, wishDay))
	asks("answered about what it was", before, before, "Unknown")
	w.ok(w.s.SetStoreWishlist(w.ctx, w.u, "gog", false))
	asks("off", after, after)
}

func TestStoreWishCovers(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.connect("gog")
	w.ok(w.s.SaveStoreGames(w.ctx, w.u, "gog", "gog", []StoreOwned{{ID: "9", Name: "Owned", CoverURL: "owned"}}, wishDay))
	w.wishAt("gog", wishDay, StoreWish{ID: "1", Name: "Kelp", CoverURL: "store"}, StoreWish{ID: "2", Name: "Moth"})
	owned, wished := StoreCover{ID: rowOf(t, w.s, w.u, "gog", "9"), URL: "owned"}, StoreCover{ID: w.wishRow("gog", "1"), Wish: true, URL: "store"}
	todo := func(want ...StoreCover) {
		t.Helper()
		if got := must[[]StoreCover](t)(w.s.StoreCoversToFetch(w.ctx, w.u)); !slices.Equal(got, want) {
			t.Errorf("to fetch %+v, want %+v", got, want)
		}
	}
	todo(owned, wished)
	if _, err := w.s.SetStoreCover(w.ctx, w.u, StoreCover{ID: wished.ID, Wish: true, URL: "old"}, "x.jpg"); !errors.Is(err, ErrStale) {
		t.Errorf("a cover from elsewhere: %v", err)
	}
	must[string](t)(w.s.SetStoreCover(w.ctx, w.u, wished, "wished.jpg"))
	todo(owned)
	if g, err := w.s.Wish(w.ctx, w.u, wished.ID, 0); err != nil || g.Cover != "wished.jpg" || g.CoverURL != "store" {
		t.Errorf("wish %+v, %v", g, err)
	}
	if !must[bool](t)(w.s.CoverVisible(w.ctx, w.u, "wished.jpg")) || must[bool](t)(w.s.CoverVisible(w.ctx, w.u+1, "wished.jpg")) {
		t.Error("the cover is the user's to see, and only theirs")
	}
	w.identify(wishDay, map[string]StoreMatch{"Kelp": {Game: 71, CoverURL: "igdb"}})
	wished.URL = "igdb"
	todo(owned, wished)
	w.ok(w.s.SetStoreWishlist(w.ctx, w.u, "gog", false))
	todo(owned)
}

// Which copies are one game doesn't hang on which is read first.
func TestWishGroups(t *testing.T) {
	t.Parallel()
	a := WishlistGame{ID: 1, Service: "steam", title: "fog lamp"}
	b := WishlistGame{ID: 2, Service: "gog", title: "fog lamp deluxe", IGDBID: 42}
	c := WishlistGame{ID: 3, Service: "epic", title: "fog lamp", IGDBID: 42}
	d := WishlistGame{ID: 4, Service: "epic", title: "fog lamp", IGDBID: 43}
	tracked := WishlistGame{ID: 5, Service: "itch", title: "fog lamp", EntryID: 9}
	untitled, other := WishlistGame{ID: 6, Service: "gog"}, WishlistGame{ID: 7, Service: "epic"}
	twin := WishlistGame{ID: 8, Service: "steam", title: "fog lamp"}
	mine := WishlistGame{ID: 9, Service: "steam", title: "fog lamp", IGDBID: 44, EntryID: 8}
	renamed := WishlistGame{ID: 10, Service: "gog", title: "lamp", EntryID: 9}
	late := WishlistGame{ID: 11, Service: "steam", title: "lamp"}
	for _, x := range []struct {
		list []WishlistGame
		want string
	}{
		{[]WishlistGame{a, b, c}, "1=2=3"}, {[]WishlistGame{b, a, c}, "2=1=3"}, {[]WishlistGame{c, b, a}, "3=2=1"},
		{[]WishlistGame{a, c, d}, "1=3 4"}, {[]WishlistGame{d, c, a}, "4=1 3"}, {[]WishlistGame{b, a}, "2 1"},
		{[]WishlistGame{b, c, tracked}, "2=3=5(9)"}, {[]WishlistGame{tracked, c, b}, "5=3=2(9)"},
		{[]WishlistGame{untitled, other}, "6 7"},
		{[]WishlistGame{a, twin}, "1 8"}, {[]WishlistGame{a, mine}, "1 9(8)"}, {[]WishlistGame{a, twin, c}, "1=3 8"},
		{[]WishlistGame{tracked, mine}, "5(9) 9(8)"},
		{[]WishlistGame{c, tracked, a}, "3=5=1(9)"}, {[]WishlistGame{a, tracked, c}, "1=5=3(9)"},
		{[]WishlistGame{renamed, tracked, c, late}, "10=5=3=11(9)"},
		{[]WishlistGame{b, {ID: 12, Service: "epic", IGDBID: 42, EntryID: 9}}, "2=12(9)"},
	} {
		groupWishes(x.list)
		var order []int
		of := map[int][]string{}
		entry := map[int]int64{}
		for _, g := range x.list {
			if of[g.group] == nil {
				order, entry[g.group] = append(order, g.group), g.EntryID
			}
			if g.EntryID != entry[g.group] {
				t.Errorf("one game on entries %d and %d", g.EntryID, entry[g.group])
			}
			of[g.group] = append(of[g.group], fmt.Sprint(g.ID))
		}
		var got []string
		for _, k := range order {
			s := strings.Join(of[k], "=")
			if entry[k] != 0 {
				s += fmt.Sprintf("(%d)", entry[k])
			}
			got = append(got, s)
		}
		if s := strings.Join(got, " "); s != x.want {
			t.Errorf("got %s, want %s", s, x.want)
		}
	}
}

// A row has what any of its copies knows, whichever it's shown as.
func TestWishKnowsWhatCopiesDo(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.connect("gog")
	w.connect("epic")
	w.wishAt("gog", wishDay, StoreWish{ID: "a", Name: "Fern", Added: wishDay.AddDate(0, 0, -9)})
	w.identify(wishDay, map[string]StoreMatch{"Fern": {Game: 7, CoverURL: "https://images.igdb.com/fern.jpg"}})
	w.wishAt("epic", wishDay, StoreWish{ID: "x", Name: "Fern", Added: wishDay.AddDate(0, 0, -1)})
	check := func(g WishlistGame) {
		t.Helper()
		if g.Service != "epic" || g.IGDBID != 7 || g.CoverURL != "https://images.igdb.com/fern.jpg" {
			t.Errorf("%+v", g)
		}
	}
	l, err := w.s.Wishlist(w.ctx, w.u, "2026-12-10", time.UTC)
	w.ok(err)
	if len(l.Offered) != 1 {
		t.Fatalf("%+v", l)
	}
	check(l.Offered[0])
	check(must[WishlistGame](t)(w.s.Wish(w.ctx, w.u, w.wishRow("epic", "x"), 0)))

	// The one that has a date gives it.
	w.wishAt("gog", wishDay, StoreWish{ID: "b", Name: "Moss", Coming: true, Release: onDay("2027-02-02"), Added: wishDay.AddDate(0, 0, -9)})
	w.wishAt("epic", wishDay, StoreWish{ID: "y", Name: "Moss", Coming: true, Added: wishDay.AddDate(0, 0, -1)})
	l, err = w.s.Wishlist(w.ctx, w.u, "2026-12-10", time.UTC)
	w.ok(err)
	if len(l.Coming) != 1 || l.Coming[0].Release != "2027-02-02" || len(l.Coming[0].Services) != 2 {
		t.Errorf("coming %+v", l.Coming)
	}
}

// Two of one title on Steam are two games: owning, tracking or skipping
// one leaves the other.
func TestSteamTwins(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.wish(wishDay, map[int64]WishDetails{1: {Name: "Prism", Release: "2006"}, 2: {Name: "Prism", IGDBID: 5, Release: "2020"}})
	const both = "offered: Prism, Prism"
	w.want("2026-12-10", both)
	w.ok(w.s.SkipWish(w.ctx, w.u, 0, 1, true))
	w.want("2026-12-10", "offered: Prism; skipped: Prism")
	w.ok(w.s.SkipWish(w.ctx, w.u, 0, 1, false))
	must[int64](t)(w.s.AddEntry(w.ctx, w.u, NewEntry{Type: "game", Title: "Prism", ExternalIDs: map[string]any{"steam": "1"}}))
	w.want("2026-12-10", "offered: Prism")

	w = newWisher(t)
	w.connect("gog")
	w.ok(w.s.SaveSteamGames(w.ctx, w.u, []SteamOwned{{AppID: 3, Name: "Prism"}}, wishDay))
	w.wish(wishDay, map[int64]WishDetails{1: {Name: "Prism", Release: "2006"}})
	w.want("2026-12-10", "offered: Prism")
	w.wishAt("gog", wishDay, StoreWish{ID: "a", Name: "Prism"})
	w.want("2026-12-10", "")
}

// A cover goes with where it's from.
func TestWishAlso(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ g, o, want [2]string }{
		{[2]string{"", "u1"}, [2]string{"f2", "u2"}, [2]string{"f2", "u2"}},
		{[2]string{"", "u1"}, [2]string{"", "u2"}, [2]string{"", "u1"}},
		{[2]string{"", ""}, [2]string{"", "u2"}, [2]string{"", "u2"}},
		{[2]string{"f1", "u1"}, [2]string{"f2", "u2"}, [2]string{"f1", "u1"}},
		{[2]string{"f1", ""}, [2]string{"f2", "u2"}, [2]string{"f1", ""}},
	} {
		g := WishlistGame{Cover: c.g[0], CoverURL: c.g[1]}
		g.also(WishlistGame{Cover: c.o[0], CoverURL: c.o[1]})
		if got := [2]string{g.Cover, g.CoverURL}; got != c.want {
			t.Errorf("%q and %q: %q, want %q", c.g, c.o, got, c.want)
		}
	}
}

// Come out at one store, a game out at another before it was wished for
// isn't news.
func TestWishOutElsewhereBefore(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.connect("gog")
	w.connect("epic")
	w.wishAt("gog", wishDay, StoreWish{ID: "a", Name: "Kelp", Coming: true, Release: onDay("2026-12-12")})
	w.want("2026-12-12", "out: Kelp")
	w.wishAt("epic", wishDay, StoreWish{ID: "x", Name: "Kelp", Release: onDay("2020-03-01")})
	w.want("2026-12-12", "offered: Kelp")
	// Wished for again once out, it still came out since.
	w = newWisher(t)
	w.connect("gog")
	w.connect("epic")
	w.wishAt("gog", wishDay, StoreWish{ID: "a", Name: "Kelp", Coming: true, Release: onDay("2026-12-12")})
	w.wishAt("epic", wishDay.AddDate(0, 0, 9), StoreWish{ID: "x", Name: "Kelp", Release: onDay("2026-12-12")})
	w.want("2026-12-19", "out: Kelp")
}

// What owning, wishing elsewhere or taking off one copy says of the rest.
func TestWishCopiesChange(t *testing.T) {
	t.Parallel()
	later := func(n int) time.Time { return wishDay.AddDate(0, 0, n) }
	setup := func(t *testing.T) wisher {
		w := newWisher(t)
		for _, service := range []string{"gog", "epic", "itch"} {
			w.connect(service)
		}
		return w
	}
	fern := func(id string) StoreWish { return StoreWish{ID: id, Name: "Fern"} }
	t.Run("another of its title is owned", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		w.wishAt("gog", wishDay, fern("a"))
		w.identify(wishDay, map[string]StoreMatch{"Fern": {Game: 1}})
		w.ok(w.s.SaveStoreGames(w.ctx, w.u, "epic", "epic", []StoreOwned{{ID: "k", Name: "Fern", IGDBID: 2}}, wishDay))
		w.want("2026-12-10", "offered: Fern")
		w.wishAt("itch", wishDay, fern("i"))
		w.want("2026-12-10", "offered: Fern")
	})
	t.Run("a later date comes", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		g := fern("a")
		g.Release = onDay("2026-12-20")
		w.wishAt("gog", wishDay, g)
		w.wishAt("gog", later(11), g)
		w.want("2026-12-21", "offered: Fern")
	})
	t.Run("out elsewhere, undated", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		g := fern("a")
		g.Coming, g.Release = true, onDay("2026-12-12")
		w.wishAt("gog", wishDay, g)
		w.wishAt("epic", wishDay.Add(5*time.Minute), fern("x")) // each store has its own sync
		w.want("2026-12-12", "offered: Fern")
		w.wishAt("epic", later(5))
		w.want("2026-12-12", "out: Fern")
		// Wished for there once it's out, it may have come out since too.
		w.wishAt("itch", later(6), fern("i"))
		w.want("2026-12-16", "out: Fern")
	})
	t.Run("out at one, to come at another wished for before", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		g, x := fern("a"), fern("x")
		g.Coming, g.Added, x.Added = true, wishDay.AddDate(0, 0, -9), wishDay.AddDate(0, 0, -1)
		w.wishAt("gog", wishDay, g)
		w.wishAt("epic", wishDay, x)
		w.want("2026-12-10", "offered: Fern")
	})
	t.Run("one on a wishlist turned off", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		w.wishAt("gog", wishDay, fern("a"))
		x := fern("x")
		x.Release = onDay("2026-12-15")
		w.wishAt("epic", later(10), x)
		w.ok(w.s.SetStoreWishlist(w.ctx, w.u, "gog", false))
		w.want("2026-12-20", "offered: Fern") // since before it was wished for, as far as is read
	})
	t.Run("IGDB's date is every copy's", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		g, x := fern("a"), fern("x")
		g.Coming, g.Added = true, wishDay.AddDate(0, 0, -9)
		x.Coming, x.Added, x.Release = true, wishDay.AddDate(0, 0, -1), onDay("2027-02-02")
		w.wishAt("gog", wishDay, g)
		w.identify(wishDay, map[string]StoreMatch{"Fern": {Game: 7, Release: "2028", Quarter: 2}})
		w.wishAt("epic", wishDay, x)
		l, err := w.s.Wishlist(w.ctx, w.u, "2027-02-03", time.UTC)
		w.ok(err)
		if len(l.Coming) != 1 || l.Coming[0].Service != "epic" || l.Coming[0].Release != "2028" || l.Coming[0].Quarter != 2 {
			t.Errorf("%+v", l)
		}
		own := func(what string) {
			t.Helper()
			l, err := w.s.Wishlist(w.ctx, w.u, "2026-12-11", time.UTC)
			w.ok(err)
			if i := slices.IndexFunc(l.Coming, func(g WishlistGame) bool { return g.Service == "epic" }); i < 0 || l.Coming[i].Release != "2027-02-02" || l.Coming[i].Quarter != 0 {
				t.Errorf("%s: %+v", what, l)
			}
		}
		w.ok(w.s.SetStoreWishlist(w.ctx, w.u, "gog", false))
		own("GOG's not read")
		w.ok(w.s.SetStoreWishlist(w.ctx, w.u, "gog", true))
		// Off its wishlist, nor is its date asked about any more.
		w.wishAt("gog", later(1))
		own("off GOG's")
		w.wish(wishDay.AddDate(0, 0, -20), map[int64]WishDetails{5: {Name: "Fern", IGDBID: 7, Release: "2028", Quarter: 3}})
		l, err = w.s.Wishlist(w.ctx, w.u, "2027-02-03", time.UTC)
		w.ok(err)
		if len(l.Coming) != 1 || l.Coming[0].Service != "epic" || l.Coming[0].Release != "2028" || l.Coming[0].Quarter != 3 {
			t.Errorf("Steam's too: %+v", l)
		}
	})
	t.Run("the backlog's, still to come elsewhere", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		must[int64](t)(w.s.AddEntry(w.ctx, w.u, NewEntry{Type: "game", Title: "Fern", Backlog: true, ExternalIDs: map[string]any{"gog": "a"}}))
		g, x := fern("a"), fern("x")
		g.Release, x.Coming, x.CoverURL = onDay("2026-12-12"), true, "https://images.gog-statics.com/x.jpg"
		w.wishAt("epic", wishDay, x)
		w.wishAt("gog", later(2), g)
		l, err := w.s.Wishlist(w.ctx, w.u, "2026-12-12", time.UTC)
		w.ok(err)
		if len(l.Out) != 1 || l.Out[0].Service != "gog" || len(l.Out[0].Services) != 2 || l.Out[0].CoverURL != x.CoverURL {
			t.Errorf("%+v", l)
		}
		w.wishAt("epic", later(2))
		l, err = w.s.Wishlist(w.ctx, w.u, "2026-12-12", time.UTC)
		w.ok(err)
		if len(l.Out) != 1 || len(l.Out[0].Services) != 1 {
			t.Errorf("off Epic's: %+v", l)
		}
	})
	t.Run("read twice in a second", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		w.wishAt("gog", wishDay, fern("a"))
		w.wishAt("gog", wishDay)
		w.want("2026-12-10", "")
		w.wishAt("gog", wishDay, fern("a"))
		w.want("2026-12-10", "offered: Fern")
	})
	t.Run("all are skipped", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		w.wishAt("gog", wishDay, fern("a"))
		w.wishAt("epic", wishDay, fern("x"))
		w.wishAt("itch", wishDay, fern("i"))
		w.ok(w.s.SkipWish(w.ctx, w.u, w.wishRow("epic", "x"), 0, true))
		var n int
		w.ok(w.s.DB.QueryRowContext(w.ctx, `SELECT count(*) FROM store_wishes WHERE skipped_at IS NOT NULL`).Scan(&n))
		if n != 3 {
			t.Errorf("%d of 3 skipped", n)
		}
	})
	t.Run("known by one off its wishlist", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		w.wishAt("gog", wishDay, fern("a"))
		w.identify(wishDay, map[string]StoreMatch{"Fern": {Game: 7}})
		w.wishAt("gog", later(1))
		w.wishAt("itch", later(1), fern("i"))
		if g := must[WishlistGame](t)(w.s.Wish(w.ctx, w.u, w.wishRow("itch", "i"), 0)); g.IGDBID != 7 || len(g.Services) != 1 {
			t.Errorf("%+v", g)
		}
	})
	t.Run("the backlog's moves store", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		must[int64](t)(w.s.AddEntry(w.ctx, w.u, NewEntry{Type: "game", Title: "Fern", Backlog: true, ExternalIDs: map[string]any{"gog": "a"}}))
		g := fern("a")
		g.Coming, g.Release = true, onDay("2026-12-12")
		w.wishAt("gog", wishDay, g)
		w.wishAt("gog", later(3))
		w.want("2026-12-14", "out: Fern")
		w.wishAt("epic", later(4), StoreWish{ID: "x", Name: "Fern", Release: onDay("2026-12-12")})
		w.want("2026-12-14", "out: Fern")
	})
	t.Run("listed anew", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		w.wishAt("epic", wishDay, fern("x"))
		w.wishAt("gog", wishDay, fern("a"))
		w.wishAt("epic", later(1), fern("y"))
		w.want("2026-12-11", "offered: Fern")
	})
	t.Run("another of a skipped one's title", func(t *testing.T) {
		t.Parallel()
		w := setup(t)
		w.wishAt("gog", wishDay, fern("a"))
		w.identify(wishDay, map[string]StoreMatch{"Fern": {Game: 1}})
		w.wishAt("itch", wishDay, fern("i"))
		w.ok(w.s.SkipWish(w.ctx, w.u, w.wishRow("itch", "i"), 0, true))
		w.wish(later(1), map[int64]WishDetails{1: {Name: "Fern", IGDBID: 2, Release: "2020"}})
		w.want("2026-12-11", "offered: Fern; skipped: Fern")
	})
}

// Two editions on one backlog entry are one, to skip as to show.
func TestSkipEditionsOfEntry(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.connect("gog")
	w.wish(wishDay, map[int64]WishDetails{1: {Name: "Kelp Deluxe", IGDBID: 71, Release: "2026-12-12"}})
	w.wishAt("gog", wishDay, StoreWish{ID: "a", Name: "Kelp Gold", Release: onDay("2026-12-12"), Coming: true})
	must[int64](t)(w.s.AddEntry(w.ctx, w.u, NewEntry{Type: "game", Title: "Kelp", Backlog: true, ExternalIDs: map[string]any{"steam": "1", "gog": "a"}}))
	w.want("2026-12-12", "out: Kelp")
	w.ok(w.s.SkipWish(w.ctx, w.u, 0, 1, true))
	w.want("2026-12-12", "skipped: Kelp")
	w.ok(w.s.SetSteamWishlist(w.ctx, w.u, false))
	w.want("2026-12-12", "skipped: Kelp")
}
