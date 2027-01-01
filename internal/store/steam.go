package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

// SteamOwned is a game a Steam account owns, as the sync reports it.
type SteamOwned struct {
	AppID      int64
	Name       string
	Minutes    int64
	LastPlayed time.Time // zero: never
}

// SteamGame is a row of the user's Steam library.
type SteamGame struct {
	AppID      int64
	Name       string
	Minutes    int64
	LastPlayed time.Time // zero: never
	IGDBID     int64     // 0: no IGDB game (yet)
	Cover      string    // the downloaded cover; "": none (yet)
	CoverURL   string    // where it's from
	Matched    bool      // IGDB has been asked
	Ignored    bool
	EntryID    int64 // the library entry tracking it; 0: untracked
	Progress   SteamProgress
}

// SteamPlatform is the platform of passes logged from Steam.
const SteamPlatform = "PC"

const (
	SteamPlayed   = "played"   // untracked, not ignored, played
	SteamUnplayed = "unplayed" // untracked, not ignored, never played
	SteamIgnored  = "ignored"  // untracked and ignored
)

func ts(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(tsLayout)
}

// SteamID returns the user's SteamID64, "" if unset.
func (s *Store) SteamID(ctx context.Context, userID int64) (string, error) {
	var id sql.NullString
	err := s.q(ctx).QueryRowContext(ctx, `SELECT steam_id FROM users WHERE id = ?`, userID).Scan(&id)
	return id.String, notFound(err)
}

// steamRead holds for the steam_games a sync has read from the account
// connected now: SetSteamID clears both for those of another.
const steamRead = `(counted IS NOT NULL OR last_played IS NOT NULL)`

