package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Games owned on stores other than Steam (whose own are in steam.go): a
// mirror of what each store lists. What tracks one is worked out
// (v_store_games), as for Steam's.

// StoreOwned is a game a store's list has.
type StoreOwned struct {
	ID         string // the store's own
	Name       string
	Minutes    int64     // lifetime playtime; 0: none, or the store doesn't say
	LastPlayed time.Time // zero: never, or the store doesn't say
	IGDBUIDs   []string  // what IGDB may know it by at the store, best first
	IGDBID     int64     // its IGDB game, if the connector knows it; 0: looked up
	CoverURL   string    // the store's own cover; "": none
	Bundled    bool      // owned only as part of a bundle
}

// StoreGame is a game the user owns on a store.
type StoreGame struct {
	ID         int64 // the row's; 0: a Steam app
	Service    string
	GameID     string // the store's own
	Name       string
	Minutes    int64
	LastPlayed time.Time
	IGDBID     int64  // 0: no IGDB game (yet)
	Cover      string // the downloaded cover; "": none (yet)
	CoverURL   string // where it's from
	Matched    bool   // IGDB has been asked
	Bundled    bool   // owned only as part of a bundle
	Ignored    bool   // this copy was; see UntrackedGame
	EntryID    int64  // the library entry tracking it; 0: untracked
	gone       bool   // no longer listed
}

// maxStoreName is how much of a game's name at a store is kept.
const maxStoreName = 300

// SaveStoreGames records an account's whole list, read with secret: its
// games are now those, none included. Those no longer there stop being
// owned, and are remembered in case they come back. ErrNotFound: secret
// isn't the account's any more, so nothing is saved.
func (s *Store) SaveStoreGames(ctx context.Context, userID int64, service, secret string, games []StoreOwned, at time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE store_accounts SET synced_at = ?, signed_out_at = NULL WHERE user_id = ? AND service = ? AND secret = ?`,
			ts(at), userID, service, secret)); err != nil {
			return err
		}
		ids := make([]string, len(games))
		for i, g := range games {
			ids[i] = g.ID
		}
		list, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE store_games SET gone_at = ? WHERE user_id = ? AND service = ? AND gone_at IS NULL
			AND game_id NOT IN (SELECT value FROM json_each(?))`, ts(at), userID, service, string(list)); err != nil {
			return err
		}
		return addStoreGames(ctx, tx, userID, service, games)
	})
}

