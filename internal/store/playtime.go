package store

import (
	"context"
	"database/sql"
	"time"
)

// steamSeen is what the syncs so far left of a game: the total counted,
// and when it was last seen.
type steamSeen struct {
	counted sql.NullInt64
	at      string
}

// steamSeenGames returns the user's Steam games by app, and when the
// account was last synced (zero: this is its first sync; SetSteamID
// clears what tells).
func steamSeenGames(ctx context.Context, tx *sql.Tx, userID int64) (map[int64]steamSeen, time.Time, error) {
	type row struct {
		app    int64
		synced sql.NullString
		steamSeen
	}
	rows, err := queryList(ctx, tx, func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.app, &x.synced, &x.counted, &x.at)
	}, `SELECT app_id, iif(counted IS NULL AND last_played IS NULL, NULL, synced_at), counted, coalesce(counted_at, synced_at) FROM steam_games WHERE user_id = ?`, userID)
	if err != nil {
		return nil, time.Time{}, err
	}
	seen := make(map[int64]steamSeen, len(rows))
	var last string
	for _, x := range rows {
		seen[x.app] = x.steamSeen
		last = max(last, x.synced.String)
	}
	if last == "" {
		return seen, time.Time{}, nil
	}
	at, err := time.Parse(tsLayout, last)
	return seen, at, err
}

// newPlay is how many minutes of a game are new, and since when they may
// have been played. A game listed for the first time may bring years of
// play (bought back, or listed only now): it counts as new only if it was
// last played since the sync before, for no longer than has passed. So
// does one seen before with nothing, which may have been a bad answer,
// but for its date: play offline comes late.
func newPlay(g SteamOwned, was steamSeen, last, at time.Time) (int64, time.Time, error) {
	if last.IsZero() {
		return 0, last, nil
	}
	if was.counted.Valid {
		since, err := time.Parse(tsLayout, was.at)
		if was.counted.Int64 == 0 && g.LastPlayed.Before(since) && longerThan(at.Sub(since), g.Minutes) {
			return 0, since, err
		}
		return g.Minutes - was.counted.Int64, since, err
	}
	if (!g.LastPlayed.IsZero() && g.LastPlayed.Before(last)) || longerThan(at.Sub(last), g.Minutes) {
		return 0, last, nil
	}
	return g.Minutes, last, nil
}

func longerThan(d time.Duration, minutes int64) bool { return time.Duration(minutes)*time.Minute > d }

// SteamMonth is a month's play of a Steam game.
type SteamMonth struct {
	AppID                                 int64
	Month                                 string // YYYY-MM
	Minutes                               int64
	Sessions, Windows, MacOS, Linux, Deck int
}

// FirstSteamYear is the first year Steam has a Replay of.
const FirstSteamYear = 2022

// steamYearSettles is how long after a year ends its Replay may still
// change: it comes out before the year is over.
const steamYearSettles = 31 * 24 * time.Hour

// SteamYearsToAsk returns the years whose Replay is worth asking for:
// those not read since they settled, nor asked for since again.
func (s *Store) SteamYearsToAsk(ctx context.Context, userID int64, now, again time.Time) ([]int, error) {
	type asked struct {
		year int
		at   string
		read sql.NullString
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (asked, error) {
		var x asked
		return x, r.Scan(&x.year, &x.at, &x.read)
	}, `SELECT y.year, y.asked_at, y.read_at FROM steam_years y JOIN users u ON u.id = y.user_id AND u.steam_id = y.steam_id
		WHERE y.user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	skip := map[int]bool{}
	for _, x := range rows {
		settled := time.Date(x.year+1, time.January, 1, 0, 0, 0, 0, time.UTC).Add(steamYearSettles).Format(tsLayout)
		skip[x.year] = x.at > again.UTC().Format(tsLayout) || (x.read.Valid && x.read.String >= settled)
	}
	var years []int
	for y := FirstSteamYear; y <= now.UTC().Year(); y++ {
		if !skip[y] {
			years = append(years, y)
		}
	}
	return years, nil
}

// AskedSteamYear records that the account steamID's Replay of a year was
// asked for and couldn't be had. What was read of it before stays.
func (s *Store) AskedSteamYear(ctx context.Context, userID int64, steamID string, year int, at time.Time) error {
	return s.steamTx(ctx, userID, steamID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO steam_years (user_id, steam_id, year, asked_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (user_id, steam_id, year) DO UPDATE SET asked_at = excluded.asked_at`, userID, steamID, year, ts(at))
		return err
	})
}

// SaveSteamYear records the account steamID's Replay of a year. Like the
// totals, a month only grows: what was read before and is missing or lower
// now stays.
func (s *Store) SaveSteamYear(ctx context.Context, userID int64, steamID string, year int, months []SteamMonth, at time.Time) error {
	return s.saveSteamYear(ctx, userID, steamID, year, months, at, at)
}

// SavePartOfSteamYear is SaveSteamYear for an answer with months missing:
// the year is asked for again. One that was read whole keeps what it had,
// as read_at says how far that goes.
func (s *Store) SavePartOfSteamYear(ctx context.Context, userID int64, steamID string, year int, months []SteamMonth, at time.Time) error {
	return s.saveSteamYear(ctx, userID, steamID, year, months, at, time.Time{})
}

func (s *Store) saveSteamYear(ctx context.Context, userID int64, steamID string, year int, months []SteamMonth, asked, read time.Time) error {
	return s.steamTx(ctx, userID, steamID, func(tx *sql.Tx) error {
		if read.IsZero() {
			var whole bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM steam_years WHERE user_id = ? AND steam_id = ? AND year = ? AND read_at IS NOT NULL)`,
				userID, steamID, year).Scan(&whole); err != nil {
				return err
			}
			if whole {
				months = nil
			}
		}
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO steam_months
			(user_id, steam_id, app_id, month, minutes, sessions, windows_sessions, macos_sessions, linux_sessions, deck_sessions)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id, steam_id, app_id, month) DO UPDATE SET minutes = max(minutes, excluded.minutes), sessions = max(sessions, excluded.sessions),
				windows_sessions = max(windows_sessions, excluded.windows_sessions), macos_sessions = max(macos_sessions, excluded.macos_sessions),
				linux_sessions = max(linux_sessions, excluded.linux_sessions), deck_sessions = max(deck_sessions, excluded.deck_sessions)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, m := range months {
			if _, err := stmt.ExecContext(ctx, userID, steamID, m.AppID, m.Month, m.Minutes, m.Sessions, m.Windows, m.MacOS, m.Linux, m.Deck); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO steam_years (user_id, steam_id, year, asked_at, read_at) VALUES (?1, ?2, ?3, ?4, ?5)
			ON CONFLICT (user_id, steam_id, year) DO UPDATE SET asked_at = excluded.asked_at, read_at = coalesce(excluded.read_at, read_at)`, userID, steamID, year, ts(asked), ts(read))
		return err
	})
}
