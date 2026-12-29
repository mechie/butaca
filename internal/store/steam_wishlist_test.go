package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

const wishAccount = "76561190000000001"

// wisher is a user whose wishlist a sync read on 2026-12-10.
type wisher struct {
	*testing.T
	s   *Store
	u   int64
	ctx context.Context
}

var wishDay = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func newWisher(t *testing.T) wisher {
	t.Helper()
	s := newStore(t)
	u := user(t, s, "alex@example.com")
	w := wisher{t, s, u, t.Context()}
	w.ok(s.SetSteamID(w.ctx, u, wishAccount), s.SetSteamWishlist(w.ctx, u, true))
	return w
}

func (w wisher) ok(errs ...error) {
	w.Helper()
	for _, err := range errs {
		if err != nil {
			w.Fatal(err)
		}
	}
}

// wish puts games on the wishlist, by app, as a sync at finds them.
func (w wisher) wish(at time.Time, games map[int64]WishDetails) {
	w.Helper()
	var wishes []SteamWish
	var apps []int64
	for app := range games {
		apps = append(apps, app)
	}
	slices.Sort(apps)
	for _, app := range apps {
		wishes = append(wishes, SteamWish{AppID: app, Added: wishDay.AddDate(0, 0, -int(app))})
	}
	w.ok(w.s.SaveSteamWishlist(w.ctx, w.u, wishAccount, wishes, at),
		w.s.SetSteamWishDetails(w.ctx, w.u, wishAccount, apps, games, at))
}

// want checks what the inbox holds on a day: "out: A, B; coming: C".
func (w wisher) want(today fuzzy.Date, want string) {
	w.Helper()
	l, err := w.s.Wishlist(w.ctx, w.u, today, time.UTC)
	w.ok(err)
	var got []string
	for _, p := range []struct {
		name  string
		games []WishlistGame
	}{{"out", l.Out}, {"offered", l.Offered}, {"coming", l.Coming}, {"skipped", l.Skipped}} {
		var names []string
		for _, g := range p.games {
			names = append(names, g.Name)
		}
		if len(names) > 0 {
			got = append(got, p.name+": "+strings.Join(names, ", "))
		}
	}
	if g := strings.Join(got, "; "); g != want {
		w.Errorf("on %s: %q, want %q", today, g, want)
	}
	n, err := w.s.Waiting(w.ctx, w.u, today, time.UTC)
	w.ok(err)
	if n.Inbox != len(l.Out)+len(l.Offered) {
		w.Errorf("on %s: the inbox counts %d, want %d", today, n.Inbox, len(l.Out)+len(l.Offered))
	}
}

// West of UTC a sync late in the day is still that day's.
func TestWishlistSeenLocally(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	west := time.FixedZone("west", -8*3600)
	w.wish(time.Date(2026, 12, 11, 0, 30, 0, 0, time.UTC), map[int64]WishDetails{1: {Name: "Kelp", Release: "2026-12-10"}})
	must[int64](w.T)(w.s.AddEntry(w.ctx, w.u, NewEntry{Type: "game", Title: "Kelp", Backlog: true, ExternalIDs: map[string]any{"steam": "1"}}))
	for loc, want := range map[*time.Location]int{west: 1, time.UTC: 0} {
		l, err := w.s.Wishlist(w.ctx, w.u, "2026-12-10", loc)
		w.ok(err)
		if n := must[Waiting](w.T)(w.s.Waiting(w.ctx, w.u, "2026-12-10", loc)).Inbox; len(l.Out) != want || n != want {
			w.Errorf("%s: out %v and %d counted, want %d", loc, l.Out, n, want)
		}
	}
}

