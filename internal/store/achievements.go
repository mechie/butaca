package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// SteamProgress is how many of a Steam game's achievements a user has.
type SteamProgress struct {
	AppID           int64
	Unlocked, Total int
}

// Complete says whether every achievement is unlocked.
func (p SteamProgress) Complete() bool { return p.Total > 0 && p.Unlocked >= p.Total }

// SteamUnlock is an achievement a user has, by Steam's internal name.
type SteamUnlock struct {
	Key string
	At  time.Time // zero: Steam gave no date
}

// SteamAchievement is one of a game's achievements, as Steam describes it.
type SteamAchievement struct {
	Key, Name, Description string
	Hidden                 bool
	Rarity                 float64 // percentage of players who have it; < 0: unknown
	Icon                   string  // its file name at Steam
}

// Rarities under which an unlocked achievement stands out: Steam's own
// rare mark, and Butaca's rarest.
const (
	RareBelow   = 10
	RarestBelow = 1
)

// Achievement is an achievement as a user has it, or doesn't.
type Achievement struct {
	SteamAchievement
	Cover    string // its downloaded icon; "": none (yet)
	Unlocked bool
	At       time.Time // zero: locked, or no date
}

// Rare says whether few players have it: "rare", "rarest", or "".
func (a Achievement) Rare() string {
	switch {
	case a.Rarity < 0:
		return ""
	case a.Rarity < RarestBelow:
		return "rarest"
	case a.Rarity < RareBelow:
		return "rare"
	}
	return ""
}

// medalSQL is whether an entry (its ID and type, as qualified SQL names)
// is a game taken to 100%: every Steam achievement unlocked, or a pass
// marked so.
func medalSQL(entry, typ string) string {
	return `(` + typ + ` = 'game' AND (EXISTS (SELECT 1 FROM passes mp WHERE mp.entry_id = ` + entry + ` AND mp.deleted_at IS NULL AND mp.completion = '100%')
		OR EXISTS (SELECT 1 FROM v_steam_progress msp WHERE msp.entry_id = ` + entry + ` AND msp.complete)))`
}

// steamTx runs fn if the user's Steam account is still steamID, which
// what fn saves was read for. ErrNotFound: it's another by now.
func (s *Store) steamTx(ctx context.Context, userID int64, steamID string, fn func(tx *sql.Tx) error) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var same bool
		err := tx.QueryRowContext(ctx, `SELECT coalesce(steam_id, '') = ? FROM users WHERE id = ?`, steamID, userID).Scan(&same)
		if err == nil && !same {
			err = ErrNotFound
		}
		if err != nil {
			return notFound(err)
		}
		return fn(tx)
	})
}