// ImportStoreGames adds the games of a file the user brought to those
// there: one the file lacks may be on another page.
func (s *Store) ImportStoreGames(ctx context.Context, userID int64, service string, games []StoreOwned, at time.Time) error {
	if !slices.Contains(Services, service) || service == ServiceSteam {
		return invalid("store", "error.service")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO store_accounts (user_id, service, synced_at) VALUES (?, ?, ?)
			ON CONFLICT (user_id, service) DO UPDATE SET synced_at = excluded.synced_at`, userID, service, ts(at)); err != nil {
			return err
		}
		return addStoreGames(ctx, tx, userID, service, games)
	})
}

// addStoreGames adds the games, or brings those there up to date: playtime
// only grows, IDs for IGDB stay when a list comes without them, and what
// IGDB doesn't know is asked about again under another name or ID.
func addStoreGames(ctx context.Context, tx *sql.Tx, userID int64, service string, games []StoreOwned) error {
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO store_games (user_id, service, game_id, name, minutes, last_played, igdb_uids, store_cover, bundled, igdb_id)
		VALUES (?1, ?2, ?3, coalesce(nullif(?4, ''), ?3), ?5, ?6, ?7, ?8, ?9, ?10)
		ON CONFLICT (user_id, service, game_id) DO UPDATE SET name = coalesce(nullif(?4, ''), name), minutes = max(minutes, excluded.minutes),
			last_played = coalesce(max(last_played, excluded.last_played), last_played, excluded.last_played),
			igdb_uids = iif(excluded.igdb_uids = '[]', igdb_uids, excluded.igdb_uids), store_cover = excluded.store_cover, bundled = excluded.bundled, gone_at = NULL,
			igdb_id = iif(igdb_picked, igdb_id, coalesce(?10, igdb_id)), igdb_cover = iif(NOT igdb_picked AND ?10 <> coalesce(igdb_id, 0), NULL, igdb_cover),
			matched_at = iif(NOT igdb_picked AND ?10 <> coalesce(igdb_id, 0) OR igdb_id IS NULL AND (excluded.igdb_uids NOT IN ('[]', igdb_uids) OR ?4 NOT IN ('', name)), NULL, matched_at)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, g := range oncePerGame(games) {
		uids, err := json.Marshal(append([]string{}, g.IGDBUIDs...))
		if err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx, userID, service, g.ID, storeName(g.Name), max(g.Minutes, 0), ts(g.LastPlayed), string(uids),
			nullString(g.CoverURL), g.Bundled, nullID(g.IGDBID)); err != nil {
			return err
		}
	}
	return nil
}

// oncePerGame lists each game once, leaving out any without an ID; one
// listed also on its own isn't bundled.
func oncePerGame(games []StoreOwned) []StoreOwned {
	at := map[string]int{}
	var out []StoreOwned
	for _, g := range games {
		if g.ID == "" {
			continue
		}
		i, ok := at[g.ID]
		if !ok {
			at[g.ID] = len(out)
			out = append(out, g)
			continue
		}
		o := &out[i]
		o.Bundled = o.Bundled && g.Bundled
		o.Minutes = max(o.Minutes, g.Minutes)
		if g.LastPlayed.After(o.LastPlayed) {
			o.LastPlayed = g.LastPlayed
		}
	}
	return out
}

// storeName is a game's name on one line, no longer than is kept.
func storeName(name string) string {
	name = strings.Join(strings.Fields(strings.ToValidUTF8(name, "")), " ")
	if r := []rune(name); len(r) > maxStoreName { //nomutant:conditionals-boundary cut at its own length, a name is itself
		name = strings.TrimSpace(string(r[:maxStoreName]))
	}
	return name
}

// storeToMatch are the games IGDB should be asked about: those it wasn't,
// and those it had no game or cover for before a time.
const storeToMatch = `gone_at IS NULL AND (matched_at IS NULL OR (igdb_id IS NULL OR igdb_cover IS NULL) AND matched_at < ?)`

// StoreUnmatched is a store's game IGDB should be asked about.
type StoreUnmatched struct {
	ID            int64 // the game's row
	Service, Name string
	IGDBUIDs      []string
	IGDBID        int64 // known already: only its cover is wanted; 0: not known
}

func scanStoreUnmatched(r scanner) (StoreUnmatched, error) {
	var g StoreUnmatched
	var uids string
	if err := r.Scan(&g.ID, &g.Service, &g.Name, &uids, &g.IGDBID); err != nil {
		return g, err
	}
	return g, json.Unmarshal([]byte(uids), &g.IGDBUIDs)
}

// StoreToMatch returns up to limit of the user's games to ask IGDB about,
// those never asked about first and bundled ones last; one it didn't know is asked about again
// once recheck is past that.
func (s *Store) StoreToMatch(ctx context.Context, userID int64, recheck time.Time, limit int) ([]StoreUnmatched, error) {
	return queryList(ctx, s.q(ctx), scanStoreUnmatched, `SELECT id, service, name, igdb_uids, coalesce(igdb_id, 0) FROM store_games WHERE `+storeToMatch+` AND user_id = ?
		ORDER BY bundled, matched_at NULLS FIRST, id LIMIT ?`, ts(recheck), userID, limit)
}

// StoreMatch is IGDB's answer for a store's game: the game it is (0:
// none) and its cover's URL ("": none).
type StoreMatch struct {
	Game     int64
	CoverURL string
	// Release is when it's out on PC, as precise as IGDB knows it, and
	// Quarter the quarter of its year when that's all there is: only kept
	// for a wish.
	Release fuzzy.Date
	Quarter int
	// Asked is the game as IGDB was asked about it: if a sync changed it
	// since, the answer is to another question and isn't kept.
	Asked StoreUnmatched
}

// SetStoreMatches records IGDB's answers. A game once found stays, and so
// does its cover with no other to replace it. A cover that couldn't be had
// is tried again.
func (s *Store) SetStoreMatches(ctx context.Context, userID int64, matches []StoreMatch, at time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `UPDATE store_games SET matched_at = ?1, igdb_id = coalesce(igdb_id, ?2),
				igdb_cover = iif(coalesce(igdb_id, ?2) IS ?2, coalesce(?3, igdb_cover), igdb_cover), cover_from = iif(cover_path IS NULL, NULL, cover_from)
			WHERE user_id = ?4 AND id = ?5 AND name = ?6 AND json(igdb_uids) = json(?7) AND coalesce(igdb_id, 0) = ?8`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, m := range matches {
			uids, err := json.Marshal(append([]string{}, m.Asked.IGDBUIDs...))
			if err != nil {
				return err
			}
			if _, err := stmt.ExecContext(ctx, ts(at), nullID(m.Game), nullString(m.CoverURL), userID, m.Asked.ID, m.Asked.Name, string(uids), m.Asked.IGDBID); err != nil {
				return err
			}
		}
		return nil
	})
}

// storeCoverURL is where a store game's cover is: IGDB's, else the
// store's own.
const storeCoverURL = `coalesce(igdb_cover, store_cover)`

// StoreCover is a store game's cover, to download.
type StoreCover struct {
	ID   int64 // the game's row
	Wish bool  // in store_wishes, not store_games
	URL  string
}

// StoreCoversToFetch returns the user's store games and wishes whose
// cover isn't downloaded yet, or is another now; not bundled ones, which
// no page shows.
func (s *Store) StoreCoversToFetch(ctx context.Context, userID int64) ([]StoreCover, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (StoreCover, error) {
		var c StoreCover
		return c, r.Scan(&c.ID, &c.Wish, &c.URL)
	}, `SELECT id, 0, `+storeCoverURL+` FROM store_games
		WHERE user_id = ? AND gone_at IS NULL AND NOT bundled AND `+storeCoverURL+` IS NOT cover_from AND `+storeCoverURL+` IS NOT NULL
		UNION ALL SELECT w.id, 1, `+storeCoverURL+` `+storeWishesListed+`
		AND w.user_id = ? AND `+storeCoverURL+` IS NOT cover_from AND `+storeCoverURL+` IS NOT NULL ORDER BY 2, 1`, userID, userID)
}

// SetStoreCover records a store game's cover file, downloaded from c.URL,
// or with "" that it couldn't be had. ErrStale: the cover is at another
// URL now. It returns the file it replaces, if any, for the caller to
// delete.
func (s *Store) SetStoreCover(ctx context.Context, userID int64, c StoreCover, file string) (string, error) {
	table := "store_games"
	if c.Wish {
		table = "store_wishes"
	}
	var old, now string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(cover_path, ''), coalesce(`+storeCoverURL+`, '') FROM `+table+` WHERE id = ? AND user_id = ?`,
			c.ID, userID).Scan(&old, &now); err != nil {
			return notFound(err)
		}
		if now != c.URL {
			return ErrStale
		}
		_, err := tx.ExecContext(ctx, `UPDATE `+table+` SET cover_path = ?, cover_from = ? WHERE id = ?`, nullString(file), c.URL, c.ID)
		return err
	})
	if err != nil || old == file {
		return "", err
	}
	return old, nil
}