// A game Steam says is out, with no date, came out when a sync saw that,
// unless it was out already; on the backlog too.
func TestWishOutBeforeItsDate(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.wish(wishDay, map[int64]WishDetails{1: {Name: "Kelp", Release: "2027", Quarter: 2}, 2: {Name: "Moss", Release: "2026-12-12"}, 3: {Name: "Fern", Unreleased: true}, 4: {Name: "Old"}})
	must[int64](w.T)(w.s.AddEntry(w.ctx, w.u, NewEntry{Type: "game", Title: "Kelp", Backlog: true, ExternalIDs: map[string]any{"steam": "1"}}))
	w.want("2026-12-13", "out: Moss; offered: Old; coming: Fern")
	w.wish(wishDay.AddDate(0, 0, 3), map[int64]WishDetails{1: {Out: true}, 2: {Out: true}, 3: {Out: true}, 4: {Out: true}})
	w.want("2026-12-13", "out: Kelp, Fern, Moss; offered: Old")
}

func TestWishlistDays(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		release fuzzy.Date
		quarter int
		on      map[fuzzy.Date]string
	}{
		{"2026-12-20", 0, map[fuzzy.Date]string{"2026-12-19": "coming", "2026-12-20": "out", "2027-05-01": "out"}},
		{"2026-12-10", 0, map[fuzzy.Date]string{"2026-12-10": "out"}},
		{"2026-12-09", 0, map[fuzzy.Date]string{"2026-12-10": "offered"}},
		{"2027-02", 0, map[fuzzy.Date]string{"2027-02-28": "coming", "2027-03-01": "out"}},
		{"2026-11", 0, map[fuzzy.Date]string{"2026-12-10": "offered"}},
		{"2026-12", 0, map[fuzzy.Date]string{"2026-12-31": "coming", "2027-01-01": "out"}},
		{"2027", 1, map[fuzzy.Date]string{"2027-03-31": "coming", "2027-04-01": "out"}},
		{"2027", 4, map[fuzzy.Date]string{"2027-12-31": "coming", "2028-01-01": "out"}},
		{"2026", 3, map[fuzzy.Date]string{"2026-12-10": "offered"}},
		{"2027", 0, map[fuzzy.Date]string{"2027-12-31": "coming", "2028-01-01": "out"}},
		{"2025", 0, map[fuzzy.Date]string{"2026-12-10": "offered"}},
	} {
		w := newWisher(t)
		w.wish(wishDay, map[int64]WishDetails{1: {Name: "Kelp", Release: c.release, Quarter: c.quarter}})
		for day, want := range c.on {
			w.want(day, want+": Kelp")
		}
	}
	w := newWisher(t)
	w.wish(wishDay, map[int64]WishDetails{1: {Name: "Someday", Unreleased: true}, 2: {Name: "Undated"}, 3: {}})
	w.want("2030-01-01", "offered: Undated; coming: Someday")
}

func TestWishlistOrder(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.wish(wishDay, map[int64]WishDetails{
		1: {Name: "TBA", Unreleased: true}, 2: {Name: "Year", Release: "2028"}, 3: {Name: "Quarter", Release: "2028", Quarter: 2},
		4: {Name: "Month", Release: "2028-06"}, 5: {Name: "Day", Release: "2028-06-30"}, 6: {Name: "July", Release: "2028-07-01"},
		7: {Name: "Newer wish", Release: "2020"}, 8: {Name: "Older wish", Release: "2021"},
		9: {Name: "Out first", Release: "2026-12-11"}, 10: {Name: "Out last", Release: "2026-12-12"},
	})
	w.want("2026-12-12", "out: Out last, Out first; offered: Newer wish, Older wish; coming: Day, Quarter, Month, July, Year, TBA")
}

