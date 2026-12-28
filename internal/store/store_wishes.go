package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Wishlists at stores other than Steam (whose own is in
// steam_wishlist.go): a mirror of what each lists.

// StoreWish is a game a store's wishlist has.
type StoreWish struct {
	ID       string // the store's own
	Name     string
	Added    time.Time // zero: the store doesn't say
	Coming   bool      // not out there yet
	Release  time.Time // there; zero: the store gives no day
	IGDBUIDs []string  // what IGDB may know it by at the store, best first
	CoverURL string    // the store's own cover; "": none
}

// SetStoreWishlist turns reading the wishlist of the user's account at a
// store on or off. Off, what was read stays, for when it's on again.
// ErrNotFound: no account is connected.
func (s *Store) SetStoreWishlist(ctx context.Context, userID int64, service string, on bool) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE store_accounts SET wishlist = ? WHERE user_id = ? AND service = ? AND connected`,
		sql.NullInt64{Int64: 1, Valid: on}, userID, service))
}

// SaveStoreWishes records an account's whole wishlist, read with secret:
// games no longer on it keep their row, and so whether they were skipped.
// ErrNotFound: secret isn't the account's any more, or the user turned its
// wishlist off, so nothing is saved.
func (s *Store) SaveStoreWishes(ctx context.Context, userID int64, service, secret string, wishes []StoreWish, at time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		// A game off the list is told by its older stamp, so each has its own.
		var last sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT wishlist_at FROM store_accounts WHERE user_id = ? AND service = ?`, userID, service).Scan(&last); err != nil {
			return notFound(err)
		}
		if next := parseTS(last.String).Add(time.Second); last.Valid && at.Before(next) {
			at = next
		}
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE store_accounts SET wishlist_at = ? WHERE user_id = ? AND service = ? AND secret = ? AND wishlist = 1`,
			ts(at), userID, service, secret)); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO store_wishes (user_id, service, game_id, name, wished_at, seen_at, synced_at, coming, release, igdb_uids, store_cover)
			VALUES (?1, ?2, ?3, coalesce(nullif(?4, ''), ?3), ?5, ?6, ?6, ?7, ?8, ?9, ?10)
			ON CONFLICT (user_id, service, game_id) DO UPDATE SET name = coalesce(nullif(?4, ''), name), wished_at = coalesce(excluded.wished_at, wished_at), synced_at = excluded.synced_at,
				coming = excluded.coming, release = excluded.release, out_at = CASE WHEN excluded.coming THEN NULL WHEN coming THEN ?11 ELSE out_at END,
				igdb_uids = iif(excluded.igdb_uids = '[]', igdb_uids, excluded.igdb_uids), store_cover = excluded.store_cover,
				asked_at = iif(igdb_id IS NULL AND (excluded.igdb_uids NOT IN ('[]', igdb_uids) OR ?4 NOT IN ('', name)), NULL, asked_at)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, w := range wishes {
			if w.ID == "" {
				continue
			}
			uids, err := json.Marshal(append([]string{}, w.IGDBUIDs...))
			if err != nil {
				return err
			}
			var release fuzzy.Date
			if !w.Release.IsZero() {
				release = fuzzy.DayOf(w.Release.UTC())
			}
			if _, err := stmt.ExecContext(ctx, userID, service, w.ID, storeName(w.Name), ts(w.Added), ts(at), w.Coming, release.Null(), string(uids),
				nullString(w.CoverURL), fuzzy.DayOf(at.UTC())); err != nil {
				return err
			}
		}
		return nil
	})
}

// storeWishesListed are the games on the wishlists the user wants read.
const storeWishesListed = `FROM store_wishes w JOIN store_accounts a ON a.user_id = w.user_id AND a.service = w.service AND a.wishlist = 1 AND w.synced_at = a.wishlist_at
	WHERE true`

// wishesToAsk are the listed games IGDB should be asked about: those it
// wasn't, those it had no game or cover for before a time, and those not
// out yet, whose dates move, last asked about before another.
const wishesToAsk = storeWishesListed + ` AND (w.asked_at IS NULL OR (w.igdb_id IS NULL OR w.igdb_cover IS NULL) AND w.asked_at < ? OR w.coming AND w.asked_at < ?)`

// StoreWishesToAsk returns up to limit of the user's wishlist games to ask
// IGDB about, those never asked about first; one it didn't know is asked
// about again once recheck is past that, and one to come once daily is.
func (s *Store) StoreWishesToAsk(ctx context.Context, userID int64, recheck, daily time.Time, limit int) ([]StoreUnmatched, error) {
	return queryList(ctx, s.q(ctx), scanStoreUnmatched, `SELECT w.id, w.service, w.name, w.igdb_uids, coalesce(w.igdb_id, 0) `+wishesToAsk+` AND w.user_id = ?
		ORDER BY w.asked_at NULLS FIRST, w.id LIMIT ?`, ts(recheck), ts(daily), userID, limit)
}

// SetStoreWishMatches is SetStoreMatches for wishlist games. A date IGDB
// once gave stays until it gives another.
func (s *Store) SetStoreWishMatches(ctx context.Context, userID int64, matches []StoreMatch, at time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, m := range matches {
			uids, err := json.Marshal(append([]string{}, m.Asked.IGDBUIDs...))
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE store_wishes SET asked_at = ?1, igdb_id = coalesce(igdb_id, ?2), igdb_cover = coalesce(?3, igdb_cover),
					igdb_release = coalesce(?4, igdb_release), igdb_quarter = iif(?4 IS NULL, igdb_quarter, ?5), cover_from = iif(cover_path IS NULL, NULL, cover_from)
				WHERE user_id = ?6 AND id = ?7 AND name = ?8 AND json(igdb_uids) = json(?9) AND coalesce(igdb_id, 0) = ?10`,
				ts(at), nullID(m.Game), nullString(m.CoverURL), m.Release.Null(), nullID(int64(m.Quarter)),
				userID, m.Asked.ID, m.Asked.Name, string(uids), m.Asked.IGDBID); err != nil {
				return err
			}
		}
		return nil
	})
}