// storeGames returns the user's games on stores other than Steam, with
// the entries tracking them; ignored ones no longer listed too (gone).
func (s *Store) storeGames(ctx context.Context, userID int64) ([]StoreGame, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (StoreGame, error) {
		var g StoreGame
		var last string
		err := r.Scan(&g.ID, &g.Service, &g.GameID, &g.Name, &g.Minutes, &last, &g.IGDBID, &g.Cover, &g.CoverURL, &g.Matched, &g.Bundled, &g.Ignored, &g.gone, &g.EntryID)
		g.LastPlayed = parseTS(last)
		return g, err
	}, `WITH tracked AS MATERIALIZED (SELECT entry_id, service, game_id FROM v_store_games WHERE user_id = ?1)
		SELECT g.id, g.service, g.game_id, g.name, g.minutes, coalesce(g.last_played, ''), coalesce(g.igdb_id, 0), coalesce(g.cover_path, ''), coalesce(`+storeCoverURL+`, ''),
			g.matched_at IS NOT NULL, g.bundled, g.ignored_at IS NOT NULL, g.gone_at IS NOT NULL, coalesce(t.entry_id, 0)
		FROM store_games g LEFT JOIN tracked t ON t.service = g.service AND t.game_id = g.game_id
		WHERE g.user_id = ?1 AND (g.gone_at IS NULL OR g.ignored_at IS NOT NULL) ORDER BY g.id`, userID)
}

// StorePlay is what a store says of an entry's play there.
type StorePlay struct {
	Service    string
	Hours      float64   // lifetime
	LastPlayed time.Time // zero: the store doesn't say
}

// StorePlays is what stores other than Steam know of an entry's play, to
// offer when logging it: nothing is recorded from it. Stores that know
// nothing are left out.
func (s *Store) StorePlays(ctx context.Context, userID, entryID int64) ([]StorePlay, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (StorePlay, error) {
		var p StorePlay
		var minutes int64
		var last string
		err := r.Scan(&p.Service, &minutes, &last)
		p.Hours, p.LastPlayed = exactHours(minutes), parseTS(last)
		return p, err
	}, `SELECT service, sum(minutes), coalesce(max(last_played), '') FROM v_store_games WHERE user_id = ? AND entry_id = ?
		GROUP BY service HAVING sum(minutes) > 0 OR max(last_played) IS NOT NULL ORDER BY sum(minutes) DESC, service`, userID, entryID)
}