func TestWishlistKeepsOff(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	games := map[int64]WishDetails{
		1: {Name: "Free", IGDBID: 71, Release: "2020"}, 2: {Name: "Owned", IGDBID: 72, Release: "2020"},
		3: {Name: "Owned edition", IGDBID: 73, Release: "2020"}, 4: {Name: "In library", IGDBID: 74, Release: "2026-12-20"},
		5: {Name: "Backlogged", IGDBID: 75, Release: "2026-12-20"}, 6: {Name: "Free, deluxe", IGDBID: 71, Release: "2020"},
		7: {Name: "Leaves", Release: "2020"}, 8: {Name: "Old backlog", IGDBID: 78, Release: "2020"},
	}
	w.wish(wishDay, games)
	w.ok(w.s.SaveSteamGames(w.ctx, w.u, []SteamOwned{{AppID: 2, Name: "Owned"}, {AppID: 33, Name: "Owned"}}, wishDay),
		w.s.SetSteamMatches(w.ctx, w.u, []int64{33}, map[int64]SteamMatch{33: {Game: 73}}, wishDay))
	add := func(title string, backlog bool, app int) int64 {
		w.Helper()
		id, err := w.s.AddEntry(w.ctx, w.u, NewEntry{Type: "game", Title: title, Backlog: backlog, ExternalIDs: map[string]any{"steam": fmt.Sprint(app)}})
		w.ok(err)
		return id
	}
	add("Mine", false, 4)
	entry := add("My title", true, 5)
	add("Old", true, 8)
	w.want("2026-12-19", "offered: Free, Leaves")
	// Out on the day, under the entry's own title.
	w.want("2026-12-20", "out: My title; offered: Free, Leaves")

	// Off the wishlist: gone, but for what waits on the backlog.
	later := wishDay.AddDate(0, 0, 1)
	delete(games, 7)
	delete(games, 5)
	w.wish(later, games)
	w.want("2026-12-20", "out: My title; offered: Free")
	// Back on it, as it was.
	games[7] = WishDetails{}
	w.wish(later.AddDate(0, 0, 1), games)
	w.want("2026-12-19", "offered: Free, Leaves")

	// Started, it's no news.
	_, err := w.s.AddPass(w.ctx, w.u, entry, PassInput{Status: "in_progress"})
	w.ok(err)
	w.want("2026-12-20", "offered: Free, Leaves")
}

func TestWishlistSkip(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	games := map[int64]WishDetails{
		1: {Name: "Free", IGDBID: 71, Release: "2020"}, 2: {Name: "Free, deluxe", IGDBID: 71, Release: "2020"},
		3: {Name: "Soon", Release: "2026-12-20"}, 4: {Name: "No match", Release: "2020"},
	}
	w.wish(wishDay, games)
	w.ok(w.s.SkipWish(w.ctx, w.u, 0, 1, true), w.s.SkipWish(w.ctx, w.u, 0, 3, true))
	const skipped = "offered: No match; skipped: Free, Soon"
	w.want("2026-12-10", skipped)
	// So does an edition wished for later, the first gone or not.
	games[5] = WishDetails{Name: "Free, gold", IGDBID: 71, Release: "2020"}
	w.wish(wishDay, games)
	w.want("2026-12-10", skipped)
	delete(games, 1)
	delete(games, 2)
	w.wish(wishDay.Add(time.Hour), games)
	w.want("2026-12-10", "offered: No match; skipped: Soon, Free, gold")
	w.ok(w.s.SkipWish(w.ctx, w.u, 0, 5, false))
	w.want("2026-12-10", "offered: No match, Free, gold; skipped: Soon")
	w.ok(w.s.SkipWish(w.ctx, w.u, 0, 5, true))
	delete(games, 5)
	games[1], games[2] = WishDetails{Name: "Free", IGDBID: 71, Release: "2020"}, WishDetails{Name: "Free, deluxe", IGDBID: 71, Release: "2020"}
	// They stay skipped through a sync, the day it's out, and off and on.
	w.wish(wishDay.AddDate(0, 0, 1), games)
	w.want("2026-12-20", skipped)
	w.ok(w.s.SetSteamWishlist(w.ctx, w.u, false))
	w.want("2026-12-20", "")
	w.ok(w.s.SetSteamWishlist(w.ctx, w.u, true))
	w.want("2026-12-20", skipped)

	// Another account has its own wishlist; back on the first, its skips.
	const other = "76561190000000002"
	w.ok(w.s.SetSteamID(w.ctx, w.u, other))
	w.want("2026-12-20", "")
	w.ok(w.s.SaveSteamWishlist(w.ctx, w.u, other, []SteamWish{{AppID: 1}}, wishDay),
		w.s.SetSteamWishDetails(w.ctx, w.u, other, []int64{1}, games, wishDay))
	w.want("2026-12-20", "offered: Free")
	if err := w.s.SaveSteamWishlist(w.ctx, w.u, wishAccount, []SteamWish{{AppID: 9}}, wishDay); err == nil {
		t.Error("saved a wishlist read for the account before")
	}
	w.ok(w.s.SetSteamID(w.ctx, w.u, ""))
	w.want("2026-12-20", "")
	w.ok(w.s.SetSteamID(w.ctx, w.u, wishAccount))
	w.want("2026-12-20", skipped)

	w.ok(w.s.SkipWish(w.ctx, w.u, 0, 2, false), w.s.SkipWish(w.ctx, w.u, 0, 3, false))
	w.want("2026-12-20", "out: Soon; offered: Free, No match")
	if err := w.s.SkipWish(w.ctx, w.u, 0, 99, true); err != ErrNotFound {
		t.Errorf("skipping a game not on it: %v", err)
	}
	if err := w.s.SkipWish(w.ctx, w.u+1, 0, 1, true); err != ErrNotFound {
		t.Errorf("skipping another user's: %v", err)
	}
}

