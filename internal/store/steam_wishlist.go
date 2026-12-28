package store

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// SteamWish is a game on a Steam wishlist, as the sync reports it.
type SteamWish struct {
	AppID int64
	Added time.Time // zero: Steam didn't say
}

// SetSteamWishlist turns reading the user's Steam wishlist on or off.
// Off, what was read stays, for when it's on again.
func (s *Store) SetSteamWishlist(ctx context.Context, userID int64, on bool) error {
	return mustAffect(s.q(ctx).ExecContext(ctx,
		`UPDATE users SET steam_wishlist = ?, updated_at = `+nowSQL+` WHERE id = ?`, sql.NullInt64{Int64: 1, Valid: on}, userID))
}

// SteamWishlistOn says whether the user wants their Steam wishlist read.
func (s *Store) SteamWishlistOn(ctx context.Context, userID int64) (bool, error) {
	var on bool
	err := s.q(ctx).QueryRowContext(ctx, `SELECT steam_wishlist IS NOT NULL FROM users WHERE id = ?`, userID).Scan(&on)
	return on, notFound(err)
}

// SteamWished counts the games on the wishlist of the user's Steam account,
// whatever becomes of them.
func (s *Store) SteamWished(ctx context.Context, userID int64) (n int, err error) {
	err = s.q(ctx).QueryRowContext(ctx, `SELECT count(*) FROM steam_wishlist w JOIN users u ON u.id = w.user_id AND u.steam_id = w.steam_id
		WHERE w.user_id = ? AND w.synced_at = (SELECT max(synced_at) FROM steam_wishlist l WHERE l.user_id = w.user_id AND l.steam_id = w.steam_id)`, userID).Scan(&n)
	return n, err
}

// SaveSteamWishlist records the wishlist of the account steamID. Games no
// longer on it keep their row, and so whether they were skipped. An empty
// one changes nothing: a hidden wishlist looks the same.
func (s *Store) SaveSteamWishlist(ctx context.Context, userID int64, steamID string, wishes []SteamWish, at time.Time) error {
	return s.steamTx(ctx, userID, steamID, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO steam_wishlist (user_id, steam_id, app_id, wished_at, seen_at, synced_at)
			VALUES (?1, ?2, ?3, ?4, ?5, ?5)
			ON CONFLICT (user_id, steam_id, app_id) DO UPDATE SET wished_at = coalesce(excluded.wished_at, wished_at), synced_at = excluded.synced_at`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, w := range wishes {
			if _, err := stmt.ExecContext(ctx, userID, steamID, w.AppID, ts(w.Added), ts(at)); err != nil {
				return err
			}
		}
		return nil
	})
}

const (
	// wishAgain is how often a wishlist game's details are asked for until
	// it's been out for wishSettles: dates move, some at the last moment.
	wishAgain   = 24 * time.Hour
	wishSettles = 7 * 24 * time.Hour
	// wishUnknown is how often for one still missing something.
	wishUnknown = 30 * 24 * time.Hour
)

// SteamWishesToAsk returns the account's wishlist games whose name,
// release date and cover should be asked for as of now.
func (s *Store) SteamWishesToAsk(ctx context.Context, userID int64, steamID string, now time.Time) ([]int64, error) {
	type row struct {
		WishlistGame
		asked, coverURL string
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.AppID, &x.Release, &x.Quarter, &x.unreleased, &x.IGDBID, &x.coverURL, &x.asked)
	}, `SELECT app_id, coalesce(release, ''), coalesce(quarter, 0), unreleased, coalesce(igdb_id, 0), cover_url, coalesce(asked_at, '')
		FROM steam_wishlist WHERE user_id = ? AND steam_id = ? ORDER BY app_id`, userID, steamID)
	if err != nil {
		return nil, err
	}
	settled := fuzzy.DayOf(now.Add(-wishSettles).UTC())
	before := func(age time.Duration) string { return now.Add(-age).UTC().Format(tsLayout) }
	var apps []int64
	for _, x := range rows {
		missing := x.Release == "" || x.IGDBID == 0 || x.coverURL == ""
		if !x.out(settled) && x.asked <= before(wishAgain) || missing && x.asked <= before(wishUnknown) {
			apps = append(apps, x.AppID)
		}
	}
	return apps, nil
}

// WishDetails is what's known of a wishlist game. CoverURL is
// IGDB's, or Steam's when it has none.
type WishDetails struct {
	Name       string
	IGDBID     int64
	Release    fuzzy.Date
	Quarter    int
	Unreleased bool // not out yet, and there's no date
	Out        bool // out, and there's no date
	CoverURL   string
}

// SetSteamWishDetails records the answers for apps: what's missing from
// found, or from an answer, stays as it was known. With no time, they
// are still to be asked about.
func (s *Store) SetSteamWishDetails(ctx context.Context, userID int64, steamID string, apps []int64, found map[int64]WishDetails, at time.Time) error {
	return s.steamTx(ctx, userID, steamID, func(tx *sql.Tx) error {
		for _, app := range apps {
			d := found[app]
			dated := d.Release != "" || d.Unreleased
			if d.Out {
				// Expected later, or some day: it came out since it was last asked about.
				var g WishlistGame
				if err := tx.QueryRowContext(ctx, `SELECT coalesce(release, ''), coalesce(quarter, 0), unreleased FROM steam_wishlist
					WHERE user_id = ? AND steam_id = ? AND app_id = ?`, userID, steamID, app).Scan(&g.Release, &g.Quarter, &g.unreleased); err != nil {
					return notFound(err)
				}
				if day := fuzzy.DayOf(at.UTC()); !g.out(day) {
					d.Release, dated = day, true
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE steam_wishlist SET asked_at = coalesce(?4, asked_at),
				name = coalesce(?5, name), igdb_id = coalesce(?6, igdb_id), cover_url = coalesce(?7, cover_url),
				release = CASE WHEN ?8 THEN ?9 ELSE release END, quarter = CASE WHEN ?8 THEN ?10 ELSE quarter END,
				unreleased = CASE WHEN ?8 OR ?12 THEN ?11 ELSE unreleased END
				WHERE user_id = ?1 AND steam_id = ?2 AND app_id = ?3`, userID, steamID, app, ts(at),
				nullString(d.Name), nullID(d.IGDBID), nullString(d.CoverURL), dated, d.Release.Null(), nullID(int64(d.Quarter)), d.Unreleased, d.Out); err != nil {
				return err
			}
		}
		return nil
	})
}