// storeWishes are the user's rows, for wishes.
func (s *Store) storeWishes(ctx context.Context, userID int64) ([]WishlistGame, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (WishlistGame, error) {
		var g WishlistGame
		var added, seen, synced string
		var coming bool
		var release, outAt, igdb fuzzy.Date
		var quarter int
		err := r.Scan(&g.ID, &g.Service, &g.GameID, &g.Name, &added, &seen, &synced, &coming, &release, &outAt, &g.IGDBID, &igdb, &quarter,
			&g.Cover, &g.CoverURL, &g.skipped, &g.on, &g.listed)
		g.Added, g.seen = parseTS(added), parseTS(seen)
		if coming {
			g.coming = &comingWish{day: fuzzy.DayOf(parseTS(synced)), store: release, igdb: igdb, quarter: quarter}
			g.expect()
		} else {
			// The store's day for one that came out late may be another's: where it was out before.
			g.Release, g.released = release, true
			if outAt == "" && release > fuzzy.DayOf(g.seen) {
				g.Release = "" // another platform's
			}
			if outAt != "" && (release < fuzzy.DayOf(g.seen) || release > outAt) {
				g.Release = outAt
			}
		}
		return g, err
	}, `SELECT w.id, w.service, w.game_id, w.name, coalesce(w.wished_at, ''), w.seen_at, w.synced_at, w.coming, coalesce(w.release, ''), coalesce(w.out_at, ''),
			coalesce(w.igdb_id, 0), coalesce(w.igdb_release, ''), coalesce(w.igdb_quarter, 0), coalesce(w.cover_path, ''), coalesce(`+storeCoverURL+`, ''),
			w.skipped_at IS NOT NULL, a.wishlist IS NOT NULL, coalesce(w.synced_at = a.wishlist_at, 0)
		FROM store_wishes w JOIN store_accounts a ON a.user_id = w.user_id AND a.service = w.service WHERE w.user_id = ? ORDER BY w.id`, userID)
}

// comingWish is what's known of a game that wasn't out on a day.
type comingWish struct {
	day, store, igdb fuzzy.Date
	quarter          int // of igdb's year
}

// expect sets when a coming game is to come: IGDB's date, which says how
// much is known, or the store's, unless they were over by then.
func (g *WishlistGame) expect() {
	c := g.coming
	g.Release, g.Quarter, g.unreleased = c.igdb, c.quarter, false
	if g.Release != "" && g.lastDay() > c.day {
		return
	}
	g.Release, g.Quarter = c.store, 0
	if c.store < c.day {
		g.Release, g.unreleased = "", true
	}
}

type storeGameID struct{ service, id string }

// storeLinks maps the stores' IDs in the user's live game entries to them.
func (s *Store) storeLinks(ctx context.Context, userID int64) (map[storeGameID]int64, error) {
	out := map[storeGameID]int64{}
	_, err := queryList(ctx, s.q(ctx), func(r scanner) (int64, error) {
		var k storeGameID
		var entry int64
		err := r.Scan(&k.service, &k.id, &entry)
		if _, ok := out[k]; !ok {
			out[k] = entry
		}
		return entry, err
	}, `SELECT i.service, i.game_id, e.id FROM library_entries e JOIN works w ON w.id = e.work_id JOIN work_store_ids i ON i.work_id = w.id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.deleted_at IS NULL ORDER BY e.id`, userID)
	return out, err
}
