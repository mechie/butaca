package web

import (
	"net/http"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// achievementRow is an achievement as a page lists it; EntryID and Game
// name its game where the list has several.
type achievementRow struct {
	store.Achievement
	Day     fuzzy.Date // unlocked on, in the user's zone
	EntryID int64
	Game    string
}

// achievementsView is a game's Steam achievements on its page: a window
// of them (Grow), the unlocked before the locked, and the hidden ones not
// unlocked, folded away. Open: the list was being scrolled.
type achievementsView struct {
	store.SteamProgress
	Unlocked, Locked, Hidden []achievementRow
	Grow                     growth
	Open                     bool
}

func (s *server) achievements(r *http.Request, entryID int64) (*achievementsView, error) {
	ctx, u := r.Context(), userID(r)
	p, err := s.store.EntryProgress(ctx, u, entryID)
	if err != nil || p.Total == 0 {
		return nil, err
	}
	g := s.growing(r.URL.Query())
	list, n, err := s.store.Achievements(ctx, u, p.AppID, g.window())
	if err != nil || n == (store.AchievementCounts{}) {
		return nil, err // not read yet
	}
	hidden, err := s.store.HiddenAchievements(ctx, u, p.AppID)
	if err != nil {
		return nil, err
	}
	v := &achievementsView{SteamProgress: p, Open: r.URL.Query().Has("n"),
		Grow: s.grown(g, n.Unlocked+n.Locked, s.entryURL(entryID), nil)}
	for _, a := range list {
		if a.Unlocked {
			v.Unlocked = append(v.Unlocked, s.achievementRow(r, a))
		} else {
			v.Locked = append(v.Locked, s.achievementRow(r, a))
		}
	}
	for _, a := range hidden {
		v.Hidden = append(v.Hidden, s.achievementRow(r, a))
	}
	return v, nil
}

func (s *server) achievementRow(r *http.Request, a store.Achievement) achievementRow {
	return achievementRow{Achievement: a, Day: s.localDay(r, a.At)}
}

func (s *server) gameAchievements(r *http.Request, list []store.GameAchievement) []achievementRow {
	out := make([]achievementRow, len(list))
	for i, a := range list {
		out[i] = s.achievementRow(r, a.Achievement)
		out[i].EntryID, out[i].Game = a.EntryID, a.Game
	}
	return out
}

// yearPeriod is year in loc.
func yearPeriod(year int, loc *time.Location) store.Period {
	return store.Period{From: time.Date(year, time.January, 1, 0, 0, 0, 0, loc), To: time.Date(year+1, time.January, 1, 0, 0, 0, 0, loc)}
}

// players says how many players have an achievement, to the tenth Steam
// gives; its 0.0 is a few of them, not none.
func players(p *i18n.Printer, rarity float64) string {
	const least = 0.1
	if rarity < least/2 {
		return p.T("achievements.players", "<"+p.Tenths(least))
	}
	return p.T("achievements.players", p.Tenths(rarity))
}
