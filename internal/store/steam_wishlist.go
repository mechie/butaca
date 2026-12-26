package store

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// SteamWish is a game on a Steam wishlist, as the sync reports it.
type SteamWish struct {
	AppID int64
	Added time.Time // zero: Steam didn't say
}

// WishlistGame is a game from the user's Steam wishlist.
type WishlistGame struct {
	AppID    int64
	Name     string
	Added    time.Time // to the wishlist; zero: Steam didn't say
	Release  fuzzy.Date
	Quarter  int // of Release's year, when no more is known; else 0
	IGDBID   int64
	Cover    string
	CoverURL string // where Cover is from
	EntryID  int64  // the library entry tracking it; 0: untracked

	seen       time.Time // when a sync first listed it
	listed     bool      // still on the wishlist
	unreleased bool      // Steam says it isn't out, and no date is known
	skipped    bool
}

// lastDay is when the game is out by, sorting after every day of the
// month, quarter or year it's announced for.
func (g WishlistGame) lastDay() fuzzy.Date {
	switch {
	case g.Quarter != 0:
		return fuzzy.Date(fmt.Sprintf("%s-%02d-99", g.Release, 3*g.Quarter))
	case g.Release.Precision() == fuzzy.Year:
		return g.Release + "-12-99"
	case g.Release.Precision() == fuzzy.Month:
		return g.Release + "-99"
	}
	return g.Release
}

// out says whether the game is out on a day: on its release day, or once
// the month, quarter or year it's announced for is over.
func (g WishlistGame) out(day fuzzy.Date) bool {
	switch {
	case g.Release == "":
		return !g.unreleased
	case g.Release.Precision() == fuzzy.Day:
		return g.Release <= day
	}
	return g.lastDay()[:7] < day[:7]
}

// Wishlist is what the user's Steam wishlist has for the inbox.
type Wishlist struct {
	Out     []WishlistGame // came out since a sync first listed them: new to the user, or waiting on their backlog
	Offered []WishlistGame // out already then, for the backlog
	Coming  []WishlistGame // not out yet
	Skipped []WishlistGame
	Listed  int // games on it, whatever becomes of them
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
	w.seen_at, w.unreleased, w.skipped_at IS NOT NULL,
	w.synced_at = l.synced_at
	FROM steam_wishlist w JOIN users u ON u.id = w.user_id AND u.steam_id = w.steam_id
	JOIN (SELECT user_id, steam_id, max(synced_at) AS synced_at FROM steam_wishlist GROUP BY user_id, steam_id) l
		ON l.user_id = w.user_id AND l.steam_id = w.steam_id`

func scanWishlistGame(r scanner) (WishlistGame, error) {
	var g WishlistGame
	var added, seen string
	err := r.Scan(&g.AppID, &g.Name, &added, &g.Release, &g.Quarter, &g.IGDBID, &g.Cover, &g.CoverURL, &seen, &g.unreleased, &g.skipped, &g.listed)
	if added != "" {
		g.Added, _ = time.Parse(tsLayout, added)
	}
	g.seen, _ = time.Parse(tsLayout, seen)
	return g, err
}

// SteamWish returns a game from the user's wishlist.
func (s *Store) SteamWish(ctx context.Context, userID, appID int64) (WishlistGame, error) {
	g, err := scanWishlistGame(s.q(ctx).QueryRowContext(ctx, `SELECT `+wishlistCols+` WHERE w.user_id = ? AND w.app_id = ? AND w.name <> ''`, userID, appID))
	if err != nil {
		return g, notFound(err)
	}
	links, err := loadSteamLinks(ctx, s.q(ctx), userID)
	g.EntryID = links.entry(g.AppID, g.IGDBID)
	return g, err
}

// SkipSteamWish hides a wishlist game from the inbox for good, or brings
// it back, with any other edition of it on the wishlist.
func (s *Store) SkipSteamWish(ctx context.Context, userID, appID int64, skip bool) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE steam_wishlist AS w SET skipped_at = CASE WHEN ?3 THEN coalesce(skipped_at, `+nowSQL+`) END
		WHERE user_id = ?1 AND steam_id = (SELECT steam_id FROM users WHERE id = ?1)
		AND EXISTS (SELECT 1 FROM steam_wishlist o WHERE o.user_id = w.user_id AND o.steam_id = w.steam_id AND o.app_id = ?2
			AND (o.app_id = w.app_id OR o.igdb_id = w.igdb_id))`, userID, appID, skip))
}