func TestSteamWish(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.wish(wishDay, map[int64]WishDetails{1: {Name: "Kelp", CoverURL: "x"}, 2: {Name: "Moth", CoverURL: "x"}, 3: {}})
	if n, err := w.s.SteamWished(w.ctx, w.u); err != nil || n != 3 {
		t.Errorf("%d listed, %v", n, err)
	}
	if g, err := w.s.Wish(w.ctx, w.u, 0, 1); err != nil || g.Name != "Kelp" || !g.Added.Equal(wishDay.AddDate(0, 0, -1)) {
		t.Errorf("wish %+v, %v", g, err)
	}
	for _, x := range []struct{ user, app int64 }{{w.u, 3}, {w.u, 9}, {w.u + 1, 1}} {
		if _, err := w.s.Wish(w.ctx, x.user, 0, x.app); err != ErrNotFound {
			t.Errorf("user %d's app %d: %v", x.user, x.app, err)
		}
	}

	toFetch := func(want ...int64) {
		t.Helper()
		todo, err := w.s.SteamWishCoversToFetch(w.ctx, w.u, wishAccount)
		var apps []int64
		for _, c := range todo {
			apps = append(apps, c.AppID)
		}
		if err != nil || !slices.Equal(apps, want) {
			t.Errorf("covers to fetch %v, %v, want %v", apps, err, want)
		}
	}
	toFetch(1, 2)
	g, err := w.s.Wish(w.ctx, w.u, 0, 1)
	w.ok(err)
	url := g.CoverURL
	if _, err := w.s.SetSteamWishCover(w.ctx, w.u, wishAccount, 1, url+"?old", "a.jpg"); err != ErrStale {
		t.Errorf("a cover from an old URL: %v", err)
	}
	toFetch(1, 2)
	// The last can't be had: it isn't asked for again, nor kept.
	for _, x := range []struct{ file, old string }{{"a.jpg", ""}, {"a.jpg", ""}, {"b.jpg", "a.jpg"}, {"", "b.jpg"}} {
		if old, err := w.s.SetSteamWishCover(w.ctx, w.u, wishAccount, 1, url, x.file); err != nil || old != x.old {
			t.Errorf("%q replaced %q, %v", x.file, old, err)
		}
		if g, err := w.s.Wish(w.ctx, w.u, 0, 1); err != nil || g.Cover != x.file {
			t.Errorf("cover %q, %v, want %q", g.Cover, err, x.file)
		}
		toFetch(2)
	}
	if _, err := w.s.SetSteamWishCover(w.ctx, w.u, wishAccount, 9, "", "a.jpg"); err != ErrNotFound {
		t.Errorf("a cover for a game not on it: %v", err)
	}
}