// SetSteamID stores the user's SteamID64 (already validated); "" clears
// it, which stops the sync. The games already synced stay, no longer owned,
// for what was ignored.
func (s *Store) SetSteamID(ctx context.Context, userID int64, steamID string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		// Another account starts with nothing played or unlocked.
		const another = ` WHERE user_id = ?1 AND ?2 <> '' AND ?2 IS NOT (SELECT steam_id FROM users WHERE id = ?1)`
		for _, q := range []string{
			`DELETE FROM steam_unlocks` + another,
			`UPDATE steam_games SET minutes = 0, last_played = NULL, counted = NULL, counted_at = NULL, achievements = 0, unlocked = 0, unlocks_for = NULL, undated_at = NULL` + another,
		} {
			if _, err := tx.ExecContext(ctx, q, userID, steamID); err != nil {
				return err
			}
		}
		return mustAffect(tx.ExecContext(ctx,
			`UPDATE users SET steam_id = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(steamID), userID))
	})
}

// SteamUserIDs lists the users who have set a Steam ID, for the regular
// sync. It's the one Steam method that isn't about a single user.
func (s *Shared) SteamUserIDs(ctx context.Context) ([]int64, error) {
	return queryList(ctx, s.q(ctx), scanOne[int64], `SELECT id FROM users WHERE steam_id IS NOT NULL ORDER BY id`)
}

// SaveSteamGames records a sync: new games are added, known ones get
// Steam's current name and playtime. Playtime only grows, so a lower total
// or a last-played time gone missing is a bad answer, and what was known
// stays. What the total grew by since a sync last saw it goes in
// steam_playtime; the account's first sync is only where that starts, and
// the first since it was connected again where it goes on: what was played
// meanwhile isn't recorded (unrecorded_at).
// Games missing from the list keep their old synced_at, which hides them
// from the inbox.
func (s *Store) SaveSteamGames(ctx context.Context, userID int64, games []SteamOwned, at time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		seen, last, err := steamSeenGames(ctx, tx, userID)
		if err != nil {
			return err
		}
		recorded := "" // up to when, if the account was connected before
		if last.IsZero() {
			if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(p.seen_at), '') FROM steam_playtime p JOIN users u ON u.id = p.user_id AND u.steam_id = p.steam_id
				WHERE p.user_id = ?`, userID).Scan(&recorded); err != nil {
				return err
			}
		}
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO steam_games (user_id, app_id, name, minutes, counted, counted_at, last_played, synced_at, unrecorded_at)
			VALUES (?1, ?2, coalesce(nullif(?3, ''), 'Steam app ' || ?2), ?4, ?7, iif(?7 IS NULL, NULL, ?6), ?5, ?6, iif(?8, ?6, NULL))
			ON CONFLICT (user_id, app_id) DO UPDATE SET name = coalesce(nullif(?3, ''), name), minutes = max(minutes, excluded.minutes),
				counted = coalesce(max(counted, excluded.counted), counted, excluded.counted),
				counted_at = iif(excluded.counted >= coalesce(counted, 0), excluded.counted_at, counted_at),
				last_played = coalesce(excluded.last_played, CASE WHEN last_played >= '2003' THEN last_played END), synced_at = excluded.synced_at,
				unrecorded_at = coalesce(excluded.unrecorded_at, unrecorded_at)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		played, err := tx.PrepareContext(ctx, `INSERT INTO steam_playtime (user_id, steam_id, app_id, minutes, since, seen_at, played_at, state)
			SELECT id, steam_id, ?2, ?3, ?4, ?5, ?6, '`+playWaiting+`' FROM users WHERE id = ?1 AND steam_id IS NOT NULL
			ON CONFLICT (user_id, steam_id, app_id, seen_at) DO UPDATE SET minutes = minutes + excluded.minutes, played_at = excluded.played_at
				WHERE `+openStretch+` RETURNING id`)
		if err != nil {
			return err
		}
		defer played.Close()
		for _, g := range games {
			g.Minutes = max(g.Minutes, 0)
			minutes, since, err := newPlay(g, seen[g.AppID], last, at)
			if err != nil {
				return err
			}
			if minutes > 0 {
				// Play seen in the same second as some that has gone to a
				// playthrough is a stretch of its own, a second later.
				for seenAt := at; ; seenAt = seenAt.Add(time.Second) {
					var id int64
					err := played.QueryRowContext(ctx, userID, g.AppID, minutes, ts(since), ts(seenAt), ts(g.LastPlayed)).Scan(&id)
					if err == nil {
						break
					}
					var known bool
					if !errors.Is(err, sql.ErrNoRows) {
						return err
					}
					if err := tx.QueryRowContext(ctx, `SELECT steam_id IS NOT NULL FROM users WHERE id = ?`, userID).Scan(&known); err != nil {
						return err
					}
					if !known {
						break
					}
				}
				if _, err := tx.ExecContext(ctx, `UPDATE steam_playtime SET state = '`+playWaiting+`', updated_at = `+nowSQL+`
					WHERE user_id = ?1 AND app_id = ?2 AND state = '`+playLater+`' AND steam_id = (SELECT steam_id FROM users WHERE id = ?1)`, userID, g.AppID); err != nil {
					return err
				}
			}
			old := !last.IsZero() && minutes == 0 && g.Minutes > seen[g.AppID].counted.Int64 ||
				recorded != "" && g.Minutes > 0 && (g.LastPlayed.IsZero() || g.LastPlayed.After(parseTS(recorded)))
			// 0 minutes of a game that was played is a bad answer: nothing to count from.
			counted := sql.NullInt64{Int64: g.Minutes, Valid: g.Minutes > 0 || g.LastPlayed.IsZero()}
			if _, err := stmt.ExecContext(ctx, userID, g.AppID, g.Name, g.Minutes, ts(g.LastPlayed), ts(at), counted, old); err != nil {
				return err
			}
		}
		return nil
	})
}

// SteamToMatch returns the user's apps IGDB hasn't been asked about
// (for the game or its cover), or that had no game or cover before
// recheck.
func (s *Store) SteamToMatch(ctx context.Context, userID int64, recheck time.Time) ([]int64, error) {
	return queryList(ctx, s.q(ctx), scanOne[int64], `SELECT app_id FROM steam_games WHERE user_id = ?
		AND (matched_at IS NULL OR cover_url IS NULL OR ((cover_url = '' OR igdb_id IS NULL) AND matched_at < ?)) ORDER BY app_id`, userID, ts(recheck))
}

// SteamMatch is the IGDB game a Steam app is (0: none), and its cover's
// URL there or at Steam ("": none).
type SteamMatch struct {
	Game         int64
	CoverURL     string
	CoverUnknown bool // Steam couldn't be asked; with no cover known, it's asked again next sync
}