// SaveSteamProgress records how many achievements the account steamID has
// in the user's games, and how many are unlocked; the unlocks of a game
// with none now go. A game Steam counts no achievements for keeps what's
// known.
func (s *Store) SaveSteamProgress(ctx context.Context, userID int64, steamID string, games []SteamProgress) error {
	return s.steamTx(ctx, userID, steamID, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `UPDATE steam_games SET achievements = ?1, unlocked = ?2,
			unlocks_for = iif(?2 = 0, NULL, unlocks_for) WHERE user_id = ?3 AND app_id = ?4`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, g := range games {
			if g.Total <= 0 {
				continue
			}
			if _, err := stmt.ExecContext(ctx, g.Total, max(g.Unlocked, 0), userID, g.AppID); err != nil {
				return err
			}
			if g.Unlocked == 0 {
				if _, err := tx.ExecContext(ctx, `DELETE FROM steam_unlocks WHERE user_id = ? AND app_id = ?`, userID, g.AppID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// SteamUnlocksToFetch returns the user's Steam games (those of entryID
// alone, unless it's 0) whose unlocked count isn't the one their unlocks
// were last read for, or that Steam last gave no dates for before undated.
func (s *Store) SteamUnlocksToFetch(ctx context.Context, userID, entryID int64, undated time.Time) ([]int64, error) {
	return queryList(ctx, s.q(ctx), scanOne[int64], `SELECT app_id FROM steam_games
		WHERE user_id = ?1 AND (?2 = 0 OR app_id IN (SELECT app_id FROM v_steam_progress WHERE user_id = ?1 AND entry_id = ?2)) AND unlocked > 0 AND (unlocks_for IS NOT unlocked OR undated_at < ?3)
		ORDER BY last_played DESC NULLS LAST, app_id`, userID, entryID, ts(undated))
}

// SaveSteamUnlocks replaces what the user has unlocked in a game, as read
// for the account steamID. ErrNotFound: not their game, or their account
// is another by now.
func (s *Store) SaveSteamUnlocks(ctx context.Context, userID, appID int64, steamID string, unlocks []SteamUnlock) error {
	return s.steamTx(ctx, userID, steamID, func(tx *sql.Tx) error {
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE steam_games SET unlocks_for = unlocked, undated_at = NULL
			WHERE user_id = ? AND app_id = ?`, userID, appID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM steam_unlocks WHERE user_id = ? AND app_id = ?`, userID, appID); err != nil {
			return err
		}
		return addUnlocks(ctx, tx, userID, appID, unlocks)
	})
}

// AddSteamUnlocks is SaveSteamUnlocks for a game Steam gave no dates for
// at the time at: it adds to what's known.
func (s *Store) AddSteamUnlocks(ctx context.Context, userID, appID int64, steamID string, unlocks []SteamUnlock, at time.Time) error {
	return s.steamTx(ctx, userID, steamID, func(tx *sql.Tx) error {
		if err := mustAffect(tx.ExecContext(ctx, `UPDATE steam_games SET unlocks_for = unlocked, undated_at = ?
			WHERE user_id = ? AND app_id = ?`, ts(at), userID, appID)); err != nil {
			return err
		}
		return addUnlocks(ctx, tx, userID, appID, unlocks)
	})
}

func addUnlocks(ctx context.Context, tx *sql.Tx, userID, appID int64, unlocks []SteamUnlock) error {
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO steam_unlocks (user_id, app_id, key, unlocked_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, u := range unlocks {
		if _, err := stmt.ExecContext(ctx, userID, appID, u.Key, ts(u.At)); err != nil {
			return err
		}
	}
	return nil
}

// SteamAppsToDescribe returns the Steam games in the user's library (those
// of entryID alone, unless it's 0) whose achievements haven't been read, were read before stale, or have changed
// in number since a read before changed.
func (s *Store) SteamAppsToDescribe(ctx context.Context, userID, entryID int64, stale, changed time.Time) ([]int64, error) {
	return queryList(ctx, s.q(ctx), scanOne[int64], `SELECT sp.app_id FROM v_steam_progress sp
		LEFT JOIN steam_achievements a ON a.app_id = sp.app_id
		WHERE sp.user_id = ?1 AND ?4 IN (0, sp.entry_id) GROUP BY sp.app_id
		HAVING count(a.id) = 0 OR max(a.fetched_at) < ?2 OR (count(DISTINCT a.id) <> max(sp.achievements) AND max(a.fetched_at) < ?3)
		ORDER BY sp.app_id`, userID, ts(stale), ts(changed), entryID)
}

// SteamAchievements returns a game's achievements, for matching what
// Steam names another way.
func (s *Shared) SteamAchievements(ctx context.Context, appID int64) ([]SteamAchievement, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (SteamAchievement, error) {
		var a SteamAchievement
		return a, r.Scan(&a.Key, &a.Name, &a.Description, &a.Hidden, &a.Rarity, &a.Icon)
	}, `SELECT key, name, description, hidden, coalesce(rarity, -1), icon FROM steam_achievements WHERE app_id = ? ORDER BY id`, appID)
}

// SaveSteamAchievements replaces a game's achievements, keeping the icons
// already downloaded. It returns the icon files nothing uses any more,
// for the caller to delete.
func (s *Shared) SaveSteamAchievements(ctx context.Context, appID int64, list []SteamAchievement, at time.Time) ([]string, error) {
	var unused []string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		type icon struct{ name, path string }
		had, err := queryList(ctx, tx, func(r scanner) (icon, error) {
			var i icon
			return i, r.Scan(&i.name, &i.path)
		}, `SELECT DISTINCT icon, icon_path FROM steam_achievements WHERE app_id = ? AND icon_path <> ''`, appID)
		if err != nil {
			return err
		}
		paths := map[string]string{}
		for _, i := range had {
			paths[i.name] = i.path
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM steam_achievements WHERE app_id = ?`, appID); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO steam_achievements (app_id, key, name, description, hidden, rarity, icon, icon_path, fetched_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		used := map[string]bool{}
		for _, a := range list {
			var rarity any
			if a.Rarity >= 0 && a.Rarity <= 100 {
				rarity = a.Rarity
			}
			used[a.Icon] = true
			if _, err := stmt.ExecContext(ctx, appID, a.Key, a.Name, a.Description, a.Hidden, rarity, a.Icon, nullString(paths[a.Icon]), ts(at)); err != nil {
				return err
			}
		}
		for name, path := range paths {
			if !used[name] {
				unused = append(unused, path)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return unused, nil
}

// SteamIconsToFetch returns up to n of a game's icons that aren't
// downloaded yet, by their file names at Steam.
func (s *Shared) SteamIconsToFetch(ctx context.Context, appID int64, n int) ([]string, error) {
	return queryList(ctx, s.q(ctx), scanOne[string], `SELECT DISTINCT icon FROM steam_achievements
		WHERE app_id = ? AND icon <> '' AND icon_path IS NULL ORDER BY icon LIMIT ?`, appID, n)
}

// SetSteamIcon records an icon's downloaded file, or with "" that it
// couldn't be had. ErrNotFound: no achievement of the game waits for it.
func (s *Shared) SetSteamIcon(ctx context.Context, appID int64, icon, file string) error {
	return mustAffect(s.q(ctx).ExecContext(ctx, `UPDATE steam_achievements SET icon_path = ?
		WHERE app_id = ? AND icon = ? AND icon_path IS NULL`, file, appID, icon))
}

// FirstUnlock is when the user unlocked their first achievement in a
// Steam game; zero when they have none, or when one has no date and may
// have come before.
func (s *Store) FirstUnlock(ctx context.Context, userID, appID int64) (time.Time, error) {
	var first sql.NullString
	err := s.q(ctx).QueryRowContext(ctx, `SELECT iif(count(*) = count(unlocked_at), min(unlocked_at), NULL)
		FROM steam_unlocks WHERE user_id = ? AND app_id = ?`, userID, appID).Scan(&first)
	return parseTS(first.String), err
}

func parseTS(v string) time.Time {
	t, _ := time.Parse(tsLayout, v)
	return t
}

// EntryProgress is the achievements of the Steam game an entry is: of
// two editions, the complete one, else the one with more unlocked. The
// zero value: none.
func (s *Store) EntryProgress(ctx context.Context, userID, entryID int64) (SteamProgress, error) {
	list, err := queryList(ctx, s.q(ctx), func(r scanner) (SteamProgress, error) {
		var p SteamProgress
		return p, r.Scan(&p.AppID, &p.Unlocked, &p.Total)
	}, `SELECT app_id, unlocked, achievements FROM v_steam_progress WHERE user_id = ? AND entry_id = ?
		ORDER BY complete DESC, unlocked DESC, app_id LIMIT 1`, userID, entryID)
	if err != nil || len(list) == 0 {
		return SteamProgress{}, err
	}
	return list[0], nil
}

// AchievementCounts is how many of a game's achievements are described,
// by where its page lists them.
type AchievementCounts struct{ Unlocked, Locked, Hidden int }

// Achievements lists the window w of a Steam game's achievements as the
// user has them: the unlocked, newest first, then the locked, the most
// common first. A hidden locked one is left out, only counted.
func (s *Store) Achievements(ctx context.Context, userID, appID int64, w Window) ([]Achievement, AchievementCounts, error) {
	var n AchievementCounts
	if err := s.q(ctx).QueryRowContext(ctx, `SELECT count(u.id), coalesce(sum(u.id IS NULL AND a.hidden = 0), 0),
		coalesce(sum(u.id IS NULL AND a.hidden = 1), 0)`+fromAchievements, userID, appID).Scan(&n.Unlocked, &n.Locked, &n.Hidden); err != nil {
		return nil, n, err
	}
	limit, largs := w.sql()
	list, err := queryList(ctx, s.q(ctx), scanAchievement, `SELECT `+achievementCols+fromAchievements+` AND (u.id IS NOT NULL OR a.hidden = 0)
		ORDER BY u.id IS NULL, u.unlocked_at DESC NULLS LAST, iif(u.id IS NULL, -coalesce(a.rarity, 0), coalesce(a.rarity, 101)), a.id`+limit,
		append([]any{userID, appID}, largs...)...)
	return list, n, err
}

// HiddenAchievements lists a Steam game's achievements that are a secret
// until unlocked, and the user hasn't.
func (s *Store) HiddenAchievements(ctx context.Context, userID, appID int64) ([]Achievement, error) {
	return queryList(ctx, s.q(ctx), scanAchievement, `SELECT `+achievementCols+fromAchievements+`
		AND a.hidden = 1 AND u.id IS NULL ORDER BY a.rarity DESC, a.id`, userID, appID)
}

const (
	achievementCols = `a.key, a.name, a.description, a.hidden, coalesce(a.rarity, -1), a.icon, coalesce(a.icon_path, ''), u.id IS NOT NULL, coalesce(u.unlocked_at, '')`
	// A game's (?2) achievements, with the user's (?1) unlocks.
	fromAchievements = ` FROM steam_achievements a LEFT JOIN steam_unlocks u ON u.user_id = ?1 AND u.app_id = a.app_id AND u.key = a.key WHERE a.app_id = ?2`
)

func scanAchievement(r scanner) (Achievement, error) {
	var a Achievement
	var at string
	err := r.Scan(&a.Key, &a.Name, &a.Description, &a.Hidden, &a.Rarity, &a.Icon, &a.Cover, &a.Unlocked, &at)
	a.At = parseTS(at)
	return a, err
}

// bestApps is the SQL for each of the user's (?1) game entries with Steam
// achievements and the app that stands for it, as EntryProgress picks it.
const bestApps = `(SELECT * FROM (SELECT *, row_number() OVER (PARTITION BY entry_id ORDER BY complete DESC, unlocked DESC, app_id) AS nth
	FROM v_steam_progress WHERE user_id = ?1) WHERE nth = 1)`

// Period is a stretch of time, From up to To; the zero one is all time,
// which also holds what has no date.
type Period struct{ From, To time.Time }

// sql is the condition that the time col is in p (?2 to ?3).
func (p Period) sql(col string) string {
	return `(?2 IS NULL OR ` + col + ` >= ?2 AND ` + col + ` < ?3)`
}

// GameUnlocks is what the user unlocked in a game in a period: N, of
// them Rare and Rarest (by Achievement.Rare; none is in both).
type GameUnlocks struct {
	EntryID         int64
	Title           string
	N, Rare, Rarest int
}

// UnlocksByGame counts the achievements the user unlocked in p in each
// game in their library, the most first.
func (s *Store) UnlocksByGame(ctx context.Context, userID int64, p Period) ([]GameUnlocks, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (GameUnlocks, error) {
		var g GameUnlocks
		return g, r.Scan(&g.EntryID, &g.Title, &g.N, &g.Rare, &g.Rarest)
	}, `SELECT e.id, `+shownTitle(ctx, "w")+` AS title, count(*),
			coalesce(sum(a.rarity >= ?4 AND a.rarity < ?5), 0), coalesce(sum(a.rarity < ?4), 0)
		FROM `+bestApps+` b JOIN library_entries e ON e.id = b.entry_id JOIN works w ON w.id = e.work_id
		JOIN steam_unlocks u ON u.user_id = ?1 AND u.app_id = b.app_id
		LEFT JOIN steam_achievements a ON a.app_id = u.app_id AND a.key = u.key
		WHERE `+p.sql("u.unlocked_at")+`
		GROUP BY e.id ORDER BY count(*) DESC, title COLLATE NOCASE, e.id`, userID, ts(p.From), ts(p.To), RarestBelow, RareBelow)
}

// GameAchievement is an unlocked achievement with its game.
type GameAchievement struct {
	Achievement
	EntryID int64
	Game    string
}

// RarestUnlocks lists the n achievements fewest players have of those the
// user unlocked in p, in games in their library.
func (s *Store) RarestUnlocks(ctx context.Context, userID int64, p Period, n int) ([]GameAchievement, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (GameAchievement, error) {
		var g GameAchievement
		var err error
		g.Achievement, err = scanAchievement(scanTail{r, []any{&g.EntryID, &g.Game}})
		return g, err
	}, `SELECT `+achievementCols+`, e.id, `+shownTitle(ctx, "w")+`
		FROM `+bestApps+` b JOIN library_entries e ON e.id = b.entry_id JOIN works w ON w.id = e.work_id
		JOIN steam_unlocks u ON u.user_id = ?1 AND u.app_id = b.app_id
		JOIN steam_achievements a ON a.app_id = u.app_id AND a.key = u.key AND a.rarity IS NOT NULL
		WHERE `+p.sql("u.unlocked_at")+`
		ORDER BY a.rarity, u.unlocked_at DESC, e.id, a.id LIMIT ?4`, userID, ts(p.From), ts(p.To), n)
}

// scanTail scans a row's last columns into tail.
type scanTail struct {
	scanner
	tail []any
}

func (s scanTail) Scan(dest ...any) error { return s.scanner.Scan(append(dest, s.tail...)...) }

// PerfectGame is a game taken to 100%.
type PerfectGame struct {
	EntryID          int64
	Title, CoverPath string
	Achievements     int        // Steam's, when all are unlocked; else 0
	Day              fuzzy.Date // the finish of the first pass marked 100%, else the last unlock's day; "": unknown, as when an unlock has no date
}

// PerfectGames lists the games the user took to 100%, those with fewest
// achievements first (none counted before those); loc is where a day
// starts.
func (s *Store) PerfectGames(ctx context.Context, userID int64, loc *time.Location) ([]PerfectGame, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (PerfectGame, error) {
		var g PerfectGame
		var finished, last string
		err := r.Scan(&g.EntryID, &g.Title, &g.CoverPath, &g.Achievements, &finished, &last)
		g.Day = fuzzy.Date(finished)
		if at := parseTS(last); g.Day == "" && !at.IsZero() {
			g.Day = fuzzy.DayOf(at.In(loc))
		}
		return g, err
	}, `SELECT e.id, `+shownTitle(ctx, "w")+` AS title, coalesce(w.cover_path, ''), coalesce(b.achievements, 0) AS n,
			coalesce((SELECT min(p.finished) FROM passes p WHERE p.entry_id = e.id AND p.deleted_at IS NULL AND p.completion = '100%'), ''),
			coalesce((SELECT max(u.unlocked_at) FROM steam_unlocks u WHERE u.user_id = ?1 AND u.app_id = b.app_id
				HAVING count(u.unlocked_at) >= b.achievements), '')
		FROM library_entries e JOIN works w ON w.id = e.work_id
		LEFT JOIN `+bestApps+` b ON b.entry_id = e.id AND b.complete
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND `+medalSQL("e.id", "w.type")+`
		ORDER BY n, title COLLATE NOCASE, e.id`, userID)
}

// AlmostPerfect is a game close to having every achievement unlocked.
type AlmostPerfect struct {
	EntryID          int64
	Title, CoverPath string
	SteamProgress
	// The one left, when it's one and not hidden, and how many players have it.
	Last       string
	LastRarity float64
}

// almostPercent is how much of a game counts as close to all of it.
const almostPercent = 80

// ClosestToPerfect lists the n games with the largest part of their
// achievements unlocked, short of all and from almostPercent up, not
// marked 100%.
func (s *Store) ClosestToPerfect(ctx context.Context, userID int64, n int) ([]AlmostPerfect, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (AlmostPerfect, error) {
		var g AlmostPerfect
		return g, r.Scan(&g.EntryID, &g.Title, &g.CoverPath, &g.AppID, &g.Unlocked, &g.Total, &g.Last, &g.LastRarity)
	}, `SELECT e.id, `+shownTitle(ctx, "w")+` AS title, coalesce(w.cover_path, ''), b.app_id, b.unlocked, b.achievements,
			coalesce(l.name, ''), coalesce(l.rarity, -1)
		FROM `+bestApps+` b JOIN library_entries e ON e.id = b.entry_id JOIN works w ON w.id = e.work_id
		LEFT JOIN steam_achievements l ON b.achievements - b.unlocked = 1 AND l.app_id = b.app_id AND l.hidden = 0
			AND l.id = (SELECT iif(count(*) = 1, max(a.id), NULL) FROM steam_achievements a WHERE a.app_id = b.app_id
				AND NOT EXISTS (SELECT 1 FROM steam_unlocks u WHERE u.user_id = ?1 AND u.app_id = a.app_id AND u.key = a.key))
		WHERE NOT b.complete AND b.unlocked * 100 >= b.achievements * ?2
			AND NOT EXISTS (SELECT 1 FROM passes p WHERE p.entry_id = e.id AND p.deleted_at IS NULL AND p.completion = '100%')
		ORDER BY 1.0 * b.unlocked / b.achievements DESC, b.achievements DESC, title COLLATE NOCASE LIMIT ?3`, userID, almostPercent, n)
}

// Medals is what the user took to 100%: their entries, and the IGDB
// games of Steam games they own, in their library or not.
type Medals struct{ Entries, IGDB map[int64]bool }

// Medals finds what the user took to 100%.
func (s *Store) Medals(ctx context.Context, userID int64) (Medals, error) {
	m := Medals{Entries: map[int64]bool{}, IGDB: map[int64]bool{}}
	entries, err := queryList(ctx, s.q(ctx), scanOne[int64], `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND `+medalSQL("e.id", "w.type"), userID)
	if err != nil {
		return m, err
	}
	games, err := queryList(ctx, s.q(ctx), scanOne[int64], `SELECT igdb_id FROM steam_games
		WHERE user_id = ? AND igdb_id IS NOT NULL AND achievements > 0 AND unlocked >= achievements`, userID)
	for _, id := range entries {
		m.Entries[id] = true
	}
	for _, id := range games {
		m.IGDB[id] = true
	}
	return m, err
}