func TestSteamWishesToAsk(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	whole := func(release fuzzy.Date) WishDetails {
		return WishDetails{Name: "x", IGDBID: 7, Release: release, CoverURL: "x"}
	}
	w.wish(wishDay, map[int64]WishDetails{
		1: whole("2020"), 2: whole("2026-12-20"), 3: {Name: "No match", Release: "2020"},
		4: {Name: "TBA", IGDBID: 8, CoverURL: "x", Unreleased: true}, 5: whole("2026-12-04"), 6: {Name: "Coverless", IGDBID: 9, Release: "2020"},
		7: {Name: "Undated", IGDBID: 9, CoverURL: "x"},
	})
	for _, c := range []struct {
		after time.Duration
		want  []int64
	}{
		{24*time.Hour - time.Second, nil},
		{24 * time.Hour, []int64{2, 4}}, // 5 has been out a week
		{30*24*time.Hour - time.Second, []int64{4}},
		{30 * 24 * time.Hour, []int64{3, 4, 6, 7}},
	} {
		got, err := w.s.SteamWishesToAsk(w.ctx, w.u, wishAccount, wishDay.Add(c.after))
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("after %s: %v, %v, want %v", c.after, got, err, c.want)
		}
	}
	// Out six days, it's still asked about: it may have been put off.
	if got, err := w.s.SteamWishesToAsk(w.ctx, w.u, wishAccount, wishDay.AddDate(0, 0, 16)); err != nil || !slices.Contains(got, 2) {
		t.Errorf("six days out: %v, %v", got, err)
	}
	if got, err := w.s.SteamWishesToAsk(w.ctx, w.u, wishAccount, wishDay.AddDate(0, 0, 17)); err != nil || slices.Contains(got, 2) {
		t.Errorf("a week out: %v, %v", got, err)
	}
	w.ok(w.s.SaveSteamWishlist(w.ctx, w.u, wishAccount, []SteamWish{{AppID: 9}}, wishDay))
	if got, err := w.s.SteamWishesToAsk(w.ctx, w.u, wishAccount, wishDay); err != nil || !slices.Equal(got, []int64{9}) {
		t.Errorf("a new one: %v, %v", got, err)
	}
}

// Only covers now at another URL are dropped, from the list asked about.
func TestDropSteamCovers(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.ok(w.s.SaveSteamGames(w.ctx, w.u, []SteamOwned{{AppID: 1, Name: "Kelp"}, {AppID: 2, Name: "Moth"}, {AppID: 3, Name: "Fern"}, {AppID: 4, Name: "Reed"}}, wishDay),
		w.s.SetSteamMatches(w.ctx, w.u, []int64{1, 2, 3, 4}, map[int64]SteamMatch{1: {CoverURL: "a"}, 2: {CoverURL: "a"}, 3: {CoverURL: "a"}, 4: {CoverURL: "a"}}, wishDay))
	w.wish(wishDay, map[int64]WishDetails{1: {Name: "Kelp", CoverURL: "a"}, 2: {Name: "Moth", CoverURL: "a"}, 3: {Name: "Fern", CoverURL: "a"}, 4: {Name: "Reed", CoverURL: "a"}})
	for app := int64(1); app <= 3; app++ { // 4's isn't downloaded yet
		_, err := w.s.SetSteamCover(w.ctx, w.u, app, "a", fmt.Sprintf("owned%d.jpg", app))
		_, errW := w.s.SetSteamWishCover(w.ctx, w.u, wishAccount, app, "a", fmt.Sprintf("wished%d.jpg", app))
		w.ok(err, errW)
	}
	covers := func() string {
		w.Helper()
		var out []string
		for app := int64(1); app <= 4; app++ {
			g, err := w.s.SteamGame(w.ctx, w.u, app)
			x, errW := w.s.Wish(w.ctx, w.u, 0, app)
			w.ok(err, errW)
			out = append(out, g.Cover, x.Cover)
		}
		return strings.Join(out, " ")
	}
	urls := map[int64]string{1: "a", 2: "b", 3: "", 4: "b", 5: "b"}
	for _, x := range []struct{ list, file, left string }{
		{"76561190000000002", "", "owned1.jpg wished1.jpg owned2.jpg wished2.jpg owned3.jpg wished3.jpg  "},
		{"", "owned2.jpg", "owned1.jpg wished1.jpg  wished2.jpg owned3.jpg wished3.jpg  "},
		{wishAccount, "wished2.jpg", "owned1.jpg wished1.jpg   owned3.jpg wished3.jpg  "},
	} {
		files, err := w.s.DropSteamCovers(w.ctx, w.u, x.list, urls)
		w.ok(err)
		if got := strings.Join(files, " "); got != x.file {
			t.Errorf("list %q: dropped %q, want %q", x.list, got, x.file)
		}
		if got := covers(); got != x.left {
			t.Errorf("list %q: left %q, want %q", x.list, got, x.left)
		}
	}
	if files, err := w.s.DropSteamCovers(w.ctx, w.u+1, "", map[int64]string{1: "b"}); err != nil || len(files) != 0 {
		t.Errorf("another user's: %v, %v", files, err)
	}

	// One that fails drops none, whichever came first.
	if _, err := w.s.DB.ExecContext(w.ctx, `CREATE TRIGGER fail BEFORE UPDATE OF cover_path ON steam_games WHEN old.app_id = 3 BEGIN SELECT raise(ABORT, 'full'); END`); err != nil {
		t.Fatal(err)
	}
	left := covers()
	for range 20 {
		if files, err := w.s.DropSteamCovers(w.ctx, w.u, "", map[int64]string{1: "b", 3: "b"}); err == nil || files != nil {
			t.Fatalf("a failed drop: %v, %v", files, err)
		}
	}
	if got := covers(); got != left {
		t.Errorf("a failed drop left %q, want %q", got, left)
	}
}