// SteamWishCoversToFetch returns the account's wishlist games whose
// cover isn't downloaded yet.
func (s *Store) SteamWishCoversToFetch(ctx context.Context, userID int64, steamID string) ([]SteamCover, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (SteamCover, error) {
		var c SteamCover
		return c, r.Scan(&c.AppID, &c.URL)
	}, `SELECT app_id, cover_url FROM steam_wishlist WHERE user_id = ? AND steam_id = ? AND cover_url <> '' AND cover_path IS NULL ORDER BY app_id`, userID, steamID)
}

// SetSteamWishCover is SetSteamCover for a wishlist game.
func (s *Store) SetSteamWishCover(ctx context.Context, userID int64, steamID string, appID int64, url, file string) (string, error) {
	var old, now string
	err := s.steamTx(ctx, userID, steamID, func(tx *sql.Tx) error {
		const row = ` WHERE user_id = ? AND steam_id = ? AND app_id = ?`
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(cover_path, ''), coalesce(cover_url, '') FROM steam_wishlist`+row, userID, steamID, appID).Scan(&old, &now); err != nil {
			return notFound(err)
		}
		if now != url {
			return ErrStale
		}
		if file == "" {
			_, err := tx.ExecContext(ctx, `UPDATE steam_wishlist SET cover_url = '', cover_path = NULL`+row, userID, steamID, appID)
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE steam_wishlist SET cover_path = ?`+row, file, userID, steamID, appID)
		return err
	})
	if old == file {
		old = ""
	}
	return old, err
}

const wishlistCols = `w.app_id, w.name, coalesce(w.wished_at, ''), coalesce(w.release, ''), coalesce(w.quarter, 0), coalesce(w.igdb_id, 0), coalesce(w.cover_path, ''), coalesce(w.cover_url, ''),
	w.seen_at, w.unreleased, w.skipped_at IS NOT NULL, u.steam_wishlist IS NOT NULL,
	w.synced_at = l.synced_at
	FROM steam_wishlist w JOIN users u ON u.id = w.user_id AND u.steam_id = w.steam_id
	JOIN (SELECT user_id, steam_id, max(synced_at) AS synced_at FROM steam_wishlist GROUP BY user_id, steam_id) l
		ON l.user_id = w.user_id AND l.steam_id = w.steam_id`

func scanWishlistGame(r scanner) (WishlistGame, error) {
	g := WishlistGame{Service: ServiceSteam}
	var added, seen string
	err := r.Scan(&g.AppID, &g.Name, &added, &g.Release, &g.Quarter, &g.IGDBID, &g.Cover, &g.CoverURL, &seen, &g.unreleased, &g.skipped, &g.on, &g.listed)
	g.Added, g.seen, g.GameID = parseTS(added), parseTS(seen), strconv.FormatInt(g.AppID, 10)
	return g, err
}

// steamWishes are the rows of the user's Steam account, for wishes.
func (s *Store) steamWishes(ctx context.Context, userID int64) ([]WishlistGame, error) {
	return queryList(ctx, s.q(ctx), scanWishlistGame, `SELECT `+wishlistCols+` WHERE w.user_id = ? AND w.name <> '' ORDER BY w.app_id`, userID)
}
