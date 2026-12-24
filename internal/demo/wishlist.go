package demo

import (
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

// wishlist reads the user's Steam wishlist twice: three weeks ago, and
// now, with two games out since.
func (sd *seeder) wishlist() {
	ctx, s, u := sd.ctx, sd.s, sd.u
	sd.do("turning the wishlist on", func() error { return s.SetSteamWishlist(ctx, u, true) })
	// Waiting on the backlog, and out yesterday.
	sd.catalog(igdbGame{ID: 9910022, Name: "Marrow Lane", Released: sd.date(0, 1), Steam: 3910022,
		Platforms: [][2]string{{"PC (Microsoft Windows)", "PC"}}, Summary: "A haunted street, one door at a time."}.work(), true)
	next := strconv.Itoa(sd.now.Year() + 1)
	games := []struct {
		app     int64
		days    int // on the wishlist
		skipped bool
		store.WishDetails
	}{
		{app: 3910021, days: 140, WishDetails: store.WishDetails{Name: "Tin Observatory", IGDBID: 9910021, Release: sd.day(3)}},
		{app: 3910022, days: 95, WishDetails: store.WishDetails{Name: "Marrow Lane", IGDBID: 9910022, Release: sd.day(1)}},
		{app: 3910023, days: 905, WishDetails: store.WishDetails{Name: "Saltpan Express", IGDBID: 9910023, Release: sd.day(1200)}},
		{app: 3910024, days: 22, WishDetails: store.WishDetails{Name: "Moth Hotel", IGDBID: 9910024, Release: fuzzy.Date(next), Quarter: 2}},
		{app: 3910025, days: 61, WishDetails: store.WishDetails{Name: "Cinder Ferry", IGDBID: 9910025, Release: sd.day(-40)}},
		{app: 3910026, days: 300, WishDetails: store.WishDetails{Name: "Kelp Radio", Unreleased: true}},
		{app: 3910027, days: 400, skipped: true, WishDetails: store.WishDetails{Name: "Ninepin Wizards", IGDBID: 9910027, Release: sd.day(700)}},
		{app: 3910028, days: 410, WishDetails: store.WishDetails{Name: "Hollow Tram", Release: sd.day(950)}},
		{app: 3910029, days: 640, WishDetails: store.WishDetails{Name: "The Quiet Cartographer", IGDBID: 9910029, Release: sd.day(1500)}},
		{app: 3910030, days: 1100, WishDetails: store.WishDetails{Name: "Bellows & Brine", IGDBID: 9910030, Release: sd.day(2000)}},
	}
	var wishes []store.SteamWish
	var apps []int64
	details := map[int64]store.WishDetails{}
	for _, g := range games {
		wishes = append(wishes, store.SteamWish{AppID: g.app, Added: sd.now.AddDate(0, 0, -g.days).Truncate(time.Minute)})
		apps = append(apps, g.app)
		if g.IGDBID != 0 {
			g.CoverURL = igdbCoverURL(g.IGDBID)
		}
		details[g.app] = g.WishDetails
	}
	for _, at := range []time.Time{sd.now.AddDate(0, 0, -21), sd.now} {
		sd.do("reading the wishlist", func() error { return s.SaveSteamWishlist(ctx, u, demoSteamID, wishes, at) })
	}
	sd.do("describing the wishlist", func() error { return s.SetSteamWishDetails(ctx, u, demoSteamID, apps, details, sd.now) })
	for _, g := range games {
		if g.skipped {
			sd.do("skipping a wishlist game", func() error { return s.SkipSteamWish(ctx, u, g.app, true) })
		}
	}
}