// A cover's URL stays until there's another; with none known, an app
// Steam couldn't be asked about is asked about again.
func TestSteamMatchCovers(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.ok(w.s.SaveSteamGames(w.ctx, w.u, []SteamOwned{{AppID: 1, Name: "Kelp"}}, wishDay))
	for _, x := range []struct {
		m     SteamMatch
		url   string
		asked bool
	}{
		{SteamMatch{Game: 7, CoverUnknown: true}, "", false},
		{SteamMatch{Game: 7}, "", true},
		{SteamMatch{Game: 7, CoverURL: "a"}, "a", true},
		{SteamMatch{Game: 7, CoverUnknown: true}, "a", true},
		{SteamMatch{Game: 7}, "a", true},
		{SteamMatch{Game: 7, CoverURL: "b"}, "b", true},
	} {
		w.ok(w.s.SetSteamMatches(w.ctx, w.u, []int64{1}, map[int64]SteamMatch{1: x.m}, wishDay))
		g, err := w.s.SteamGame(w.ctx, w.u, 1)
		w.ok(err)
		again, err := w.s.SteamToMatch(w.ctx, w.u, wishDay)
		w.ok(err)
		if g.CoverURL != x.url || (len(again) == 0) != x.asked {
			t.Errorf("%+v: URL %q, to ask again %v", x.m, g.CoverURL, again)
		}
	}
	if _, err := w.s.SetSteamCover(w.ctx, w.u, 1, "a", "a.jpg"); err != ErrStale {
		t.Errorf("a cover from an old URL: %v", err)
	}
	if g, err := w.s.SteamGame(w.ctx, w.u, 1); err != nil || g.Cover != "" || g.CoverURL != "b" {
		t.Errorf("after an old URL's: %+v, %v", g, err)
	}
}

// SetSteamCover names the file to delete: the one replaced, never the one
// just saved.
func TestSteamCoverReplaced(t *testing.T) {
	t.Parallel()
	w := newWisher(t)
	w.ok(w.s.SaveSteamGames(w.ctx, w.u, []SteamOwned{{AppID: 1, Name: "Kelp"}}, wishDay))
	w.ok(w.s.SetSteamMatches(w.ctx, w.u, []int64{1}, map[int64]SteamMatch{1: {Game: 7, CoverURL: "a"}}, wishDay))
	for _, x := range []struct{ file, replaced string }{{"one.jpg", ""}, {"two.jpg", "one.jpg"}, {"two.jpg", ""}, {"", "two.jpg"}} {
		if old, err := w.s.SetSteamCover(w.ctx, w.u, 1, "a", x.file); err != nil || old != x.replaced {
			t.Errorf("%q replaced %q, %v, want %q", x.file, old, err, x.replaced)
		}
	}
}