// SetSteamMatches records IGDB's answer for apps: found maps an app to
// its game; apps missing from it have none. A cover already downloaded
// stays, and so does a known URL with no other to replace it, and the
// game of one the user has an entry for: a merge may have picked it.
func (s *Store) SetSteamMatches(ctx context.Context, userID int64, apps []int64, found map[int64]SteamMatch, at time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `UPDATE steam_games SET igdb_id = iif(EXISTS (SELECT 1 FROM library_entries e JOIN works w ON w.id = e.work_id
				WHERE e.user_id = steam_games.user_id AND e.deleted_at IS NULL AND w.type = 'game' AND w.deleted_at IS NULL
					AND CAST(w.external_ids ->> '$.igdb' AS INTEGER) = steam_games.igdb_id), igdb_id, ?),
			cover_url = coalesce(nullif(?, ''), nullif(cover_url, ''), ?), matched_at = ? WHERE user_id = ? AND app_id = ?`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, app := range apps {
			m := found[app]
			if _, err := stmt.ExecContext(ctx, nullID(m.Game), m.CoverURL, sql.NullString{Valid: !m.CoverUnknown}, ts(at), userID, app); err != nil {
				return err
			}
		}
		return nil
	})
}

// SteamCover is a Steam game's cover, to download.
type SteamCover struct {
	AppID int64
	URL   string
}

// SteamCoversToFetch returns the user's Steam games whose cover
// isn't downloaded yet.
func (s *Store) SteamCoversToFetch(ctx context.Context, userID int64) ([]SteamCover, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (SteamCover, error) {
		var c SteamCover
		return c, r.Scan(&c.AppID, &c.URL)
	}, `SELECT app_id, cover_url FROM steam_games WHERE user_id = ? AND cover_url <> '' AND cover_path IS NULL ORDER BY app_id`, userID)
}

// DropSteamCovers forgets the downloaded covers of the user's Steam games
// whose cover's URL is now another, by app, so that one is downloaded; a
// wishlist's games with its account, owned ones with "". It returns the
// files, for the caller to delete.
func (s *Store) DropSteamCovers(ctx context.Context, userID int64, wishlist string, urls map[int64]string) ([]string, error) {
	find := `SELECT cover_path FROM steam_games WHERE user_id = ? AND app_id = ? AND cover_path IS NOT NULL AND cover_url IS NOT ? AND ? = ''`
	drop := `UPDATE steam_games SET cover_path = NULL WHERE user_id = ? AND app_id = ?`
	if wishlist != "" {
		find = `SELECT cover_path FROM steam_wishlist WHERE user_id = ? AND app_id = ? AND cover_path IS NOT NULL AND cover_url IS NOT ? AND steam_id = ?`
		drop = `UPDATE steam_wishlist SET cover_path = NULL WHERE user_id = ? AND app_id = ? AND steam_id = ?`
	}
	var files []string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		for app, url := range urls {
			if url == "" {
				continue
			}
			var file string
			err := tx.QueryRowContext(ctx, find, userID, app, url, wishlist).Scan(&file)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			args := []any{userID, app}
			if wishlist != "" {
				args = append(args, wishlist)
			}
			if _, err := tx.ExecContext(ctx, drop, args...); err != nil {
				return err
			}
			files = append(files, file)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// SetSteamCover records a Steam game's cover file, downloaded from url,
// or with "" that its cover couldn't be had (it's tried again when IGDB is
// next asked about the app). ErrStale means the cover is at another URL
// now. It returns the file it replaces, if any, for the caller to delete.
func (s *Store) SetSteamCover(ctx context.Context, userID, appID int64, url, file string) (string, error) {
	var old, now string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT coalesce(cover_path, ''), coalesce(cover_url, '') FROM steam_games WHERE user_id = ? AND app_id = ?`,
			userID, appID).Scan(&old, &now)
		if err != nil {
			return notFound(err)
		}
		if now != url {
			return ErrStale
		}
		if file == "" {
			_, err = tx.ExecContext(ctx, `UPDATE steam_games SET cover_url = '', cover_path = NULL WHERE user_id = ? AND app_id = ?`, userID, appID)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE steam_games SET cover_path = ? WHERE user_id = ? AND app_id = ?`, file, userID, appID)
		}
		return err
	})
	if old == file {
		old = ""
	}
	return old, err
}

