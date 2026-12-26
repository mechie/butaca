package steamsync

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/store"
)

// wishlist reads the user's Steam wishlist, if they want it read, and
// asks what the games on it are and when they come out: IGDB first, and
// Steam's store for those it lacks, or has no date or cover for.
func (s *Syncer) wishlist(ctx context.Context, userID int64, steamID string, now time.Time) error {
	on, err := s.Store.SteamWishlistOn(ctx, userID)
	if err != nil || !on {
		return err
	}
	got, err := s.Steam.Wishlist(ctx, steamID)
	if err != nil {
		return err
	}
	wishes := make([]store.SteamWish, len(got))
	for i, w := range got {
		wishes[i] = store.SteamWish{AppID: w.AppID, Added: w.Added}
	}
	if err := s.Store.SaveSteamWishlist(ctx, userID, steamID, wishes, now); err != nil {
		return err
	}
	apps, err := s.Store.SteamWishesToAsk(ctx, userID, steamID, now)
	if err != nil {
		return err
	}
	if len(apps) > 0 {
		found, left, askErr := s.wishDetails(ctx, apps)
		urls := make(map[int64]string, len(found))
		for app, d := range found {
			urls[app] = d.CoverURL
		}
		apps = slices.DeleteFunc(apps, func(app int64) bool { return slices.Contains(left, app) })
		err := s.replaceCovers(ctx, userID, steamID, urls, func(ctx context.Context) error {
			if err := s.Store.SetSteamWishDetails(ctx, userID, steamID, apps, found, now); err != nil {
				return err
			}
			// What IGDB did say of the ones still to ask about.
			return s.Store.SetSteamWishDetails(ctx, userID, steamID, left, found, time.Time{})
		})
		if err := errors.Join(askErr, err); err != nil {
			return errors.Join(err, s.queueWishCovers(ctx, userID, steamID))
		}
	}
	return s.queueWishCovers(ctx, userID, steamID)
}

// wishDetails says what's known of the apps. With an error, left are the
// ones still to ask about.
func (s *Syncer) wishDetails(ctx context.Context, apps []int64) (found map[int64]store.WishDetails, left []int64, err error) {
	found = make(map[int64]store.WishDetails, len(apps))
	if s.IGDB != nil {
		games, err := s.IGDB.SteamGames(provider.Fresh(ctx), apps)
		for app, g := range games {
			found[app] = store.WishDetails{Name: g.Name, IGDBID: g.ID, Release: g.Release, Quarter: g.Quarter, CoverURL: g.CoverURL}
		}
		if err != nil {
			return found, slices.Clone(apps), err
		}
	}
	var rest []int64
	for _, app := range apps {
		if d := found[app]; d.Name == "" || d.Release == "" || d.CoverURL == "" {
			rest = append(rest, app)
		}
	}
	items, left, err := s.storeItems(ctx, rest)
	for _, it := range items {
		d := found[it.AppID]
		d.Name, d.CoverURL = cmp.Or(d.Name, it.Name), cmp.Or(d.CoverURL, it.Cover)
		if d.Release == "" {
			d.Release, d.Quarter, d.Unreleased = it.Release, it.Quarter, it.Coming && it.Release == ""
			d.Out = !it.Coming && it.Release == ""
		}
		found[it.AppID] = d
	}
	return found, left, err
}

// storeItems asks Steam's store about any number of games. With an error,
// it returns what it had by then, and the apps still to ask about.
func (s *Syncer) storeItems(ctx context.Context, apps []int64) (all []steam.StoreItem, left []int64, err error) {
	for len(apps) > 0 {
		n := min(len(apps), steam.MaxStoreApps)
		items, err := s.Steam.StoreItems(ctx, apps[:n])
		if err != nil {
			return all, apps, err
		}
		all, apps = append(all, items...), apps[n:]
	}
	return all, nil, nil
}

func (s *Syncer) queueWishCovers(ctx context.Context, userID int64, steamID string) error {
	if s.Covers == nil {
		return nil
	}
	todo, err := s.coversToFetch(ctx, userID, steamID)
	if err != nil {
		return err
	}
	for _, c := range todo {
		k := key(userID) + ":wish:" + strconv.FormatInt(c.AppID, 10)
		if err := s.Queue.Enqueue(ctx, KindCover, k, coverJob{UserID: userID, AppID: c.AppID, Wishlist: steamID}, s.now()); err != nil {
			return err
		}
	}
	return nil
}

// coversToFetch returns the covers not downloaded yet, of the account's
// wishlist or, with "", of the user's games.
func (s *Syncer) coversToFetch(ctx context.Context, userID int64, wishlist string) ([]store.SteamCover, error) {
	if wishlist != "" {
		return s.Store.SteamWishCoversToFetch(ctx, userID, wishlist)
	}
	return s.Store.SteamCoversToFetch(ctx, userID)
}

// setCover records a cover job's file, from url, on the game it's for.
func (s *Syncer) setCover(ctx context.Context, j coverJob, url, file string) (string, error) {
	if j.Wishlist != "" {
		return s.Store.SetSteamWishCover(ctx, j.UserID, j.Wishlist, j.AppID, url, file)
	}
	return s.Store.SetSteamCover(ctx, j.UserID, j.AppID, url, file)
}
