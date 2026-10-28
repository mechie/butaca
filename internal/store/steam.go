package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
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
	Matched    bool      // IGDB has been asked
	Ignored    bool
	EntryID    int64 // the library entry tracking it; 0: untracked
}

// Hours is the lifetime playtime in hours, to one decimal.
// SteamPlatform is the platform of passes logged from Steam.
const SteamPlatform = "PC"

func (g SteamGame) Hours() float64 { return hours(g.Minutes) }

func hours(minutes int64) float64 { return math.Round(float64(minutes)/6) / 10 }

// Steam inbox filters.
const (
	SteamPlayed   = "played"   // untracked, not ignored, played
	SteamUnplayed = "unplayed" // untracked, not ignored, never played
	SteamIgnored  = "ignored"  // untracked and ignored
)

const tsLayout = "2006-01-02T15:04:05Z"

func ts(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(tsLayout)
}

// SteamID returns the user's SteamID64, "" if unset.
func (s *Store) SteamID(ctx context.Context, userID int64) (string, error) {
	var id sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT steam_id FROM users WHERE id = ?`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id.String, err
}

// SetSteamID stores the user's SteamID64 (already validated); "" clears
// it, which stops the sync and keeps the games already synced.
func (s *Store) SetSteamID(ctx context.Context, userID int64, steamID string) error {
	return mustAffect(s.DB.ExecContext(ctx,
		`UPDATE users SET steam_id = ?, updated_at = `+nowSQL+` WHERE id = ?`, nullString(steamID), userID))
}

// SteamUserIDs lists the users who have set a Steam ID, for the daily
// sync. It's the one Steam method that isn't about a single user.
func (s *Store) SteamUserIDs(ctx context.Context) ([]int64, error) {
	return queryList(ctx, s.DB, func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT id FROM users WHERE steam_id IS NOT NULL ORDER BY id`)
}

// SaveSteamGames records a sync: new games are added, known ones get
// Steam's current name and playtime. Games missing from the list keep
// their old synced_at, which hides them from the inbox.
func (s *Store) SaveSteamGames(ctx context.Context, userID int64, games []SteamOwned, at time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO steam_games (user_id, app_id, name, minutes, last_played, synced_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id, app_id) DO UPDATE SET name = excluded.name, minutes = excluded.minutes,
				last_played = excluded.last_played, synced_at = excluded.synced_at`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, g := range games {
			if _, err := stmt.ExecContext(ctx, userID, g.AppID, g.Name, max(g.Minutes, 0), ts(g.LastPlayed), ts(at)); err != nil {
				return err
			}
		}
		return nil
	})
}

// SteamToMatch returns the user's apps IGDB hasn't been asked about, or
// that it had no game for before recheck.
func (s *Store) SteamToMatch(ctx context.Context, userID int64, recheck time.Time) ([]int64, error) {
	return queryList(ctx, s.DB, func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT app_id FROM steam_games WHERE user_id = ?
		AND (matched_at IS NULL OR (igdb_id IS NULL AND matched_at < ?)) ORDER BY app_id`, userID, ts(recheck))
}

// SetSteamMatches records IGDB's answer for apps: found maps an app to
// its game; apps missing from it have none.
func (s *Store) SetSteamMatches(ctx context.Context, userID int64, apps []int64, found map[int64]int64, at time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `UPDATE steam_games SET igdb_id = ?, matched_at = ? WHERE user_id = ? AND app_id = ?`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, app := range apps {
			if _, err := stmt.ExecContext(ctx, nullID(found[app]), ts(at), userID, app); err != nil {
				return err
			}
		}
		return nil
	})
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

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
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

const steamGameCols = `app_id, name, minutes, coalesce(last_played, ''), coalesce(igdb_id, 0), matched_at IS NOT NULL, ignored_at IS NOT NULL`

func scanSteamGame(r scanner) (SteamGame, error) {
	var g SteamGame
	var last string
	err := r.Scan(&g.AppID, &g.Name, &g.Minutes, &last, &g.IGDBID, &g.Matched, &g.Ignored)
	if last != "" {
		g.LastPlayed, _ = time.Parse(tsLayout, last)
	}
	return g, err
}