// steamLinks maps Steam app IDs and IGDB game IDs to the user's live game
// entries whose works carry them (the oldest entry wins a tie).
type steamLinks struct {
	bySteam, byIGDB map[int64]int64
}

func (l steamLinks) entry(appID, igdbID int64) int64 {
	if e := l.bySteam[appID]; e != 0 {
		return e
	}
	if igdbID != 0 {
		return l.byIGDB[igdbID]
	}
	return 0
}

func loadSteamLinks(ctx context.Context, q querier, userID int64) (steamLinks, error) {
	l := steamLinks{bySteam: map[int64]int64{}, byIGDB: map[int64]int64{}}
	type link struct {
		entry       int64
		steam, igdb sql.NullString
	}
	rows, err := queryList(ctx, q, func(r scanner) (link, error) {
		var k link
		return k, r.Scan(&k.entry, &k.steam, &k.igdb)
	}, `SELECT e.id, CAST(w.external_ids ->> '$.steam' AS TEXT), CAST(w.external_ids ->> '$.igdb' AS TEXT)
		FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND w.deleted_at IS NULL
		AND w.type = 'game' AND w.parent_id IS NULL
		AND (w.external_ids ->> '$.steam' IS NOT NULL OR w.external_ids ->> '$.igdb' IS NOT NULL)
		ORDER BY e.id`, userID)
	if err != nil {
		return l, err
	}
	add := func(m map[int64]int64, v sql.NullString, entry int64) {
		if id, err := strconv.ParseInt(v.String, 10, 64); err == nil && id > 0 {
			if _, ok := m[id]; !ok {
				m[id] = entry
			}
		}
	}
	for _, k := range rows {
		add(l.bySteam, k.steam, k.entry)
		add(l.byIGDB, k.igdb, k.entry)
	}
	return l, nil
}

const steamGameCols = `app_id, name, minutes, coalesce(last_played, ''), coalesce(igdb_id, 0), matched_at IS NOT NULL, ignored_at IS NOT NULL, coalesce(cover_path, ''), coalesce(cover_url, ''),
	unlocked, achievements`

func scanSteamGame(r scanner) (SteamGame, error) {
	var g SteamGame
	var last string
	err := r.Scan(&g.AppID, &g.Name, &g.Minutes, &last, &g.IGDBID, &g.Matched, &g.Ignored, &g.Cover, &g.CoverURL, &g.Progress.Unlocked, &g.Progress.Total)
	g.Progress.AppID = g.AppID
	if last != "" {
		g.LastPlayed, _ = time.Parse(tsLayout, last)
	}
	return g, err
}

// steamGames returns the user's games from the latest sync (ignored ones
// too), with the entries tracking them.
func (s *Store) steamGames(ctx context.Context, userID int64) ([]SteamGame, error) {
	games, err := queryList(ctx, s.q(ctx), scanSteamGame, `SELECT `+steamGameCols+` FROM steam_games
		WHERE user_id = ? AND `+steamRead+` AND synced_at = (SELECT max(synced_at) FROM steam_games WHERE user_id = ?)
		ORDER BY last_played DESC NULLS LAST, minutes DESC, name COLLATE NOCASE, app_id`, userID, userID)
	if err != nil {
		return nil, err
	}
	links, err := loadSteamLinks(ctx, s.q(ctx), userID)
	if err != nil {
		return nil, err
	}
	for i := range games {
		games[i].EntryID = links.entry(games[i].AppID, games[i].IGDBID)
	}
	return games, nil
}