// SteamWishlist sorts the user's Steam wishlist for the inbox on a day
// in loc; it's empty while reading it is off. A game they own is left out, and
// so is one in their library, unless it's waiting on their backlog when
// it comes out: that's news even once it's bought or off the wishlist.
func (s *Store) SteamWishlist(ctx context.Context, userID int64, today fuzzy.Date, loc *time.Location) (Wishlist, error) {
	var l Wishlist
	games, err := queryList(ctx, s.q(ctx), scanWishlistGame, `SELECT `+wishlistCols+`
		WHERE w.user_id = ? AND u.steam_wishlist = 1 ORDER BY w.wished_at DESC NULLS LAST, w.name COLLATE NOCASE, w.app_id`, userID)
	if err != nil || len(games) == 0 {
		return l, err
	}
	owned, err := s.steamGames(ctx, userID)
	if err != nil {
		return l, err
	}
	links, err := loadSteamLinks(ctx, s.q(ctx), userID)
	if err != nil {
		return l, err
	}
	waiting, err := s.unplayedBacklog(ctx, userID)
	if err != nil {
		return l, err
	}
	type key struct{ app, igdb int64 }
	had := map[key]bool{}
	for _, g := range owned {
		had[key{app: g.AppID}] = true
		if g.IGDBID != 0 {
			had[key{igdb: g.IGDBID}] = true
		}
	}
	skipped := map[int64]bool{} // IGDB games, for editions wished for since
	for _, g := range games {
		if g.skipped && g.IGDBID != 0 {
			skipped[g.IGDBID] = true
		}
	}
	// Once per game, whichever of its editions are on the wishlist.
	shown := map[key]bool{}
	for _, g := range games {
		if g.listed {
			l.Listed++
		}
		k := key{igdb: g.IGDBID}
		if g.IGDBID == 0 {
			k = key{app: g.AppID}
		}
		if g.Name == "" || shown[k] {
			continue
		}
		out := g.out(today)
		news := out && g.Release != "" && g.lastDay() >= fuzzy.DayOf(g.seen.In(loc))
		g.EntryID = links.entry(g.AppID, g.IGDBID)
		if g.EntryID != 0 {
			e, ok := waiting[g.EntryID]
			if !ok || !news {
				continue
			}
			g.Name, g.Cover = e.title, cmp.Or(e.cover, g.Cover)
		} else if !g.listed || had[key{app: g.AppID}] || had[k] {
			continue
		}
		shown[k] = true
		switch {
		case g.skipped || skipped[g.IGDBID]:
			l.Skipped = append(l.Skipped, g)
		case news:
			l.Out = append(l.Out, g)
		case out:
			l.Offered = append(l.Offered, g)
		default:
			l.Coming = append(l.Coming, g)
		}
	}
	slices.SortStableFunc(l.Out, func(a, b WishlistGame) int { return b.lastDay().Compare(a.lastDay()) })
	slices.SortStableFunc(l.Coming, func(a, b WishlistGame) int { return a.lastDay().Compare(b.lastDay()) })
	return l, nil
}

type backlogGame struct{ title, cover string }

// unplayedBacklog is the games on the user's backlog with no
// playthrough, by entry.
func (s *Store) unplayedBacklog(ctx context.Context, userID int64) (map[int64]backlogGame, error) {
	out := map[int64]backlogGame{}
	_, err := queryList(ctx, s.q(ctx), func(r scanner) (int64, error) {
		var id int64
		var g backlogGame
		err := r.Scan(&id, &g.title, &g.cover)
		out[id] = g
		return id, err
	}, `SELECT e.id, `+shownTitle(ctx, "w")+`, coalesce(w.cover_path, '') FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.in_backlog = 1 AND e.deleted_at IS NULL AND w.type = 'game'
		AND NOT EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = e.id)`, userID)
	return out, err
}