// steamGames returns the user's games from the latest sync (ignored ones
// too), with the entries tracking them.
func (s *Store) steamGames(ctx context.Context, userID int64) ([]SteamGame, error) {
	games, err := queryList(ctx, s.DB, scanSteamGame, `SELECT `+steamGameCols+` FROM steam_games
		WHERE user_id = ? AND synced_at = (SELECT max(synced_at) FROM steam_games WHERE user_id = ?)
		ORDER BY last_played DESC NULLS LAST, minutes DESC, name COLLATE NOCASE, app_id`, userID, userID)
	if err != nil {
		return nil, err
	}
	links, err := loadSteamLinks(ctx, s.DB, userID)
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

// SteamSummary counts the inbox and says when the last sync was.
type SteamSummary struct {
	Counts   map[string]int // untracked games per filter
	Tracked  int
	LastSync time.Time // zero: never
}

// SteamSummary returns the user's inbox counts.
func (s *Store) SteamSummary(ctx context.Context, userID int64) (SteamSummary, error) {
	sum := SteamSummary{Counts: map[string]int{}}
	var last sql.NullString
	if err := s.DB.QueryRowContext(ctx, `SELECT max(synced_at) FROM steam_games WHERE user_id = ?`, userID).Scan(&last); err != nil {
		return sum, err
	}
	if last.Valid {
		sum.LastSync, _ = time.Parse(tsLayout, last.String)
	}
	games, err := s.steamGames(ctx, userID)
	if err != nil {
		return sum, err
	}
	for _, g := range games {
		if g.EntryID != 0 {
			sum.Tracked++
		} else {
			sum.Counts[steamFilter(g)]++
		}
	}
	return sum, nil
}

// SteamGame returns one of the user's Steam games.
func (s *Store) SteamGame(ctx context.Context, userID, appID int64) (SteamGame, error) {
	g, err := scanSteamGame(s.DB.QueryRowContext(ctx, `SELECT `+steamGameCols+` FROM steam_games WHERE user_id = ? AND app_id = ?`, userID, appID))
	if errors.Is(err, sql.ErrNoRows) {
		return g, ErrNotFound
	}
	if err != nil {
		return g, err
	}
	links, err := loadSteamLinks(ctx, s.DB, userID)
	g.EntryID = links.entry(g.AppID, g.IGDBID)
	return g, err
}

// SetSteamIgnored hides a game from the inbox, or brings it back.
func (s *Store) SetSteamIgnored(ctx context.Context, userID, appID int64, ignored bool) error {
	q := `UPDATE steam_games SET ignored_at = NULL WHERE user_id = ? AND app_id = ?`
	if ignored {
		q = `UPDATE steam_games SET ignored_at = coalesce(ignored_at, ` + nowSQL + `) WHERE user_id = ? AND app_id = ?`
	}
	return mustAffect(s.DB.ExecContext(ctx, q, userID, appID))
}

// SteamHours is the lifetime Steam playtime of the apps tracked by one
// entry (several apps can be one game).
func (s *Store) SteamHours(ctx context.Context, userID, entryID int64) (float64, error) {
	totals, err := s.steamTotals(ctx, s.DB, userID)
	return hours(totals[entryID]), err
}

// steamTotals sums the lifetime minutes of the user's Steam apps per
// tracking entry.
func (s *Store) steamTotals(ctx context.Context, q querier, userID int64) (map[int64]int64, error) {
	type row struct{ app, igdb, minutes int64 }
	rows, err := queryList(ctx, q, func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.app, &x.igdb, &x.minutes)
	}, `SELECT app_id, coalesce(igdb_id, 0), minutes FROM steam_games WHERE user_id = ? AND minutes > 0`, userID)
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

// SyncSteamHours copies Steam's lifetime playtime onto tracked games'
// current passes (with SteamPlatform, unless one is set) and returns how
// many changed. A pass gets it only when
// it's in progress and the entry's only pass, not marked as a repeat:
// lifetime playtime would count earlier playthroughs into a replay. Hours
// never go down, so a higher figure typed by hand (another platform, say)
// stays.
func (s *Store) SyncSteamHours(ctx context.Context, userID int64) (int, error) {
	changed := 0
	err := s.tx(ctx, func(tx *sql.Tx) error {
		totals, err := s.steamTotals(ctx, tx, userID)
		if err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `UPDATE passes SET hours = ?, platform = coalesce(nullif(platform, ''), '`+SteamPlatform+`'), updated_at = `+nowSQL+`
			WHERE entry_id = ? AND deleted_at IS NULL AND status = 'in_progress' AND is_repeat = 0
			AND (hours IS NULL OR hours < ?)
			AND (SELECT count(*) FROM passes q WHERE q.entry_id = passes.entry_id AND q.deleted_at IS NULL) = 1
			AND entry_id IN (SELECT id FROM library_entries WHERE user_id = ? AND deleted_at IS NULL)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for entry, minutes := range totals {
			h := hours(minutes)
			if h <= 0 {
				continue
			}
			res, err := stmt.ExecContext(ctx, h, entry, h, userID)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			changed += int(n)
		}
		return nil
	})
	return changed, err
}