// SteamInbox returns the user's untracked Steam games for one filter
// (SteamPlayed, SteamUnplayed or SteamIgnored), most recently played
// first.
func (s *Store) SteamInbox(ctx context.Context, userID int64, filter string) ([]SteamGame, error) {
	games, err := s.steamGames(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := []SteamGame{}
	for _, g := range games {
		if g.EntryID == 0 && steamFilter(g) == filter {
			out = append(out, g)
		}
	}
	return out, nil
}

func steamFilter(g SteamGame) string {
	switch {
	case g.Ignored:
		return SteamIgnored
	case g.Minutes > 0:
		return SteamPlayed
	}
	return SteamUnplayed
}

// SteamSynced says when a sync last found games on the user's Steam
// account; zero: never.
func (s *Store) SteamSynced(ctx context.Context, userID int64) (time.Time, error) {
	var last sql.NullString
	err := s.q(ctx).QueryRowContext(ctx, `SELECT max(synced_at) FROM steam_games
		WHERE user_id = ? AND `+steamRead, userID).Scan(&last)
	if err != nil || !last.Valid {
		return time.Time{}, err
	}
	return time.Parse(tsLayout, last.String)
}

// SteamGame returns one of the user's Steam games.
func (s *Store) SteamGame(ctx context.Context, userID, appID int64) (SteamGame, error) {
	g, err := scanSteamGame(s.q(ctx).QueryRowContext(ctx, `SELECT `+steamGameCols+` FROM steam_games WHERE user_id = ? AND app_id = ?`, userID, appID))
	if err != nil {
		return g, notFound(err)
	}
	links, err := loadSteamLinks(ctx, s.q(ctx), userID)
	g.EntryID = links.entry(g.AppID, g.IGDBID)
	return g, err
}

// SetSteamIgnored hides a game from the inbox, or brings it back.
func (s *Store) SetSteamIgnored(ctx context.Context, userID, appID int64, ignored bool) error {
	q := `UPDATE steam_games SET ignored_at = NULL WHERE user_id = ? AND app_id = ?`
	if ignored {
		q = `UPDATE steam_games SET ignored_at = coalesce(ignored_at, ` + nowSQL + `) WHERE user_id = ? AND app_id = ?`
	}
	return mustAffect(s.q(ctx).ExecContext(ctx, q, userID, appID))
}

// SteamHours is the lifetime Steam playtime of the apps tracked by one
// entry (several apps can be one game).
func (s *Store) SteamHours(ctx context.Context, userID, entryID int64) (float64, error) {
	totals, err := s.steamTotals(ctx, s.q(ctx), userID)
	return exactHours(totals[entryID]), err
}

// steamLastPlayed is when each entry was last played on Steam, of those
// it says so of.
func (s *Store) steamLastPlayed(ctx context.Context, userID int64) (map[int64]time.Time, error) {
	type row struct {
		app, igdb int64
		at        string
	}
	q := s.q(ctx)
	rows, err := queryList(ctx, q, func(r scanner) (x row, err error) { return x, r.Scan(&x.app, &x.igdb, &x.at) },
		`SELECT app_id, coalesce(igdb_id, 0), last_played FROM steam_games WHERE user_id = ? AND last_played IS NOT NULL`, userID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	links, err := loadSteamLinks(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	last := map[int64]time.Time{}
	for _, x := range rows {
		if e, at := links.entry(x.app, x.igdb), parseTS(x.at); e != 0 && at.After(last[e]) {
			last[e] = at
		}
	}
	return last, nil
}

// steamTotals sums the lifetime minutes of the user's Steam apps per
// tracking entry, less what was skipped.
func (s *Store) steamTotals(ctx context.Context, q querier, userID int64) (map[int64]int64, error) {
	type row struct{ app, igdb, minutes int64 }
	rows, err := queryList(ctx, q, func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.app, &x.igdb, &x.minutes)
	}, `SELECT app_id, coalesce(igdb_id, 0), minutes - coalesce((SELECT sum(p.minutes) FROM steam_playtime p JOIN users u ON u.id = p.user_id AND u.steam_id = p.steam_id
			WHERE p.user_id = g.user_id AND p.app_id = g.app_id AND p.state = '`+playSkipped+`'), 0)
		FROM steam_games g WHERE user_id = ? AND minutes > 0`, userID)
	if err != nil {
		return nil, err
	}
	links, err := loadSteamLinks(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	totals := map[int64]int64{}
	for _, x := range rows {
		if e := links.entry(x.app, x.igdb); e != 0 {
			totals[e] += x.minutes
		}
	}
	return totals, nil
}
